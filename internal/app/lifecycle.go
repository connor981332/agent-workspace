package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/lifecycle"
	"github.com/connor981332/agent-workspace/internal/platform"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// CheckOut checks projects out in lane l, if it lacks them, saying so (docs/spec/sessions.md, "Lazy
// worktrees"). Their own setup waits for first use, as any project's does.
func (w *App) CheckOut(ctx context.Context, m *lanes.Manager, l state.Lane, projects []string, stderr io.Writer) error {
	repos, err := state.LaneRepos(w.Store.DB(), l.Number)
	if err != nil {
		return err
	}
	var lacking []string
	for _, p := range m.WithDependencies(projects) {
		if !slices.ContainsFunc(repos, func(r state.LaneRepo) bool { return r.Project == p }) {
			lacking = append(lacking, p)
		}
	}
	if len(lacking) == 0 {
		return nil
	}
	fmt.Fprintf(stderr, "aw: checking out %s in lane %s, on its first use\n", strings.Join(lacking, ", "), ui.Clean(l.Name))
	ReportProgress(m, ui.NewOut(stderr), "aw: ")
	_, err = m.Use(ctx, l.Number, projects)
	return err
}

// OwnHolder is this process holding seats for a lane.
func OwnHolder(l state.Lane) (broker.Holder, error) {
	h := broker.Holder{Lane: l.Number, Generation: l.Generation, Name: l.Name, PID: os.Getpid()}
	var err error
	h.Start, err = platform.ProcessIdentity(h.PID)
	return h, err
}

// RunSetup runs what is left of a lane's setup: every step when projects is nil, else the steps at
// claim time and those projects' own (lazy setup). rerunPrepare runs the prepare steps again even
// when they finished, for aw setup <lane>.
func (w *App) RunSetup(ctx context.Context, m *lanes.Manager, l state.Lane, out io.Writer, projects []string, rerunPrepare bool) error {
	dir, err := m.StateDir(l.Number)
	if err != nil {
		return err
	}
	h, err := OwnHolder(l)
	if err != nil {
		return err
	}
	b := w.Broker()
	r := &lifecycle.Runner{Store: w.Store, Cfg: w.Cfg, Lane: l, StateDir: dir, Out: out,
		Fresh: len(w.Cfg.Lanes.Data) > 0,
		Hooks: lifecycle.CheckoutHooks(context.Background(), w.WS.Owner, w.Cfg),
		InContainer: func(ctx context.Context, project, dir string, env []string, run, log string) ([]string, error) {
			return w.HookInContainer(ctx, SetupLane{Number: l.Number, Generation: l.Generation}, project, dir, env, run, log)
		},
		Where: func(project string) (string, []string, error) {
			where, err := m.LocateIn(l.Number, project)
			if err != nil {
				return "", nil, err
			}
			leases, err := state.Leases(w.Store.DB())
			if err != nil {
				return "", nil, err
			}
			return where.Dir, append(where.Env, SeatEnv(w.Cfg, b.Resources(), leases, l.Number)...), nil
		},
		Seats: func(ctx context.Context, needs []string) (func(), error) {
			return w.HoldSeats(ctx, m, b, h, needs, os.Stderr)
		},
		Provision: func(ctx context.Context, data string, fromPool bool) error {
			return m.Data().Provision(ctx, m.ProviderLane(l), data, fromPool)
		},
		After:        func(ctx context.Context) error { return m.Data().Discover(ctx, m.ProviderLane(l)) },
		Projects:     projects,
		Owner:        w.WS.Owner,
		RerunPrepare: rerunPrepare,
	}
	if sd, err := w.WS.StateDir(); err == nil {
		r.CacheDir = sd
	}
	return r.Run(ctx)
}

// BackgroundSetup is the hidden command aw new and aw attach start for a lane's setup.
const BackgroundSetup = "__setup"

