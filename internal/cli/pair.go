package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/harness/descriptor"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/policy"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/shell"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// agentContext says why this process is an agent's, or "" (S10): what ui.AgentEnv finds, the same
// check that decides how aw talks to the process, or a known harness among its ancestors. Reading
// the ancestry costs a few milliseconds, so only owner-only commands do it.
func agentContext() string {
	if inRehearsal() {
		return "" // a throwaway copy, where aw rehearse runs the human's commands against nothing real
	}
	if why := ui.AgentEnv(); why != "" {
		return why
	}
	for _, h := range descriptor.Names() {
		if app.HarnessAncestor(os.Getpid(), h) > 0 {
			return "it runs under " + h
		}
	}
	return ""
}

// unguardedAgent is agentContext, for a command the hook has already had its say on: where aw's hook
// is installed, an agent reaches a human-only command only if the human approved it at the prompt.
// A harness without aw's hook, or a workspace not set up yet, has had no such check.
func unguardedAgent() string {
	why := agentContext()
	if why == "" {
		return ""
	}
	if cwd, err := os.Getwd(); err == nil {
		if ws, err := workspace.Find(cwd); err == nil && app.HasAWHooks(ws.Owner) {
			return ""
		}
	}
	return why
}

// unhookedPair reports whether an agent no hook of aw's has seen is a pair session, which runs the
// human's commands: in the owner checkout, recorded as one, or with no record where every session is one
// by default. pairHere is for a session the hooks have recorded.
func unhookedPair() bool {
	w, err := app.Open(context.Background(), app.Options{Mode: app.Read, Version: frameworkVersion(), Lenient: true})
	if err != nil {
		return false
	}
	defer w.Close()
	if w.WS.LaneRoot != "" || w.Cfg == nil {
		return false
	}
	byDefault := w.Cfg.User.PairByDefault()
	ids, err := sessions.IssuedBy(os.Getenv)
	if err != nil {
		return false
	}
	if len(ids) == 0 || w.Store == nil {
		return byDefault
	}
	for _, id := range ids {
		rec, _, err := sessions.Lookup(w.Store.DB(), os.Getenv, id.Harness, id.ID)
		if errors.Is(err, state.ErrNotFound) {
			if !byDefault {
				return false
			}
		} else if err != nil || !sessions.Paired(rec, byDefault) {
			return false
		}
	}
	return true
}

// commandArgs are this process's arguments without the command's own name: options may stand before it.
func commandArgs(name string) []string {
	args := slices.Clone(os.Args[1:])
	if i := slices.Index(args, name); i >= 0 {
		args = slices.Delete(args, i, i+1)
	}
	return args
}

func inRehearsal() bool {
	cwd, err := os.Getwd()
	if err != nil {
		return false
	}
	ws, err := workspace.Find(cwd)
	return err == nil && workspace.IsRehearsal(ws.Owner)
}

// refuseAgent refuses an owner-only command in agent context, for a harness without hooks or a
// command the guard did not see (S10). Delegations (M9) will be able to cover a command.
func refuseAgent(cmd *cobra.Command, args []string) error {
	if cmd.Parent() == nil || cmd.Parent().Parent() != nil {
		return nil // aw alone, or a subcommand group's member
	}
	name := cmd.Name()
	sweeping := false
	if name == "sweep" {
		apply, _ := cmd.Flags().GetBool("apply")
		retry, _ := cmd.Flags().GetInt("retry")
		refresh, _ := cmd.Flags().GetBool("refresh")
		sweeping = apply || retry > 0 || refresh // --refresh fetches and asks the forge
	}
	if name == "archives" {
		restore, _ := cmd.Flags().GetString("restore")
		sweeping = restore != "" // listing only reads; restoring makes branches in the owner's repositories
	}
	if !policy.OwnerOnly(name) && !sweeping {
		return nil
	}
	if name == "setup" || name == "add" {
		// Where aw's hooks are installed, the hook has decided. Where they are not, there is nothing to
		// protect yet (docs/spec/trust.md, "Bootstrap"). aw setup <lane> checks whose lane it is.
		return nil
	}
	if name == "delegate" {
		if scope, _ := cmd.Flags().GetString("scope"); scope == sessions.Housekeeping {
			return nil
		} // the command verifies an exact hook offer or a human caller
		if status, _ := cmd.Flags().GetBool("status"); status {
			return nil
		}
		if revoke, _ := cmd.Flags().GetBool("revoke"); revoke {
			return nil
		}
	}
	if policy.Coordination(name, commandArgs(name)) || housekeepingHere(name, os.Args[2:]) {
		return nil // aw discard checks for itself whose lane it is
	}
	if why := unguardedAgent(); why != "" {
		if delegatedHere(name, args) || name != "delegate" && name != "pair" && unhookedPair() {
			return nil // granting authority is never an agent's, whatever its role
		}
		return &commandError{fmt.Errorf("aw %s is only for the human, and this looks like an agent session (%s) → ask the human to run it in their own terminal", name, why)}
	}
	return nil
}

