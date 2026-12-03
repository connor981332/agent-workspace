package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/harness/launch"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/mux"
	"github.com/connor981332/agent-workspace/internal/platform"
	"github.com/connor981332/agent-workspace/internal/runners"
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

Arguments, standard input, the exit status and signals pass through unchanged. With no command it
runs the project's [projects.<p>] run.`,
		Args: cobra.MinimumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			w, err := openForWrite()
			if err != nil {
				return err
			}
			m := manager(w)
			// Before Locate: the env file it reads is what prepare writes.
			if err := awaitSetup(cmd.Context(), w, m, args[0], nil, cmd.ErrOrStderr()); err != nil {
				w.Close()
				return err
			}
			where, err := m.Locate(args[0])
			if err != nil {
				w.Close()
				return err
			}
			if p := w.Cfg.Projects[args[0]]; p != nil && where.Lane != nil {
				warnBorrowedDeps(cmd.ErrOrStderr(), filepath.Join(w.WS.Owner, p.Directory), where.Dir)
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
			var d *runners.Devcontainer
			if w.Cfg.Projects[args[0]].Runner == "devcontainer" {
				if d, err = w.Devcontainer(args[0]); err != nil {
					w.Close()
					return err
				}
			}
			w.Close() // the command may run for hours; hold nothing open
			code, err := app.RunProject(cmd.Context(), d, where.Dir, where.Env, argv)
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
func warnBorrowedDeps(out io.Writer, ownerDir, laneDir string) {
	exists := func(parts ...string) bool { _, err := os.Stat(filepath.Join(parts...)); return err == nil }
	if ownerDir != laneDir && exists(laneDir, "package.json") && !exists(laneDir, "node_modules") && exists(ownerDir, "node_modules") {
		fmt.Fprintf(out, "aw: warning: this lane has no node_modules, so Node will use the owner checkout's, which may not match this branch → install here (aw setup <lane> runs the project's install)\n")
	}
}

// startLaneSession claims a lane and replaces this process with the harness in it. It returns only
// when something stopped that.
func startLaneSession(cmd *cobra.Command, purpose, harness, branch, role string, projects []string, where muxChoice, awHooksOnly, onboarding bool, extra []string) error {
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
	path, err := harnessPath(harness)
	if err != nil {
		return err
	}
	useMux := where.resolve(cmd.ErrOrStderr(), w.Cfg.User.Multiplexer, w.Cfg.Workspace.Namespace)
	if useMux {
		if err := mux.Check(w.Cfg.User.Multiplexer); err != nil {
			return err
		}
	} else if line := enclosingSessionWarning(w); line != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), line)
	}
	id := "new-" + randomHex(8)
	m := manager(w)
	errOut := cmd.ErrOrStderr()
	fmt.Fprintf(errOut, "aw: creating a lane for %q\n", ui.Clean(purpose))
	m.Progress = func(line string) { fmt.Fprintln(errOut, "aw: "+line) }
	m.AWHooksOnly, m.Onboarding = awHooksOnly, onboarding
	if err := checkRole(w.Cfg, role, false); err != nil {
		return err
	}
	pid := os.Getpid()
	if useMux {
		pid = 0 // the harness's own process is recorded by its first hook call
	}
	c, err := m.Claim(cmd.Context(), lanes.ClaimRequest{Purpose: purpose, Branch: branch, Projects: projects,
		Who: lanes.Identity{Harness: harness, Session: id, PID: pid}, StartsInLane: true})
	if err != nil {
		return err
	}
	if err := applyRole(cmd.Context(), w, c, role); err != nil {
		return err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "aw: lane %s %s, starting %s\n", c.Dir, c.Lane.Name, harnessLabel(harness))
	printNotes(cmd.ErrOrStderr(), c.Notes)
	if harness != shellHarness && !slices.Contains(knownHarnesses, harness) && w.Cfg.Harnesses[harness] == nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "aw: warning: %s has no hooks here, so nothing confines it to the lane. It gets the instructions in AGENTS.md, and bin/aw is its way in (docs/harnesses.md)\n", harness)
	}
	mx := w.Cfg.User.Multiplexer
	var shellEnv []string
	if harness == shellHarness {
		shellEnv = laneShellEnv(m, c.Lane.Number) // before the state closes
	}
	t.Mark("claim")
	startSetup(cmd.ErrOrStderr(), w, c)
	t.Mark("setup")
	w.Close()
	t.Mark("close")
	if timing.Debug() {
		t.Report(cmd.ErrOrStderr(), "new")
	}
	argv0 := harness
	if harness == shellHarness {
		argv0 = path
		fmt.Fprintf(cmd.ErrOrStderr(), "aw: a shell in lane %s; exit it when you are done. The lane stays yours: bin/aw finish hands it off, and bin/aw resume %s --shell comes back.\n", c.Lane.Name, c.Lane.Name)
	} else {
		extra = append(launch.SandboxArgs(harness, m.SandboxRoots(c.Dir)), extra...)
	}
	if useMux {
		return openInMux(cmd, mx, c.Lane.Name, c.Root, harness, id, append([]string{argv0}, extra...))
	}
	if err := os.Chdir(c.Root); err != nil {
		return err
	}
	env := append(os.Environ(), "AW_SESSION="+harness+":"+id, fmt.Sprintf("AW_SESSION_PID=%d", os.Getpid()), "PWD="+c.Root)
	env = append(env, shellEnv...)
	// The harness replaces this process: it keeps this PID, so the session's process identity
	// recorded at the claim stays true.
	return syscall.Exec(path, append([]string{argv0}, extra...), env)
}

