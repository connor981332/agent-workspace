package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/connor981332/agent-workspace/internal/config"
	gitrun "github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/harness/descriptor"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/lifecycle"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// Mode is how much of the workspace a command opens.
type Mode int

const (
	// ConfigOnly finds the workspace and reads its configuration, from the compiled cache when it
	// is fresh. It writes nothing and opens no state.
	ConfigOnly Mode = iota
	// Read also opens the state read-only. It never refreshes the cache, migrates or fetches, and
	// works before any state exists (Store is then nil).
	Read
	// Write refreshes a stale compiled cache, opens the state for writing, and recovers what dead
	// processes left: sessions, seats and setups (R80).
	Write
	// Release opens only local state for a recovery command. Broken configuration never blocks
	// releasing a hold, and this mode neither fetches nor recovers unrelated resources.
	Release
)

// Options says what Open opens.
type Options struct {
	Dir     string // where the command runs; "" is the working directory
	Mode    Mode
	Version string // the framework version, which keys the compiled configuration cache
	// Lenient returns what could be opened when the configuration cannot be read, with the reason in
	// Broken, rather than failing. It is for the commands that work on a broken workspace.
	Lenient bool
}

// App is an open workspace: what a command works with, and where the flows that span components
// get their wiring.
type App struct {
	WS    *workspace.Workspace
	Cfg   *config.Config // nil only when Lenient and the configuration could not be read
	Store *state.Store   // nil in ConfigOnly, and in Read when there is no state yet
	// Broken is why the configuration could not be read, when Lenient.
	Broken error

	version string
}

// Open finds the workspace from o.Dir and opens it as o.Mode says.
func Open(ctx context.Context, o Options) (*App, error) {
	dir := o.Dir
	if dir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		dir = cwd
	}
	ws, err := workspace.Find(dir)
	if err != nil {
		return nil, err
	}
	a := &App{WS: ws, version: o.Version}
	if o.Mode == Release {
		// Configuration is optional here: state owns the hold. When it is broken, resources are
		// left for normal recovery, rather than running cleanup with guessed configuration.
		a.Cfg, a.Broken = config.Load(ws.Owner)
		if a.Cfg == nil {
			a.Cfg = &config.Config{}
		}
		sd, err := ws.StateDir()
		if err != nil {
			return nil, err
		}
		a.Store, err = state.Open(sd, state.ReadWrite)
		if err != nil {
			return nil, err
		}
		if err := a.Store.ReadOnly(); err != nil {
			a.Close()
			return nil, err
		}
		return a, nil
	}
	if o.Mode == Write {
		if err := a.openForWrite(ctx); err != nil {
			return nil, err
		}
		return a, nil
	}
	if sd, err := ws.StateDir(); err == nil {
		gitrun.LogDir = filepath.Join(sd, "logs", "git")
		if c, err := config.ReadCache(filepath.Join(sd, "config.cache"), o.Version); err == nil {
			a.Cfg = c
		}
	}
	if a.Cfg == nil {
		if a.Cfg, err = config.Load(ws.Owner); err != nil {
			if !o.Lenient {
				return nil, err
			}
			a.Cfg, a.Broken = nil, err
			return a, nil
		}
	}
	if o.Mode == ConfigOnly {
		return a, nil
	}
	sd, err := ws.StateDir()
	if err != nil {
		return nil, err
	}
	store, err := state.Open(sd, state.ReadOnly)
	if errors.Is(err, state.ErrNoState) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	a.Store = store
	return a, nil
}

// For is an App for a workspace and configuration already read, with no state open: for commands
// that read the configuration their own way.
func For(ws *workspace.Workspace, c *config.Config) *App { return &App{WS: ws, Cfg: c} }

// Lanes is a Manager wired to this App: its state, and seat holding for teardowns when the state is
// open for writing. Each call returns a new one, as each caller sets its own progress.
func (a *App) Lanes() *lanes.Manager {
	m := lanes.New(lanes.Deps{WS: a.WS, Cfg: a.Cfg, Store: a.Store, Diagnostics: os.Stderr})
	if a.Store != nil && a.Store.ReadOnly() == nil {
		m.Seats = func(ctx context.Context, l state.Lane, needs []string) (func(), error) {
			h, err := OwnHolder(l)
			if err != nil {
				return nil, err
			}
			return a.HoldSeats(ctx, m, a.Broker(), h, needs, os.Stderr)
		}
	}
	return m
}

// ReportProgress sends what m does to out, each line after prefix, for a person waiting on a long
// operation. It is the one place a Manager's progress is wired (plans/architecture.md, phase 2).
func ReportProgress(m *lanes.Manager, out *ui.Out, prefix string) {
	m.Progress = func(line string) { out.Progress(prefix + line) }
}

// Close closes the state, when it is open.
func (a *App) Close() {
	if a.Store != nil {
		a.Store.Close()
	}
}

// openForWrite loads the configuration (and refreshes the compiled cache if it is stale, which only
// state-changing commands do), opens the state for writing, and recovers.
func (a *App) openForWrite(ctx context.Context) error {
	dir, err := a.WS.StateDir()
	if err != nil {
		return err
	}
	cache := filepath.Join(dir, "config.cache")
	cfg, err := config.ReadCache(cache, a.version)
	if err != nil {
		if cfg, err = config.Load(a.WS.Owner); err != nil {
			return err
		}
		_ = config.WriteCache(cache, a.version, cfg) // a cache is an optimization; never fail on it
	}
	a.Cfg = cfg
	if err := checkSandbox(dir); err != nil {
		return err
	}
	gitrun.LogDir = filepath.Join(dir, "logs", "git")
	store, err := state.Open(dir, state.ReadWrite)
	if err != nil {
		return err
	}
	if ro := store.ReadOnly(); ro != nil {
		store.Close()
		return ro
	}
	a.Store = store
	// Every state-changing command first recovers sessions whose process has gone (R80).
	if err := a.Lanes().Recover(ctx); err != nil {
		store.Close()
		return err
	}
	if err := a.Broker().Recover(ctx); err != nil {
		store.Close()
		return err
	}
	if err := lifecycle.Recover(ctx, store); err != nil {
		store.Close()
		return err
	}
	return nil
}

// checkSandbox names the setting to change when Codex's sandbox keeps the state directory read-only
// (plan risk 7): SQLite's own error would say only that it cannot write.
func checkSandbox(dir string) error {
	if codex, _ := descriptor.Get("codex"); os.Getenv(codex.SessionEnv) == "" {
		return nil
	}
	if _, err := os.Stat(dir); err != nil {
		return nil // nothing there yet: state.Open reports what is wrong
	}
	f, err := os.CreateTemp(dir, ".sandbox-probe-*")
	if err != nil {
		root := filepath.Dir(dir)
		return problem.Errorf("aw cannot write its state in %s, because Codex's sandbox keeps it read-only", dir).
			WithFix(fmt.Sprintf("start Codex with -c 'sandbox_workspace_write.writable_roots=[\"%s\"]', or add that to its configuration", root)).
			Protecting("the state, which aw writes only where it can do so whole")
	}
	f.Close()
	return os.Remove(f.Name())
}
