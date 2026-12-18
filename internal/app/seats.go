package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/extproto"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/lifecycle"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/procs"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/subprocess"
)

// Broker is the resource broker, wired to the containers it checks for listeners and the
// extension that releases tokens.
func (w *App) Broker() *broker.Broker {
	return &broker.Broker{Store: w.Store, Cfg: w.Cfg, ListeningIn: func(project string, port int) bool {
		d, err := w.Devcontainer(project)
		return err == nil && d.Listening(context.Background(), port)
	}, ReleaseToken: func(ctx context.Context, r broker.Resource, l state.Lease) error {
		_, err := extproto.Call(ctx, w.WS.Owner, r.Release, "release", map[string]any{"resource": r.Name, "token": l.Token, "lane": l.Lane})
		return err
	}}
}

var envWord = regexp.MustCompile(`[^A-Z0-9]+`)

// EnvName is a name as it appears in an environment variable: upper case, other characters as _.
func EnvName(s string) string { return envWord.ReplaceAllString(strings.ToUpper(s), "_") }

// Port is the port a server listens on in a seat.
func Port(c *config.Config, s *config.Server, seat int) int {
	return s.Port + c.Lanes.PortStride*seat + c.Ports.Offset
}

// ServerOf splits a server's full name, project.server, and finds its configuration.
func ServerOf(c *config.Config, full string) (project, name string, s *config.Server) {
	project, name, _ = strings.Cut(full, ".")
	if p := c.Projects[project]; p != nil {
		s = p.Servers[name]
	}
	return project, name, s
}

// StartOrder puts each server after the servers it waits for.
func StartOrder(c *config.Config, servers []string) []string {
	var out []string
	seen := map[string]bool{}
	var visit func(string)
	visit = func(full string) {
		if seen[full] {
			return
		}
		seen[full] = true
		project, _, s := ServerOf(c, full)
		if s != nil {
			for _, a := range s.After {
				if !strings.Contains(a, ".") {
					a = project + "." + a
				}
				if strings.Contains(strings.Join(servers, " "), a) {
					visit(a)
				}
			}
		}
		out = append(out, full)
	}
	for _, s := range servers {
		visit(s)
	}
	return out
}

// Hostname is the host a lane's servers are reached at; the owner's is localhost.
func Hostname(c *config.Config, lane int) string {
	if lane == 0 {
		return "localhost"
	}
	return strings.NewReplacer("{lane}", lanes.Dir(lane, c.Lanes.Max), "{namespace}", c.Workspace.Namespace).Replace(c.Lanes.Hostname)
}

// SeatEnv is the environment a lane's commands get from its seats (lifecycle.md).
func SeatEnv(c *config.Config, resources []broker.Resource, leases []state.Lease, lane int) []string {
	var env []string
	for _, l := range leases {
		if l.Lane != lane || l.State != state.LeaseHeld {
			continue
		}
		env = append(env, fmt.Sprintf("AW_SEAT_%s=%d", EnvName(l.Resource), l.Seat))
		if l.Token != "" {
			env = append(env, fmt.Sprintf("AW_TOKEN_%s=%s", EnvName(l.Resource), l.Token))
		}
		for _, r := range resources {
			if r.Name != l.Resource {
				continue
			}
			for _, full := range r.Servers {
				if _, name, s := ServerOf(c, full); s != nil {
					env = append(env, fmt.Sprintf("AW_PORT_%s=%d", EnvName(name), Port(c, s, l.Seat)))
				}
			}
		}
	}
	return env
}

// URLsOf is each of a resource's servers' URL for a lease.
func URLsOf(c *config.Config, r broker.Resource, l state.Lease) map[string]string {
	urls := map[string]string{}
	for _, full := range r.Servers {
		if _, name, s := ServerOf(c, full); s != nil {
			urls[name] = fmt.Sprintf("http://%s:%d", Hostname(c, l.Lane), Port(c, s, l.Seat))
		}
	}
	return urls
}

// StartServers starts a process resource's servers for a lease. If one fails, those already started
// are stopped, and the caller gives the seat back.
func (w *App) StartServers(ctx context.Context, m *lanes.Manager, r broker.Resource, l state.Lease, say io.Writer) ([]state.LeaseProc, error) {
	started, _, err := w.startServers(ctx, m, r, l, say)
	return started, err
}

