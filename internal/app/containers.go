package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/modules"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/procs"
	"github.com/connor981332/agent-workspace/internal/runners"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// KeepCommand is the hidden command that keeps a process in a container attached to the host.
const KeepCommand = "__keep"

// DevcontainerIn is a project's devcontainer, outside any lane's setup.
func DevcontainerIn(ws *workspace.Workspace, c *config.Config, project string) (*runners.Devcontainer, error) {
	return devcontainerFor(ws, c, project, SetupLane{})
}

// SetupLane is the lane setup asking for a container, or the zero value for anything else. Its own
// setup is not a use of the container, and its entering the container is recorded for the others.
type SetupLane struct{ Number, Generation int }

func devcontainerFor(ws *workspace.Workspace, c *config.Config, project string, req SetupLane) (*runners.Devcontainer, error) {
	if p := c.Projects[project]; p == nil || !p.InContainer() {
		return nil, problem.Errorf("project %q does not run in a devcontainer", project).WithFix(fmt.Sprintf("set [projects.%s] runner = \"devcontainer\"", project))
	}
	dir, err := ws.StateDir()
	if err != nil {
		return nil, err
	}
	d, err := runners.NewDevcontainer(c, ws.Owner, project, dir)
	if err != nil {
		return nil, err
	}
	// Whichever project starts first brings up what the projects share (F7).
	d.BeforeStart = InfraOf(ws, c).Up
	d.InUse = func(ctx context.Context, id string) ([]string, error) {
		store, err := state.Open(dir, state.ReadOnly)
		if errors.Is(err, state.ErrNoState) {
			if id == "" {
				return nil, nil
			}
			return d.Sessions(ctx, id)
		}
		if err != nil {
			return nil, err
		}
		defer store.Close()
		return InUse(ctx, c, store.DB(), d, id, dir, req.Number)
	}
	if req.Number > 0 {
		d.Entered = func() error { return recordEntered(dir, c, req, project) }
	}
	d.Keeper = keeper
	return d, nil
}

// keeper is the host command that runs a keeper for spec: aw's hidden keep command.
func keeper(spec procs.KeepSpec) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	return []string{exe, KeepCommand, string(data)}, nil
}

// RunnerFor is where a project's commands run: its dev container, or the host. lane is the lane
// whose setup asks, or the zero value for anything else.
func (w *App) RunnerFor(project string, lane SetupLane) (runners.Runner, error) {
	if !w.Cfg.Projects[project].InContainer() {
		return runners.Host{}, nil
	}
	d, err := devcontainerFor(w.WS, w.Cfg, project, lane)
	if err != nil {
		return nil, err
	}
	return d, nil
}

// enteredPath is where a lane's setup records that it has used a project's container.
func enteredPath(stateDir string, c *config.Config, lane int, project string) string {
	return filepath.Join(stateDir, "lanes", lanes.Dir(lane, c.Lanes.Max), "containers", project)
}

// recordEntered notes, for the setup's generation, that the lane's setup has used the container.
func recordEntered(stateDir string, c *config.Config, req SetupLane, project string) error {
	path := enteredPath(stateDir, c, req.Number, project)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strconv.Itoa(req.Generation)+"\n"), 0o600)
}

// Entered says whether a setup in progress has used the project's container. What cannot be read
// counts as a use, since the container is then not proven idle.
func Entered(stateDir string, c *config.Config, s state.Setup, project string) bool {
	data, err := os.ReadFile(enteredPath(stateDir, c, s.Lane, project))
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	gen, err := strconv.Atoi(strings.TrimSpace(string(data)))
	return err != nil || gen == s.Generation
}

func (w *App) Devcontainer(project string) (*runners.Devcontainer, error) {
	return DevcontainerIn(w.WS, w.Cfg, project)
}

// HookInContainer returns the command that runs a hook in its project's container, or nil for a
// project on the host. What starting the container says goes to the hook's log.
// lane is the lane whose setup runs the hook, or the zero value for the owner.
func (w *App) HookInContainer(ctx context.Context, lane SetupLane, project, dir string, env []string, run, log string) ([]string, error) {
	r, err := w.RunnerFor(project, lane)
	if err != nil {
		return nil, err
	}
	if _, onHost := r.(runners.Host); onHost {
		return nil, nil
	}
	if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(log, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := procs.Spec{Command: run, Dir: dir, Env: env, Log: log}
	if err := r.Supervise(ctx, &s, f); err != nil {
		return nil, err
	}
	return s.Argv, nil
}

// InUse says what is using a project's container (R49): lanes or the owner holding seats on its
// servers, other lanes' setups in progress that have used it, and anything attached to it. The
// setup of lane self (0 for none) is the caller, and does not count.
func InUse(ctx context.Context, cfg *config.Config, q state.Querier, d *runners.Devcontainer, id, stateDir string, self int) ([]string, error) {
	var out []string
	b := broker.ForConfig(cfg)
	leases, err := state.Leases(q)
	if err != nil {
		return nil, err
	}
	for _, l := range leases {
		r, err := b.Lookup(l.Resource)
		if err != nil {
			return nil, problem.Errorf("the configuration no longer defines leased resource %s", ui.Clean(l.Resource)).
				WithFix(fmt.Sprintf("restore its configuration, stop its holder with aw stop %s, then retry", ui.Clean(l.Resource)))
		}
		if !slices.ContainsFunc(r.Servers, func(s string) bool { return strings.HasPrefix(s, d.Project+".") }) {
			continue
		}
		who := "the owner"
		if l.Lane > 0 {
			who = "lane " + ui.Clean(l.LaneName)
		}
		out = append(out, fmt.Sprintf("%s holds a seat on %s", who, l.Resource))
	}
	setups, err := state.ActiveSetups(q)
	if err != nil {
		return nil, err
	}
	for _, s := range setups {
		if s.Lane == self {
			continue
		}
		if Entered(stateDir, cfg, s, d.Project) {
			out = append(out, fmt.Sprintf("lane %d is setting up in it", s.Lane))
		}
	}
	if id != "" {
		sessions, err := d.Sessions(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, s := range sessions {
			out = append(out, "attached: "+ui.Clean(s))
		}
	}
	return out, nil
}

func InfraOf(ws *workspace.Workspace, c *config.Config) *runners.Infra {
	services, ports := modules.Services(ws.Owner)
	return runners.NewInfra(ws.Owner, c.Workspace.Namespace, services, ports, c.Ports.Offset)
}