func newPairCmd() *cobra.Command {
	var harnessName, session string
	var useMux bool
	cmd := &cobra.Command{
		Use:   "pair [--harness h] [--mux] [--session harness:id] [-- harness arguments…]",
		Short: "Invite an agent to work with you in the owner checkout",
		Long: `Start a harness in the owner checkout as a pair session: it may edit there, and no lane is claimed.
It may edit lanes and aw configuration and run the human's aw commands. Team guards and enabled
safeguards still apply. By default every session started in the owner checkout is a pair session already;
with owner_sessions = "lane" only those you start here or name are. With --session, grant a session already
running in the owner checkout instead; a session that is refused a write prints the exact command.`,
		RunE: run(func(cmd *cobra.Command, args []string) error {
			stderr := ui.NewOut(cmd.ErrOrStderr())
			if dash := cmd.ArgsLenAtDash(); dash != 0 && len(args) > 0 {
				return &usageError{errors.New("aw pair takes no arguments; put the harness's arguments after --")}
			}
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			if w.WS.LaneRoot != "" {
				return fmt.Errorf("aw pair is for the owner checkout, and this is the lane at %s → run it from %s", w.WS.LaneRoot, w.WS.Owner)
			}
			others, err := sessions.LivePairs(w.Store.DB(), w.Cfg.User.PairByDefault())
			if err != nil {
				return err
			}
			if n := len(others); n > 0 {
				stderr.Printf("aw: warning: %d other pair session%s running in the owner checkout; agents editing one tree can collide, which is what lanes prevent\n", n, ui.Plural(n))
			}
			if session != "" {
				if harnessName != "" || len(args) > 0 || useMux {
					return &usageError{errors.New("--session grants a running session, so it takes no --harness, --mux or harness arguments")}
				}
				return grantPair(cmd.Context(), w, session, cmd)
			}
			return startPairSession(cmd, w, harnessName, useMux, args)
		}),
	}
	cmd.Flags().StringVar(&harnessName, "harness", "", "the harness to launch (default: [user] harness)")
	cmd.Flags().StringVar(&session, "session", "", "grant this running session, as harness:id")
	cmd.Flags().BoolVar(&useMux, "mux", false, "open it in your terminal multiplexer")
	return cmd
}

// startPairSession replaces this process with the harness, in the owner checkout. It returns only
// when something stopped that.
func startPairSession(cmd *cobra.Command, w *app.App, harnessName string, useMux bool, args []string) error {
	var err error
	if harnessName == "" {
		harnessName = w.Cfg.User.Harness
	}
	if err := lanes.CheckName(harnessName); err != nil {
		return fmt.Errorf("%q is not a harness name", harnessName)
	}
	path, err := app.HarnessPath(harnessName)
	if err != nil {
		return fmt.Errorf("the harness %s is not installed (not on PATH) → install it, or choose another with --harness or [user] harness", harnessName)
	}
	mx, useMux, background, err := launchIn(w, useMux, false)
	if err != nil {
		return err
	}
	id := sessions.NewID(sessions.Pair)
	pid, start := os.Getpid(), ""
	if useMux {
		pid = 0 // the harness's own process is recorded by its first hook call
	} else if start, err = app.ProcessStart(pid); err != nil {
		return err
	}
	if err := savePair(cmd.Context(), w.Store, state.Session{Harness: harnessName, HarnessSession: id, PID: pid, PIDStart: start}); err != nil {
		return err
	}
	args = app.HarnessArgs(harnessName, w.Lanes().SandboxRoots(""), args)
	owner := w.WS.Owner
	w.Close()
	if useMux {
		_, err := openInMux(cmd, mx, "pair", owner, harnessName, id, append([]string{harnessName}, args...), background)
		return err
	}
	if err := os.Chdir(owner); err != nil {
		return err
	}
	env := append(append(os.Environ(), sessions.Env(harnessName, id, pid)...), "PWD="+owner)
	// The harness replaces this process, so it keeps the PID just recorded.
	return syscall.Exec(path, append([]string{harnessName}, args...), env)
}