// startServers is StartServers, and also names the servers whose readiness nothing verified.
func (w *App) startServers(ctx context.Context, m *lanes.Manager, r broker.Resource, l state.Lease, say io.Writer) ([]state.LeaseProc, []string, error) {
	seatEnv := []string{fmt.Sprintf("AW_SEAT_%s=%d", EnvName(r.Name), l.Seat)}
	for _, full := range r.Servers {
		if _, name, s := ServerOf(w.Cfg, full); s != nil {
			seatEnv = append(seatEnv, fmt.Sprintf("AW_PORT_%s=%d", EnvName(name), Port(w.Cfg, s, l.Seat)))
		}
	}
	logs := filepath.Join(filepath.Dir(w.Store.Path()), "owner", "logs")
	if l.Lane > 0 {
		dir, err := m.StateDir(l.Lane)
		if err != nil {
			return nil, nil, err
		}
		logs = filepath.Join(dir, "logs")
	}
	if r.OnAcquire != "" {
		if err := runOnAcquire(ctx, m, r, l, seatEnv, logs, say); err != nil {
			return nil, nil, err
		}
	}
	var started []state.LeaseProc
	var unverified []string
	undo := func() {
		for _, p := range started {
			procs.Stop(procs.Proc{PID: p.PID, Start: p.Start, Log: p.Log}, 2*time.Second)
		}
	}
	for _, full := range StartOrder(w.Cfg, r.Servers) {
		project, name, s := ServerOf(w.Cfg, full)
		if s == nil {
			undo()
			return nil, nil, problem.Errorf("server %s is not configured", full).WithFix("check workspace.toml")
		}
		where, err := m.LocateIn(l.Lane, project)
		if err != nil {
			undo()
			return nil, nil, err
		}
		p := Port(w.Cfg, s, l.Seat)
		log := filepath.Join(logs, project+"."+name+".log")
		spec := procs.Spec{Command: strings.ReplaceAll(s.Command, "{port}", strconv.Itoa(p)),
			Dir: where.Dir, Env: append(where.Env, seatEnv...), Log: log, Ready: strings.ReplaceAll(s.Ready, "{port}", strconv.Itoa(p))}
		var listening func(context.Context) bool
		if s.Port > 0 {
			listening = w.listening(project, p)
		}
		// The default check needs the port to be this server's alone: something already there would
		// answer for it. An explicit ready command is trusted to tell the difference.
		if spec.Ready == "" && s.WaitForPort && listening != nil && listening(ctx) {
			undo()
			return nil, nil, problem.Errorf("server %s did not start: port %d is already in use, so aw could not tell whether the server came up", full, p).
				WithFix(fmt.Sprintf("stop what listens on port %d, or set ready for %s", p, full))
		}
		if spec.Ready == "" && s.WaitForPort {
			spec.Listening = listening
		}
		r, err := w.RunnerFor(project, SetupLane{})
		if err == nil {
			err = r.Supervise(ctx, &spec, os.Stderr)
		}
		if err != nil {
			undo()
			return nil, nil, fmt.Errorf("server %s did not start: %w", full, err)
		}
		if say != nil {
			wait := ""
			switch {
			case spec.Ready != "":
				wait = ", waiting until it is ready"
			case spec.Listening != nil:
				wait = ", waiting until it listens"
			}
			fmt.Fprintf(say, "aw: starting %s on port %d (log %s)%s\n", full, p, log, wait)
		}
		proc, err := procs.StartChecked(ctx, spec)
		if err != nil {
			undo()
			if ctx.Err() != nil {
				return nil, nil, fmt.Errorf("server %s did not start: %w; its log is %s", full, ctx.Err(), log)
			}
			e := problem.Errorf("server %s did not start: %w", full, err).WithFix("its log is " + log)
			if t := lifecycle.Tail(log); t != "" {
				return nil, nil, fmt.Errorf("%w\nThe end of its log:\n%s", e, t)
			}
			return nil, nil, e
		}
		if !proc.Verified {
			unverified = append(unverified, full)
			if say != nil {
				why := "wait_for_port = false"
				if s.WaitForPort {
					why = "it has no port to check"
				}
				fmt.Fprintf(say, "aw: warning: %s is running, but its readiness was not verified (%s)\n", full, why)
			}
		}
		started = append(started, state.LeaseProc{Server: full, PID: proc.PID, Start: proc.Start, Log: log})
	}
	return started, unverified, nil
}

// listening is the default readiness check for a server on port: a TCP connection on the host, or
// for a server in a devcontainer a listening socket inside it, since Docker's proxy accepts on the
// host whether or not anything listens. nil when there is no port to check.
func (w *App) listening(project string, port int) func(context.Context) bool {
	if port <= 0 {
		return nil
	}
	if w.Cfg.Projects[project].InContainer() {
		return func(ctx context.Context) bool {
			d, err := w.Devcontainer(project)
			return err == nil && d.Listening(ctx, port)
		}
	}
	return func(ctx context.Context) bool { return procs.Dial(ctx, port) }
}

// runOnAcquire runs a process resource's handoff hook for the lane taking a seat, in its root, with
// its environment, before its servers start (0.1.5 change requests, F6). A failure stops the grant,
// with the end of the hook's log.
func runOnAcquire(ctx context.Context, m *lanes.Manager, r broker.Resource, l state.Lease, seatEnv []string, logs string, say io.Writer) error {
	where, err := m.LocateIn(l.Lane, "")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(logs, 0o755); err != nil {
		return err
	}
	log := filepath.Join(logs, r.Name+".on_acquire.log")
	f, err := os.Create(log)
	if err != nil {
		return err
	}
	defer f.Close()
	if say != nil {
		fmt.Fprintf(say, "aw: running %s's on_acquire for seat %d (log %s)\n", r.Name, l.Seat, log)
	}
	c := subprocess.Cmd{Argv: []string{"sh", "-c", r.OnAcquire}, Dir: where.Dir, Stdout: f, Stderr: f,
		Env: append(append(slices.Clone(where.Env), seatEnv...), "AW_RESOURCE="+r.Name)}
	if err := c.Run(ctx); err != nil {
		p := problem.Errorf("%s's on_acquire failed (%v), so the seat was given back", r.Name, subprocess.Reason(err)).
			WithFix(fmt.Sprintf("fix it, and run aw serve %s again; its log is %s", r.Name, log))
		if t := lifecycle.Tail(log); t != "" {
			return fmt.Errorf("%w\nThe end of its log:\n%s", p, t)
		}
		return p
	}
	return nil
}

