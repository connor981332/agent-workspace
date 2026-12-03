package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/platform"
	"github.com/connor981332/agent-workspace/internal/runners"
	"github.com/connor981332/agent-workspace/internal/state"
)

// teamCommandNamed finds a team command, for a first argument aw itself does not know. A workspace
// whose configuration cannot be read has none: the usual usage error says what is wrong.
func teamCommandNamed(root *cobra.Command, args []string) (*config.Command, bool) {
	if len(args) == 0 || len(args[0]) == 0 || args[0][0] == '-' || slices.ContainsFunc(root.Commands(), func(c *cobra.Command) bool { return c.Name() == args[0] || c.HasAlias(args[0]) }) {
		return nil, false
	}
	if args[0] == "help" || args[0] == "completion" {
		return nil, false
	}
	_, c, err := loadConfig()
	if err != nil || c.Commands[args[0]] == nil {
		return nil, false
	}
	return c.Commands[args[0]], true
}

// runTeamCommand runs a named command in the right project and lane (R44, R51). A command with needs
// waits its turn, holds its seats while it runs and releases them when it exits.
func runTeamCommand(name string, c *config.Command, args []string, stdout, stderr io.Writer) (int, error) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	w, err := openForWrite()
	if err != nil {
		return ExitError, err
	}
	defer w.Close()
	m, b := manager(w), w.Broker()
	h, err := holder(w, m)
	if err != nil {
		return ExitError, err
	}
	if h.PID = os.Getpid(); h.PID > 0 {
		if h.Start, err = platform.ProcessIdentity(h.PID); err != nil {
			return ExitError, err
		}
	}
	if err := awaitSetup(ctx, w, m, c.Project, c.After, stderr); err != nil {
		if errors.Is(err, context.Canceled) {
			return 130, nil
		}
		return ExitError, err
	}
	if len(c.Needs) > 0 {
		release, err := w.HoldSeats(ctx, m, b, h, c.Needs, stderr)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return 130, nil
			}
			return ExitError, err
		}
		defer release()
	}
	where, err := m.Locate(c.Project)
	if err != nil {
		return ExitError, err
	}
	leases, err := state.Leases(w.Store.DB())
	if err != nil {
		return ExitError, err
	}
	env := append(where.Env, app.SeatEnv(w.Cfg, b.Resources(), leases, h.Lane)...)
	argv := append([]string{"sh", "-c", c.Run + ` "$@"`, name}, args...)
	var d *runners.Devcontainer
	if w.Cfg.Projects[c.Project] != nil && w.Cfg.Projects[c.Project].Runner == "devcontainer" {
		if d, err = w.Devcontainer(c.Project); err != nil {
			return ExitError, err
		}
	}
	code, err := app.RunProject(ctx, d, where.Dir, env, argv)
	if err != nil {
		return ExitError, err
	}
	return code, nil
}
