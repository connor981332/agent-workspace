package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/harness/descriptor"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/timing"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// exitStatus makes Main exit with a command's own status, printing nothing more.
type exitStatus struct{ code int }

func (e *exitStatus) Error() string { return fmt.Sprintf("exit status %d", e.code) }

func newRunCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run <project> [command…]",
		Short: "Run a command in the project, in this lane, with the lane's environment",
		Long: `Run a command in the project: in a lane, in the lane's worktree of it, with the lane's
environment (AW_LANE, AW_LANE_NAME, AW_LANE_ROOT, AW_LANE_STATE, AW_PROJECT, AW_PROJECT_PATH,
AW_OWNER, AW_NAMESPACE, AW_HOSTNAME, AW_TOOL, and the project's env file). In the owner checkout,
in the owner's checkout of the project.

On the host, relative executable paths start in the project directory. Bare names use the
project's effective PATH. If a relative or empty PATH entry supplies the first executable,
aw asks for an absolute PATH entry or an explicit command path.

Arguments, standard input, the exit status and signals pass through unchanged. With no command it
runs the project's [projects.<p>] run.`,
		Args: cobra.MinimumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			w, err := openForWrite()
			if err != nil {
				return err
			}
			m := w.Lanes()
			// Before Locate: the env file it reads is what prepare writes.
			if err := w.AwaitSetup(cmd.Context(), m, args[0], nil, cmd.ErrOrStderr()); err != nil {
				w.Close()
				return err
			}
			where, err := m.Locate(args[0])
			if err != nil {
				w.Close()
				return err
			}
			if p := w.Cfg.Projects[args[0]]; p != nil && where.Lane != nil {
				warnBorrowedDeps(ui.NewOut(cmd.ErrOrStderr()), filepath.Join(w.WS.Owner, p.Directory), where.Dir)
			}
			argv := args[1:]
			if len(argv) == 0 {
				p := w.Cfg.Projects[args[0]]
				if p.Run == "" {
					w.Close()
					return fmt.Errorf("give a command to run, or set [projects.%s] run", args[0])
				}
				argv = []string{"sh", "-c", p.Run}
			}
			if leases, err := state.Leases(w.Store.DB()); err == nil {
				where.Env = append(where.Env, app.SeatEnv(w.Cfg, w.Broker().Resources(), leases, m.CallerLane())...)
			}
			r, err := w.RunnerFor(args[0], app.SetupLane{})
			if err != nil {
				w.Close()
				return err
			}
			w.Close() // the command may run for hours; hold nothing open
			code, err := r.Run(cmd.Context(), where.Dir, where.Env, argv, app.Stdio{In: cmd.InOrStdin(), Out: cmd.OutOrStdout(), Err: cmd.ErrOrStderr()})
			if err != nil {
				return err
			}
			if code != 0 {
				return &exitStatus{code}
			}
			return nil
		}),
	}
	cmd.Flags().SetInterspersed(false)
	return cmd
}

// warnBorrowedDeps says when a lane has no node_modules of its own and the owner checkout does. Lane
// worktrees sit inside the owner's project, so Node walks up and finds the owner's without a word.
func warnBorrowedDeps(out *ui.Out, ownerDir, laneDir string) {
	exists := func(parts ...string) bool { _, err := os.Stat(filepath.Join(parts...)); return err == nil }
	if ownerDir != laneDir && exists(laneDir, "package.json") && !exists(laneDir, "node_modules") && exists(ownerDir, "node_modules") {
		out.Printf("aw: warning: this lane has no node_modules, so Node will use the owner checkout's, which may not match this branch → install here (aw setup <lane> runs the project's install)\n")
	}
}

