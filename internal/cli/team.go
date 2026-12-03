package cli

import (
	"context"
	"io"
	"os/signal"
	"slices"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/config"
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
	h, err := w.Holder(agentContext)
	if err != nil {
		return ExitError, err
	}
	code, err := w.RunTeamCommand(ctx, h, name, c, args, stderr)
	if err != nil {
		return ExitError, err
	}
	return code, nil
}
