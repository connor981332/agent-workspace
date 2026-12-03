package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/lifecycle"
	"github.com/connor981332/agent-workspace/internal/platform"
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
	m.Progress = func(line string) { fmt.Fprintln(stderr, "aw: "+line) }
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
// claim time and those projects' own (lazy setup).
func (w *App) RunSetup(ctx context.Context, m *lanes.Manager, l state.Lane, out io.Writer, projects []string) error {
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
		After:    func(ctx context.Context) error { return m.Data().Discover(ctx, m.ProviderLane(l)) },
		Projects: projects,
		Owner:    w.WS.Owner,
	}
	if sd, err := w.WS.StateDir(); err == nil {
		r.CacheDir = sd
	}
	return r.Run(ctx)
}
