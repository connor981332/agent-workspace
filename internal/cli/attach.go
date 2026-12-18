package cli

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/lifecycle"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/shell"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/timing"
	"github.com/connor981332/agent-workspace/internal/ui"
)

func newAttachCmd() *cobra.Command {
	var asJSON, wait bool
	var branch, harness, session, role string
	var projects []string
	cmd := &cobra.Command{
		Use:   `attach "<purpose>"`,
		Short: "Claim a lane for this session and say where to work",
		Long: `Claim a lane for the work described by the purpose: a warm lane from the pool if there is one, or
a new one. The lane is named from the purpose (aw attach "fix checkout tax rounding" gives
checkout-tax). It has a worktree, on the lane's branch, of each project in [lanes] eager and each
one --projects names; bin/aw use <project> checks out any other, and aw run and aw serve do it on
first use.

The same session attaching again gets the same lane. Work in the lane root aw prints. aw lanes
lists the lanes that exist.

A claim that takes more than two seconds says what it is waiting on, on stderr: the projects'
branches, aw's state while another command writes it, recycling lanes when every lane is in use, or
a project's worktree. Ctrl+C stops the claim and undoes any lane it had begun.

A new lane's setup runs in the background, and commands that need it wait for it. With --wait,
attach waits too, printing each step as it starts, and ends with the result: on a failure, the
end of the step's log and the command that retries it. Ctrl+C stops the wait, not the setup.
--json prints only the lane on stdout.`,
		Args: cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			who, err := sessions.Identify(os.Getenv, harness, session)
			if err != nil {
				return err
			}
			t := timing.Start()
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			t.Mark("open")
			m := w.Lanes()
			if err := checkRole(w.Cfg, role, who != sessions.Identity{}); err != nil {
				return err
			}
			// Ctrl+C stops the claim, which undoes what it had begun, or the wait for setup, which
			// carries on in the background. Progress goes to stderr, so --json's stdout stays one
			// document, and only once a step is slow (#191).
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
			defer stop()
			errOut := ui.NewOut(cmd.ErrOrStderr())
			app.ReportProgress(m, errOut, "aw: ")
			c, err := m.Claim(ctx, lanes.ClaimRequest{Purpose: args[0], Branch: branch, Who: who, Projects: projects})
			if err != nil && ctx.Err() != nil {
				return interruptedClaim(err)
			}
			if err == nil {
				err = applyRole(ctx, w, c, role)
			}
			if err != nil {
				return err
			}
			t.Mark("claim")
			if c.Reused && !c.Returned && !samePurpose(args[0], c.Lane.Purpose) {
				leftoverNote(cmd, m, c.Lane)
			}
			w.StartSetup(cmd.ErrOrStderr(), c)
			t.Mark("setup")
			w.Close()
			t.Mark("close")
			if timing.Debug() {
				t.Report(cmd.ErrOrStderr(), "attach")
			}
			out := ui.NewOut(cmd.OutOrStdout())
			if asJSON {
				var setupErr error
				if wait {
					setupErr = waitForSetup(ctx, c.Lane.Number, ui.NewOut(io.Discard))
				}
				st := c.Lane.State
				if st == state.LaneClaimed {
					st = lanes.Idle // a person's claim: no session holds it
					if who != (sessions.Identity{}) {
						st = lanes.Working
					}
				}
				if err := writeJSON(out, attachJSON{Number: c.Lane.Number, Lane: c.Dir, Name: c.Lane.Name, Purpose: c.Lane.Purpose, State: st, Root: c.Root, Repos: c.Repos, Reused: c.Reused, Returned: c.Returned, Joined: c.Joined, FromPool: c.FromPool, Notes: c.Notes}); err != nil {
					return err
				}
				return setupErr
			}
			verb := "Claimed"
			switch {
			case c.Returned:
				verb = "Returned to"
			case c.Reused:
				verb = "Already attached to"
			}
			if c.Joined && !c.Returned {
				out.Println("Registered this process with the session (a resumed harness).")
			}
			out.Printf("%s lane %s %s for %q.\n", verb, c.Dir, ui.Clean(c.Lane.Name), ui.Clean(c.Lane.Purpose))
			out.Printf("Work in the lane root: cd %s\n", shell.Quote(c.Root))
			printNotes(ui.NewOut(cmd.ErrOrStderr()), c.Notes)
			if wait {
				return waitForSetup(ctx, c.Lane.Number, errOut)
			}
			if c.Setup {
				errOut.Printf("aw: lane %s's setup continues in the background; commands that need it wait for it, and aw lanes shows its state\n", ui.Clean(c.Lane.Name))
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the lane's setup to finish, and print the result")
	cmd.Flags().StringVar(&role, "role", "", "the team role this lane works under")
	cmd.Flags().StringVar(&branch, "branch", "", "start on this existing branch (tracking origin's when it is only there) instead of a new one")
	cmd.Flags().StringSliceVar(&projects, "projects", nil, "check these projects out at once, besides [lanes] eager; the rest are checked out on first use (bin/aw use)")
	cmd.Flags().StringVar(&harness, "harness", "", "the harness of the attaching session (normally from AW_SESSION or the hook)")
	cmd.Flags().StringVar(&session, "session", "", "the harness's session ID (normally from AW_SESSION or the hook)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the lane as JSON")
	return cmd
}

// waitForSetup waits until a lane's setup has finished or failed, saying each step as it starts. A
// setup whose process died is noticed (lifecycle.Recover), so this never waits forever on one.
// Interrupted, it stops waiting and says that the setup carries on without it.
func waitForSetup(ctx context.Context, lane int, say *ui.Out) error {
	w, err := openForWrite()
	if err != nil {
		return err
	}
	defer w.Close()
	last := ""
	for {
		l, err := state.LaneByNumber(w.Store.DB(), lane)
		if err != nil {
			return err
		}
		steps, err := state.Steps(w.Store.DB(), l.Number, l.Generation)
		if err != nil {
			return err
		}
		switch l.State {
		case state.LaneClaiming, state.LaneSettingUp:
		case state.LaneIncomplete:
			for _, s := range steps {
				if s.Status == state.StepFailed {
					return lifecycle.Incomplete(l.Name, s)
				}
			}
			return fmt.Errorf("lane %s: setup incomplete → aw setup %s", l.Name, l.Name)
		default:
			done, later := 0, 0
			for _, s := range steps {
				if s.Finished() {
					done++
				} else {
					later++
				}
			}
			if later > 0 {
				say.Printf("aw: lane %s is set up (%d steps); %d more set up their projects on first use\n", ui.Clean(l.Name), done, later)
			} else {
				say.Printf("aw: lane %s is set up (%d steps)\n", ui.Clean(l.Name), done)
			}
			return nil
		}
		for _, s := range steps {
			if s.Status == state.StepRunning && s.Name != last {
				last = s.Name
				say.Printf("aw: setting up lane %s: %s\n", ui.Clean(l.Name), s.Name)
				break
			}
		}
		if err := lifecycle.Recover(ctx, w.Store); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return problem.Errorf("stopped waiting: lane %s's setup continues in the background", ui.Clean(l.Name)).
				WithFix("aw lanes shows its state, and commands that need it wait for it")
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// interruptedClaim explains a claim stopped by Ctrl+C. Claim undoes a lane it had begun to build,
// and reports a cleanup that failed within err, so nothing carries on in the background.
func interruptedClaim(err error) error {
	return problem.Errorf("attach was interrupted before it claimed a lane (%v); nothing it began continues in the background", err).
		WithFix("check aw lanes, then run aw attach again")
}

func samePurpose(a, b string) bool { return lanes.SamePurpose(a, b) }

// checkRole refuses an unknown role, and a role that adds abilities when an agent asks for it: an
// agent may take on less, never more.
func checkRole(c *config.Config, role string, byAgent bool) error {
	if role == "" {
		return nil
	}
	r, ok := c.RoleNamed(role)
	if !ok {
		return fmt.Errorf("there is no role named %q → define [roles.%s] in workspace.toml", role, role)
	}
	if byAgent && len(r.Allow) > 0 {
		return fmt.Errorf("the %s role adds abilities, so only the human can assign it → ask the human to run aw new --role %s", role, role)
	}
	return nil
}

// applyRole records the lane's role, unless the session is simply returning to its lane.
func applyRole(ctx context.Context, w *app.App, c *lanes.Claimed, role string) error {
	if c.Reused && role == "" {
		return nil
	}
	return w.Store.Write(ctx, func(tx *sql.Tx) error { return state.SetLaneRole(tx, c.Lane.Number, role) })
}

// printNotes shows how a new lane's start differs from the owner checkout.
func printNotes(w *ui.Out, notes []string) {
	for _, n := range notes {
		w.Printf("aw: note: %s\n", ui.Clean(n))
	}
}

// attachJSON is what aw attach --json prints.
type attachJSON struct {
	FromPool bool             `json:"from_pool"`
	Joined   bool             `json:"joined"`
	Lane     string           `json:"lane"`
	Name     string           `json:"name"`
	Notes    []string         `json:"notes"`
	Number   int              `json:"number"`
	Purpose  string           `json:"purpose"`
	Repos    []state.LaneRepo `json:"repos"`
	Returned bool             `json:"returned"`
	Reused   bool             `json:"reused"`
	Root     string           `json:"root"`
	State    string           `json:"state"`
}