// startLaneSession claims a lane and replaces this process with the harness in it. It returns only
// when something stopped that.
func startLaneSession(cmd *cobra.Command, purpose, harness, branch, role string, projects []string, where muxChoice, awHooksOnly, onboarding bool, prompt string, asJSON bool, extra []string) error {
	stderr := ui.NewOut(cmd.ErrOrStderr())
	t := timing.Start()
	w, err := openForWrite()
	if err != nil {
		return err
	}
	defer w.Close()
	t.Mark("open")
	if harness == "" {
		harness = w.Cfg.User.Harness
	}
	if err := lanes.CheckName(harness); err != nil {
		return fmt.Errorf("%q is not a harness name", harness)
	}
	path, err := app.HarnessPath(harness)
	if err != nil {
		return err
	}
	useMux := agentContext() == "" && where.resolve(ui.NewOut(cmd.ErrOrStderr()), w.Cfg.User.Multiplexer, w.Cfg.Workspace.Namespace)
	mx, useMux, background, err := launchIn(w, useMux, where == muxNever)
	if err != nil {
		return err
	}
	if useMux {
		// Its own tab: nothing encloses it.
	} else if line := enclosingSessionWarning(w); line != "" {
		stderr.Println(line)
	}
	id := sessions.NewID(sessions.New)
	m := w.Lanes()
	errOut := ui.NewOut(cmd.ErrOrStderr())
	errOut.Printf("aw: creating a lane for %q\n", ui.Clean(purpose))
	app.ReportProgress(m, ui.NewOut(errOut), "aw: ")
	if err := checkRole(w.Cfg, role, false); err != nil {
		return err
	}
	pid := os.Getpid()
	if useMux {
		pid = 0 // the harness's own process is recorded by its first hook call
	}
	c, err := m.Claim(cmd.Context(), lanes.ClaimRequest{Purpose: purpose, Branch: branch, Projects: projects,
		AWHooksOnly: awHooksOnly, Onboarding: onboarding,
		Who: sessions.Identity{Harness: harness, Session: id, PID: pid}, StartsInLane: true})
	if err != nil {
		return err
	}
	if err := applyRole(cmd.Context(), w, c, role); err != nil {
		return err
	}
	stderr.Printf("aw: lane %s %s, starting %s\n", c.Dir, c.Lane.Name, harnessLabel(harness))
	printNotes(ui.NewOut(cmd.ErrOrStderr()), c.Notes)
	if harness != app.ShellHarness && !slices.Contains(descriptor.Names(), harness) && w.Cfg.Harnesses[harness] == nil {
		stderr.Printf("aw: warning: %s has no hooks here, so nothing confines it to the lane. It gets the instructions in AGENTS.md, and bin/aw is its way in (docs/harnesses.md)\n", harness)
	}
	var shellEnv []string
	if harness == app.ShellHarness {
		shellEnv = laneShellEnv(m, c.Lane.Number) // before the state closes
	}
	brief, err := m.StateDir(c.Lane.Number)
	if err != nil {
		return err
	}
	t.Mark("claim")
	w.StartSetup(cmd.ErrOrStderr(), c)
	t.Mark("setup")
	t.Mark("close")
	if timing.Debug() {
		t.Report(cmd.ErrOrStderr(), "new")
	}
	argv0 := harness
	if harness == app.ShellHarness {
		argv0 = path
		stderr.Printf("aw: a shell in lane %s; exit it when you are done. The lane stays yours: bin/aw finish hands it off, and bin/aw resume %s --shell comes back.\n", c.Lane.Name, c.Lane.Name)
	} else {
		extra = app.HarnessArgs(harness, m.SandboxRoots(c.Dir), extra)
		if prompt != "" {
			if prompt, err = app.BriefPrompt(brief, prompt); err != nil {
				return err
			}
			extra = append(extra, app.PromptArgs(harness, prompt)...)
		}
	}
	if useMux {
		argv := append([]string{argv0}, extra...)
		if harness == app.ShellHarness {
			argv = shellStartArgv(path) // no hook records a shell's process; this does
		}
		opened, err := openInMux(cmd, mx, c.Lane.Name, c.Root, harness, id, argv, background)
		if err != nil {
			return notOpened(cmd.Context(), w, harness, id, c.Lane.Name, err)
		}
		if asJSON {
			err = writeJSON(cmd.OutOrStdout(), newJSON{Number: c.Lane.Number, Lane: c.Dir, Name: c.Lane.Name, Purpose: c.Lane.Purpose, Root: c.Root, Harness: harness, Opened: opened})
		}
		return err
	}
	w.Close()
	if err := os.Chdir(c.Root); err != nil {
		return err
	}
	env := append(append(os.Environ(), sessions.Env(harness, id, os.Getpid())...), "PWD="+c.Root)
	env = append(env, shellEnv...)
	// The harness replaces this process: it keeps this PID, so the session's process identity
	// recorded at the claim stays true.
	return syscall.Exec(path, append([]string{argv0}, extra...), env)
}

// notOpened ends the session that the multiplexer did not open: nothing runs, so nothing may hold the lane.
func notOpened(ctx context.Context, w *app.App, harness, id, lane string, cause error) error {
	err := w.Store.Write(ctx, func(tx *sql.Tx) error {
		s, err := state.SessionByHarnessID(tx, harness, id)
		if err != nil {
			return err
		}
		return state.InterruptSession(tx, s.ID)
	})
	if err != nil {
		return errors.Join(cause, err)
	}
	return problem.Errorf("lane %s is ready, but no session was started in it: %w", lane, cause).WithFix("fix the multiplexer, then aw open " + lane)
}

// newJSON is what aw new --json prints, once the session is open in the multiplexer.
type newJSON struct {
	Number  int    `json:"number"`
	Lane    string `json:"lane"`
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	Root    string `json:"root"`
	Harness string `json:"harness"`
	Opened  string `json:"opened"` // where, in words
}

