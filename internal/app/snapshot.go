package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/lifecycle"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/procs"
	"github.com/connor981332/agent-workspace/internal/state"
)

// Quiesce stops the lane's servers (S19), because Postgres cannot copy a database in use, and returns
// how to start them again.
func (w *App) Quiesce(ctx context.Context, m *lanes.Manager, lane int) (func() error, error) {
	b := w.Broker()
	leases, err := state.Leases(w.Store.DB())
	if err != nil {
		return nil, err
	}
	var stopped []state.Lease
	for _, l := range leases {
		if l.Lane != lane || l.State != state.LeaseHeld {
			continue
		}
		running, err := state.LeaseProcs(w.Store.DB(), l.ID)
		if err != nil {
			return nil, err
		}
		if len(running) == 0 {
			continue
		}
		for _, p := range running {
			procs.Stop(procs.Proc{PID: p.PID, Start: p.Start, Log: p.Log}, quiesceGrace)
		}
		if err := b.RecordProcs(ctx, l.ID, nil); err != nil {
			return nil, err
		}
		stopped = append(stopped, l)
	}
	return func() error {
		var failed []string
		for i := range stopped {
			l := &stopped[i]
			r, err := b.Lookup(l.Resource)
			if err == nil {
				err = w.Provision(context.WithoutCancel(ctx), m, b, r, l, nil)
			}
			if err != nil {
				failed = append(failed, fmt.Sprintf("%s (%v)", l.Resource, err))
			}
		}
		if len(failed) > 0 {
			return problem.Errorf("the lane's servers on %s did not start again", strings.Join(failed, ", ")).WithFix("run aw stop, then aw serve")
		}
		return nil
	}, nil
}

// RunRestoreHooks runs each project's restore hook (S19), which can migrate data behind the code.
func (w *App) RunRestoreHooks(ctx context.Context, m *lanes.Manager, b *broker.Broker, l state.Lane) error {
	projects := make([]string, 0, len(w.Cfg.Projects))
	for name := range w.Cfg.Projects {
		projects = append(projects, name)
	}
	slices.Sort(projects)
	dir, err := m.StateDir(l.Number)
	if err != nil {
		return err
	}
	h, err := OwnHolder(l)
	if err != nil {
		return err
	}
	for _, project := range projects {
		hook := w.Cfg.Projects[project].Lifecycle.Restore
		if hook == nil {
			continue
		}
		release := func() {}
		if len(hook.Needs) > 0 {
			if release, err = w.HoldSeats(ctx, m, b, h, hook.Needs, os.Stderr); err != nil {
				return err
			}
		}
		where, err := m.LocateIn(l.Number, project)
		if err != nil {
			release()
			return err
		}
		log := filepath.Join(dir, "logs", "setup", project+".restore.log")
		argv, err := w.HookInContainer(ctx, SetupLane{Number: l.Number, Generation: l.Generation}, project, where.Dir, append(append([]string{}, where.Env...), lifecycle.HookEnv(lifecycle.PhaseRestore, true)...), hook.Run, log)
		if err != nil {
			release()
			return err
		}
		_, err = lifecycle.Exec(ctx, lifecycle.Command{Dir: where.Dir, Env: where.Env, Run: hook.Run, Argv: argv, Timeout: time.Duration(hook.Timeout), Log: log, Phase: lifecycle.PhaseRestore, Fresh: true})
		release()
		if err != nil {
			return problem.Errorf("the data was restored, but %s's restore hook failed: %v (log %s)", project, err, log).WithFix("fix it and run the restore again")
		}
	}
	return nil
}

// quiesceGrace is how long a lane's server has to stop before a snapshot or restore.
const quiesceGrace = 10 * time.Second