func savePair(ctx context.Context, store *state.Store, s state.Session) error {
	return store.Write(ctx, func(tx *sql.Tx) error { return recordPair(tx, s) })
}

func recordPair(tx *sql.Tx, s state.Session) error {
	now := state.Now()
	s.Pair, s.State, s.Started, s.LastActivity = true, state.SessionActive, now, now
	_, err := state.SaveSession(tx, s)
	return err
}

// afterPairGrant, when set by a test, runs after the grant commits and before its cleanup.
var afterPairGrant func()

// grantPair makes a running session a pair session (docs/spec/sessions.md): it always succeeds, since
// only the human runs it. A lane the session held is released, and its work stays there; when that
// work is uncommitted, a warning says so. The session's process is not known here; its next hook
// call records it.
func grantPair(ctx context.Context, w *app.App, session string, cmd *cobra.Command) error {
	stderr := ui.NewOut(cmd.ErrOrStderr())
	stdout := ui.NewOut(cmd.OutOrStdout())
	store := w.Store
	h, id, ok := strings.Cut(session, ":")
	if !ok || id == "" || !slices.Contains(descriptor.Names(), h) {
		return &usageError{fmt.Errorf("--session takes <harness>:<session id>, with a harness among %v", descriptor.Names())}
	}
	var left *state.Lane
	var held broker.Holdings
	if err := store.Write(ctx, func(tx *sql.Tx) error {
		held = broker.Holdings{}
		rec, err := state.SessionByHarnessID(tx, h, id)
		switch {
		case errors.Is(err, state.ErrNotFound):
			rec.HarnessSession = id
		case err != nil:
			return err
		}
		if rec.Lane > 0 {
			if l, err := state.LaneByNumber(tx, rec.Lane); err == nil && rec.InLane(l) {
				left = &l
				// What the lane holds is read in the grant's decision: the cleanup after it gives
				// back these leases and places in line, never those of a later holder of the lane.
				if held, err = broker.LaneHoldings(tx, l.Number); err != nil {
					return err
				}
			}
		}
		if err := recordPair(tx, state.Session{Harness: h, HarnessSession: rec.HarnessSession}); err != nil {
			return err
		}
		// Clear old processes in the same decision as the grant. A later attach can
		// register its own process without a delayed grant cleanup removing it.
		return state.ForgetSessionProcesses(tx, h, rec.HarnessSession)
	}); err != nil {
		return err
	}
	stdout.Printf("Session %s is now a pair session in the owner checkout.\n", session)
	if afterPairGrant != nil {
		afterPairGrant()
	}
	if left != nil {
		if err := w.Broker().ReleaseHoldings(ctx, held); err != nil {
			stderr.Printf("aw: warning: lane %s's seats could not be given back (%v) → aw stop releases them\n", ui.Clean(left.Name), err)
		}
		stdout.Printf("It no longer holds lane %s.\n", ui.Clean(left.Name))
		if dirty := app.Uncommitted(ctx, store, left.Number); len(dirty) > 0 {
			stderr.Printf("aw: warning: lane %s has uncommitted work in %s, which stays in the lane → the pair session can still commit it there (cd %s)\n",
				ui.Clean(left.Name), strings.Join(dirty, ", "), shell.Quote(w.Lanes().Root(left.Number)))
		}
	}
	return nil
}