// launchIn decides where a session starts: in the multiplexer, when asked, or in this terminal. An
// agent's shell is no terminal to give a harness, and replacing its process would end its tool call in
// another agent, so from there it is always a tab in the background: the configured multiplexer's, or
// the one this already runs inside.
func launchIn(w *app.App, useMux, here bool) (m config.Multiplexer, mux, background bool, err error) {
	m = w.Cfg.User.Multiplexer
	if agentContext() != "" {
		if m.Command == "" && m.Name != "tmux" && m.Name != "herdr" {
			m = config.Multiplexer{Name: app.InsideMux()}
		}
		if here || m.Command == "" && m.Name == "" {
			return m, false, false, problem.New("a session started from an agent's shell needs a tab of its own, and no terminal multiplexer is set; nothing was started",
				fmt.Sprintf("set multiplexer = \"tmux\" (or \"herdr\") under [user] in %s, without --here", config.IndividualFile(w.Cfg.Workspace.Namespace)))
		}
		useMux, background = true, true
	}
	if useMux {
		err = app.CheckMux(m)
	}
	return m, useMux, background, err
}

// readPrompt is the value of --prompt: the text, or standard input for -.
func readPrompt(cmd *cobra.Command, prompt string) (string, error) {
	if prompt != "-" {
		return prompt, nil
	}
	data, err := io.ReadAll(cmd.InOrStdin())
	if err == nil && strings.TrimSpace(string(data)) == "" {
		err = errors.New("--prompt - reads the instructions from standard input, which was empty")
	}
	return string(data), err
}

// enclosingSessionWarning says when this terminal is already inside a lane session that aw started
// (aw new, aw resume): its harness or shell inherited AW_SESSION, and one of its processes is an
// ancestor of this one. Exiting a harness leaves the person in that session's shell, and a cd does
// not leave the lane, so without a word each aw new nests one session deeper and every enclosing
// one keeps holding its lane (#123). It returns "" when there is nothing to say.
func enclosingSessionWarning(w *app.App) string {
	if os.Getenv(sessions.Var) == "" {
		return ""
	}
	ids, err := sessions.IssuedBy(os.Getenv)
	if err != nil || len(ids) == 0 {
		return ""
	}
	rec, err := state.SessionByHarnessID(w.Store.DB(), ids[0].Harness, ids[0].ID)
	if err != nil || rec.Pair || rec.Lane == 0 || !sessions.Running(rec) || !sessions.Encloses(rec, os.Getenv) {
		return ""
	}
	lane := fmt.Sprintf("lane %02d", rec.Lane)
	held := false
	if l, err := state.LaneByNumber(w.Store.DB(), rec.Lane); err == nil {
		lane = fmt.Sprintf("lane %02d %s", l.Number, ui.Clean(l.Name))
		held = rec.Holds(l)
	}
	what := harnessLabel(rec.Harness) + " session"
	if rec.Harness == app.ShellHarness {
		what = "shell session"
	}
	id := rec.HarnessSession
	if len(id) > 12 {
		id = id[:12] + "…"
	}
	still := "which no longer holds that lane"
	if held {
		still = "which still holds that lane, so sweep keeps it"
	}
	return fmt.Sprintf("aw: warning: this terminal is inside %s's %s (%s), %s; the new lane's session starts inside it → exit that one first, or use aw new --mux to open the lane in its own tab", lane, what, ui.Clean(id), still)
}

func harnessLabel(harness string) string {
	if harness == app.ShellHarness {
		return "your shell"
	}
	return harness
}

// laneShellEnv is the lane root's environment, as aw run gives it, for a shell in the lane.
func laneShellEnv(m *lanes.Manager, lane int) []string {
	where, err := m.LocateIn(lane, "")
	if err != nil {
		return nil
	}
	return where.Env
}