// enclosingSessionWarning says when this terminal is already inside a lane session that aw started
// (aw new, aw resume): its harness or shell inherited AW_SESSION, and one of its processes is an
// ancestor of this one. Exiting a harness leaves the person in that session's shell, and a cd does
// not leave the lane, so without a word each aw new nests one session deeper and every enclosing
// one keeps holding its lane (#123). It returns "" when there is nothing to say.
func enclosingSessionWarning(w *app.App) string {
	if os.Getenv("AW_SESSION") == "" {
		return ""
	}
	ids, err := issuedIdentities()
	if err != nil || len(ids) == 0 {
		return ""
	}
	rec, err := state.SessionByHarnessID(w.Store.DB(), ids[0].harness, ids[0].id)
	if err != nil || rec.Pair || rec.Lane == 0 || rec.State != state.SessionActive || !rec.Alive() || !encloses(rec) {
		return ""
	}
	lane := fmt.Sprintf("lane %02d", rec.Lane)
	held := false
	if l, err := state.LaneByNumber(w.Store.DB(), rec.Lane); err == nil {
		lane = fmt.Sprintf("lane %02d %s", l.Number, ui.Clean(l.Name))
		held = rec.Holds(l)
	}
	what := harnessLabel(rec.Harness) + " session"
	if rec.Harness == shellHarness {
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

// encloses reports whether one of the session's processes is an ancestor of this process. When the
// ancestry cannot be read, a live session that AW_SESSION names counts as enclosing.
func encloses(rec state.Session) bool {
	procs := rec.Processes()
	if pid, err := strconv.Atoi(os.Getenv("AW_SESSION_PID")); err == nil && pid > 0 {
		procs = append(procs, state.Process{PID: pid})
	}
	if len(procs) == 0 {
		return true
	}
	pid := os.Getpid()
	for range 64 {
		parent, err := platform.Parent(pid)
		if err != nil {
			return true
		}
		if parent <= 1 {
			return false
		}
		for _, p := range procs {
			if p.PID == parent {
				return true
			}
		}
		pid = parent
	}
	return true
}

// shellHarness stands for the user's own shell: aw new --shell and aw resume --shell set up the lane
// and hand it to a person, with no agent and no hooks (plans/agent-feedback.md, 3.2).
const shellHarness = ui.ShellSession

// harnessPath finds the program to start for a harness: $SHELL for the shell.
func harnessPath(harness string) (string, error) {
	if harness == shellHarness {
		if sh := os.Getenv("SHELL"); sh != "" {
			if path, err := exec.LookPath(sh); err == nil {
				return path, nil
			}
		}
		return exec.LookPath("sh")
	}
	path, err := exec.LookPath(harness)
	if err != nil {
		return "", fmt.Errorf("the harness %s is not installed (not on PATH) → install it, or choose another with --harness or [user] harness", harness)
	}
	return path, nil
}

func harnessLabel(harness string) string {
	if harness == shellHarness {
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
	var harness, branch, role string
	var projects []string
	var useMux, here bool
	var shell bool
	cmd := &cobra.Command{
		Use:   `new "<purpose>" [--harness h | --shell] [--mux | --here] [--branch b] [--projects p,…] [-- harness arguments…]`,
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
				harness = shellHarness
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
			return startLaneSession(cmd, purpose, harness, branch, role, projects, where, false, false, extra)
		}),
	}
	cmd.Flags().BoolVar(&shell, "shell", false, "start your own shell in the lane, instead of a harness")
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
func (c muxChoice) resolve(out io.Writer, m config.Multiplexer, namespace string) bool {
	switch c {
	case muxAlways:
		return true
	case muxNever:
		return false
	}
	if m.Command != "" || m.Name == "tmux" || m.Name == "herdr" {
		return true
	}
	if in := insideMux(); in != "" {
		fmt.Fprintf(out, "aw: note: this terminal is inside %s, but no multiplexer is set, so the lane takes over this terminal → set multiplexer = %q under [user] in %s, and aw new opens each lane in its own tab (aw new --mux does it once)\n",
			in, in, config.IndividualFile(namespace))
	}
	return false
}

// insideMux names the built-in multiplexer this terminal runs inside, if any.
func insideMux() string {
	if os.Getenv("TMUX") != "" {
		return "tmux"
	}
	if os.Getenv("HC_TERMINAL_ID") != "" || platform.HarnessAncestor(os.Getpid(), "herdr") != 0 {
		return "herdr"
	}
	return ""
}

// openInMux starts a session in the multiplexer and says where it went.
func openInMux(cmd *cobra.Command, m config.Multiplexer, name, dir, harness, id string, argv []string) error {
	where, err := mux.Open(cmd.Context(), m, mux.Launch{Name: name, Dir: dir, Env: []string{"AW_SESSION=" + harness + ":" + id}, Argv: argv}, false)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "aw: opened %s in %s\n", harness, where)
	return nil
}

// usageError is a usage mistake found after cobra parsed the command line.
type usageError struct{ err error }

func (e *usageError) Error() string { return e.err.Error() }

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
