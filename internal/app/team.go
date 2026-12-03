package app

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/platform"
	"github.com/connor981332/agent-workspace/internal/runners"
	"github.com/connor981332/agent-workspace/internal/state"
)

// RunTeamCommand runs a named command in the right project and lane (R44, R51), for holder h. A
// command with needs waits its turn, holds its seats while it runs and releases them when it exits.
// A wait the human interrupts ends with status 130.
func (w *App) RunTeamCommand(ctx context.Context, h broker.Holder, name string, c *config.Command, args []string, stderr io.Writer) (int, error) {
	m, b := w.Lanes(), w.Broker()
	var err error
	if h.PID = os.Getpid(); h.PID > 0 {
		if h.Start, err = platform.ProcessIdentity(h.PID); err != nil {
			return 0, err
		}
	}
	if err := w.AwaitSetup(ctx, m, c.Project, c.After, stderr); err != nil {
		if errors.Is(err, context.Canceled) {
			return 130, nil
		}
		return 0, err
	}
	if len(c.Needs) > 0 {
		release, err := w.HoldSeats(ctx, m, b, h, c.Needs, stderr)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return 130, nil
			}
			return 0, err
		}
		defer release()
	}
	where, err := m.Locate(c.Project)
	if err != nil {
		return 0, err
	}
	leases, err := state.Leases(w.Store.DB())
	if err != nil {
		return 0, err
	}
	env := append(where.Env, SeatEnv(w.Cfg, b.Resources(), leases, h.Lane)...)
	argv := append([]string{"sh", "-c", c.Run + ` "$@"`, name}, args...)
	var d *runners.Devcontainer
	if w.Cfg.Projects[c.Project] != nil && w.Cfg.Projects[c.Project].Runner == "devcontainer" {
		if d, err = w.Devcontainer(c.Project); err != nil {
			return 0, err
		}
	}
	code, err := RunProject(ctx, d, where.Dir, env, argv)
	if err != nil {
		return 0, err
	}
	return code, nil
}