func newNewCmd() *cobra.Command {
	var harness, branch, role, prompt string
	var projects []string
	var useMux, here, asJSON bool
	var shell bool
	cmd := &cobra.Command{
		Use:   `new "<purpose>" [--prompt "<instructions>"] [--harness h | --shell] [--mux | --here] [--branch b] [--projects p,…] [-- harness arguments…]`,
		Short: "Claim a lane and launch a harness in it",
		Long: `Claim a lane for the purpose (from the warm pool when there is one), then launch the harness in the
lane root: the individual layer's [user] harness, or --harness. Arguments after -- go to the harness
unchanged.

With a multiplexer set in your individual layer ([user] multiplexer: herdr, tmux, or a command), the
lane opens in a new tab or window, and this terminal stays free to start the next one. That is the
way to run several lanes at once: keep one shell at the workspace root and run aw new from it.
--here runs it in this terminal instead, and --mux opens it in the multiplexer for this one call.

Without a multiplexer, or with --here, the harness runs as this process, with AW_SESSION set, so
the session is recorded against the lane, and this terminal is the lane's until it exits.

With --prompt, the session starts on those instructions at once; --prompt - reads them from standard
input. An agent can start a session this way, to hand it work: from an agent's shell the lane always
opens in the multiplexer, in the background, and aw --json follows it from there.

With --shell, it starts your own shell ($SHELL) in the lane root instead, with the lane's
environment, for working in the lane yourself.`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				return errors.New(`aw new needs the purpose of the work, in quotes: aw new "fix checkout tax"`)
			}
			return nil
		},
		RunE: run(func(cmd *cobra.Command, args []string) error {
			purpose, extra := args[0], []string{}
			if dash := cmd.ArgsLenAtDash(); dash >= 0 {
				if dash != 1 {
					return &usageError{fmt.Errorf(`aw new takes one purpose before --; quote it: aw new "fix checkout tax"`)}
				}
				extra = args[1:]
			} else if len(args) > 1 {
				return &usageError{fmt.Errorf(`aw new takes one purpose; quote it, and put harness arguments after --`)}
			}
			if shell {
				if harness != "" {
					return &usageError{errors.New("--shell starts your shell, so it takes no --harness")}
				}
				harness = app.ShellHarness
			}
			if shell && prompt != "" {
				return &usageError{errors.New("--shell starts your shell, so it takes no --prompt")}
			}
			if asJSON && here {
				return &usageError{errors.New("--json reports a session opened in the multiplexer, so it takes no --here")}
			}
			prompt, err := readPrompt(cmd, prompt)
			if err != nil {
				return err
			}
			if here && useMux {
				return &usageError{errors.New("--here runs it in this terminal, so it takes no --mux")}
			}
			where := muxDefault
			switch {
			case useMux:
				where = muxAlways
			case here:
				where = muxNever
			}
			return startLaneSession(cmd, purpose, harness, branch, role, projects, where, false, false, prompt, asJSON, extra)
		}),
	}
	cmd.Flags().BoolVar(&shell, "shell", false, "start your own shell in the lane, instead of a harness")
	cmd.Flags().StringVar(&prompt, "prompt", "", "instructions the session starts on (- reads them from standard input)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the lane as JSON, when the session opens in the multiplexer")
	cmd.Flags().StringVar(&role, "role", "", "the team role this lane works under")
	cmd.Flags().StringVar(&harness, "harness", "", "the harness to launch (default: [user] harness)")
	cmd.Flags().StringVar(&branch, "branch", "", "start the lane on this existing branch")
	cmd.Flags().StringSliceVar(&projects, "projects", nil, "check these projects out at once, besides [lanes] eager; the rest are checked out on first use (bin/aw use)")
	cmd.Flags().BoolVar(&useMux, "mux", false, "open it in your terminal multiplexer (the default once [user] multiplexer is set)")
	cmd.Flags().BoolVar(&here, "here", false, "run it in this terminal, even with a multiplexer set")
	return cmd
}

// muxChoice is where aw new opens the lane: in this terminal, in the multiplexer, or in the
// multiplexer once [user] multiplexer is set.
type muxChoice int

const (
	muxNever muxChoice = iota
	muxAlways
	muxDefault
)

// resolve reports whether to open the lane in the multiplexer m. For the default, when no
// multiplexer is set but this terminal is inside tmux or herdr, it says how to make that the default.
func (c muxChoice) resolve(out *ui.Out, m config.Multiplexer, namespace string) bool {
	switch c {
	case muxAlways:
		return true
	case muxNever:
		return false
	}
	if m.Command != "" || m.Name == "tmux" || m.Name == "herdr" {
		return true
	}
	if in := app.InsideMux(); in != "" {
		out.Printf("aw: note: this terminal is inside %s, but no multiplexer is set, so the lane takes over this terminal → set multiplexer = %q under [user] in %s, and aw new opens each lane in its own tab (aw new --mux does it once)\n",
			in, in, config.IndividualFile(namespace))
	}
	return false
}

// openInMux starts a session in the multiplexer and says where it went.
func openInMux(cmd *cobra.Command, m config.Multiplexer, name, dir, harness, id string, argv []string, background bool) (string, error) {
	stderr := ui.NewOut(cmd.ErrOrStderr())
	where, err := app.OpenInMux(cmd.Context(), m, name, dir, sessions.Env(harness, id, 0), argv, background)
	if err != nil {
		return "", err
	}
	stderr.Printf("aw: opened %s in %s\n", harness, where)
	return where, nil
}

// usageError is a usage mistake found after cobra parsed the command line.
type usageError struct{ err error }

func (e *usageError) Error() string { return e.err.Error() }