// StartSetup starts a claimed lane's setup in the background (R5): it runs in its own session, so it
// outlives this command and the terminal. If it cannot start, the lane is incomplete, and says how to
// retry.
func (w *App) StartSetup(stderr io.Writer, c *lanes.Claimed) {
	if !c.Setup {
		return
	}
	fail := func(err error) {
		fmt.Fprintf(stderr, "aw: warning: %s\n", problem.Errorf("could not start the lane's setup in the background: %v", err).WithFix(fmt.Sprintf("run aw setup %s", ui.Clean(c.Lane.Name))))
		_ = w.Store.Write(context.Background(), func(tx *sql.Tx) error {
			l, err := state.LaneByNumber(tx, c.Lane.Number)
			if err != nil {
				return err
			}
			l.State, l.Updated = state.LaneIncomplete, state.Now()
			return state.UpdateLane(tx, l)
		})
	}
	exe, err := os.Executable()
	if err != nil {
		fail(err)
		return
	}
	cmd := exec.Command(exe, BackgroundSetup, strconv.Itoa(c.Lane.Number))
	cmd.Dir = w.WS.Owner
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		fail(err)
		return
	}
	pid := cmd.Process.Pid
	cmd.Process.Release()
	// The record covers the moment before the new process takes the setup for itself.
	if start, err := platform.ProcessIdentity(pid); err == nil {
		_ = w.Store.Write(context.Background(), func(tx *sql.Tx) error {
			s, err := state.LaneSetup(tx, c.Lane.Number)
			if err != nil || s.PID != 0 {
				return err
			}
			return state.SetSetupRunner(tx, c.Lane.Number, pid, start)
		})
	}
}

// AwaitSetup waits, in a lane, for the steps a command in the project depends on (S12). A hook runs
// as part of setup, so what it runs must not wait for setup.
func (w *App) AwaitSetup(ctx context.Context, m *lanes.Manager, project string, after []string, stderr io.Writer) error {
	n := m.CallerLane()
	if n == 0 || os.Getenv("AW_PHASE") != "" {
		return nil
	}
	l, err := state.LaneByNumber(w.Store.DB(), n)
	if err != nil {
		return nil // Locate says what is wrong with a lane with no record
	}
	if project != "" {
		// A project the lane has not checked out yet is checked out first (lazy worktrees).
		if err := w.CheckOut(ctx, m, l, []string{project}, stderr); err != nil {
			return err
		}
	}
	need := lifecycle.Needed(w.Cfg, project, after)
	said, tried := "", false
	// With lazy setup, the first command that needs a project sets it up, here in the foreground,
	// once nothing else is running the lane's setup (docs/spec/sessions.md, "Lazy per-project setup").
	for {
		if l, err = state.LaneByNumber(w.Store.DB(), n); err != nil {
			return err
		}
		steps, err := state.Steps(w.Store.DB(), l.Number, l.Generation)
		if err != nil {
			return err
		}
		waiting, why := "", ""
		for _, s := range steps {
			if need(s.Name) && !s.Finished() && s.Status != state.StepFailed {
				waiting = s.Name
				if s.Status == state.StepWaiting {
					why = s.Detail
				}
				break
			}
		}
		if waiting == "" {
			break // everything it needs has finished, or failed
		}
		if lifecycle.Busy(w.Store.DB(), l) {
			if err := lifecycle.Recover(ctx, w.Store); err != nil {
				return err
			}
			if why != "" && why != said {
				said = why
				fmt.Fprintf(stderr, "aw: %s is %s\n", waiting, why)
			} else if said == "" {
				said = waiting
				fmt.Fprintf(stderr, "aw: waiting for %s to finish\n", waiting)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		todo, err := lifecycle.Unstarted(w.Store.DB(), l, need)
		if err != nil {
			return err
		}
		if len(todo) == 0 || tried {
			break // a second pass would only repeat what the first could not finish
		}
		tried = true
		named := slices.DeleteFunc(slices.Clone(todo), func(p string) bool { return p == "" })
		if len(named) > 0 {
			fmt.Fprintf(stderr, "aw: setting up %s in lane %s, on its first use\n", strings.Join(named, ", "), ui.Clean(l.Name))
		}
		if err := w.RunSetup(ctx, m, l, stderr, named, false); err != nil && !errors.Is(err, lifecycle.ErrRunning) {
			return err
		}
	}
	// Nothing is running: whatever is left failed, or did not start.
	steps, err := state.Steps(w.Store.DB(), l.Number, l.Generation)
	if err != nil {
		return err
	}
	for _, s := range steps {
		if need(s.Name) && s.Status == state.StepFailed {
			return lifecycle.Incomplete(l.Name, s)
		}
	}
	for _, s := range steps {
		if need(s.Name) && !s.Finished() {
			return problem.Errorf("lane %s's setup did not get to %s", ui.Clean(l.Name), s.Name).WithFix(fmt.Sprintf("run aw setup %s", ui.Clean(l.Name)))
		}
	}
	return nil
}