// Provision makes a granted seat real: a process resource's servers, or a scripted token. On failure
// the caller gives the seat back.
func (w *App) Provision(ctx context.Context, m *lanes.Manager, b *broker.Broker, r broker.Resource, l *state.Lease, say io.Writer) error {
	_, err := w.ProvisionChecked(ctx, m, b, r, l, say)
	return err
}

// ProvisionChecked is Provision, and also names the servers it started whose readiness nothing
// verified. Servers already running on the seat are not started again, and not named.
func (w *App) ProvisionChecked(ctx context.Context, m *lanes.Manager, b *broker.Broker, r broker.Resource, l *state.Lease, say io.Writer) ([]string, error) {
	if r.Kind == "process" {
		running, err := state.LeaseProcs(w.Store.DB(), l.ID)
		if err != nil || len(running) > 0 {
			return nil, err
		}
		started, unverified, err := w.startServers(ctx, m, r, *l, say)
		if err != nil {
			return nil, err
		}
		if err := b.RecordProcs(ctx, l.ID, started); err != nil {
			// The seat goes back with the caller's GiveBack; what was started must not outlive it.
			for _, p := range started {
				procs.Stop(procs.Proc{PID: p.PID, Start: p.Start, Log: p.Log}, 2*time.Second)
			}
			return nil, err
		}
		return unverified, nil
	}
	if l.Token != "" || r.Acquire == "" {
		return nil, nil
	}
	reply, err := extproto.Call(ctx, w.WS.Owner, r.Acquire, "acquire", map[string]any{"resource": r.Name, "lane": l.Lane, "seat": l.Seat})
	if err != nil {
		return nil, err
	}
	token, _ := reply["token"].(string)
	if token == "" {
		return nil, problem.Errorf("%s acquire returned no token", r.Acquire).WithFix(`it must write {"ok": true, "token": "…"}`)
	}
	l.Token = token
	return nil, w.Store.Write(ctx, func(tx *sql.Tx) error { return state.UpdateLease(tx, *l) })
}

// GiveBack releases a seat whose provisioning failed.
func GiveBack(b *broker.Broker, lane int, name string, cause error) error {
	if _, _, err := b.Release(context.Background(), lane, name); err != nil && !errors.Is(err, broker.ErrNotHeld) {
		return fmt.Errorf("%w; giving the seat back also failed (%v)", cause, err)
	}
	return cause
}

// HoldSeats waits for the resources, makes the seats real, and returns how to give them back. A
// cancelled wait leaves the queue and returns the context's error.
func (w *App) HoldSeats(ctx context.Context, m *lanes.Manager, b *broker.Broker, h broker.Holder, needs []string, stderr io.Writer) (func(), error) {
	var resources []broker.Resource
	for _, need := range needs {
		r, err := b.Lookup(need)
		if err != nil {
			return nil, err
		}
		resources = append(resources, r)
	}
	release := func() {
		for _, r := range resources {
			if stopping, grace, err := b.Release(context.Background(), h.Lane, r.Name); err == nil {
				for _, p := range stopping {
					procs.Stop(p, grace)
				}
			} else if !errors.Is(err, broker.ErrNotHeld) {
				fmt.Fprintf(stderr, "aw: warning: releasing %s: %v\n", r.Name, err)
			}
		}
	}
	said := false
	for {
		out, err := b.Request(ctx, h, needs)
		if err != nil {
			return nil, err
		}
		broker.Stop(ctx, out.Evicted)
		if out.Granted {
			for i := range out.Leases {
				l := &out.Leases[i]
				r, err := b.Lookup(l.Resource)
				if err != nil {
					release()
					return nil, err
				}
				if err := w.Provision(ctx, m, b, r, l, os.Stderr); err != nil {
					release()
					return nil, err
				}
			}
			return release, nil
		}
		if !said {
			said = true
			fmt.Fprintf(stderr, "aw: waiting for %v\n", needs)
		}
		select {
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Release gives up lane's seat, or place in line, on resource. It returns what stops the lane's
// servers on the seat, to call once the store is closed, so that a slow stop holds no lock.
func (w *App) Release(ctx context.Context, b *broker.Broker, lane int, resource string) (stop func(), err error) {
	running, grace, err := b.Release(ctx, lane, resource)
	return func() {
		for _, p := range running {
			procs.Stop(p, grace)
		}
	}, err
}
