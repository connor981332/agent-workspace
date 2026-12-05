package cli

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/lifecycle"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// retrySetup is aw setup <lane>: the lane's setup, in the foreground.
func retrySetup(cmd *cobra.Command, ref string, projects []string) error {
	stdout := ui.NewOut(cmd.OutOrStdout())
	stderr := ui.NewOut(cmd.ErrOrStderr())
	w, err := openForWrite()
	if err != nil {
		return err
	}
	defer w.Close()
	m := w.Lanes()
	l, err := m.Resolve(ref)
	if err != nil {
		return err
	}
	if why := unguardedAgent(); why != "" && m.CallerLane() != l.Number {
		return fmt.Errorf("an agent may only rerun its own lane's setup, and this looks like an agent session (%s) outside lane %s → ask the human to run it", why, ui.Clean(l.Name))
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	// A lane made before the configuration declared a secret or local file gets it now: the step
	// that fails for want of it is often two steps away from the cause.
	added, notes, err := m.Reconcile(ctx, l)
	if err != nil {
		return err
	}
	for _, a := range added {
		stderr.Printf("aw: %s, which the configuration added since the lane was made\n", ui.Clean(a))
	}
	for _, n := range notes {
		stderr.Printf("aw: note: %s\n", ui.Clean(n))
	}
	for _, p := range projects {
		if _, ok := w.Cfg.Projects[p]; !ok {
			return fmt.Errorf("there is no project named %q → aw config get projects lists them", p)
		}
	}
	if len(projects) == 0 {
		projects = nil // every step
	}
	err = w.RunSetup(ctx, m, l, cmd.ErrOrStderr(), projects, true)
	if errors.Is(err, lifecycle.ErrRunning) {
		return fmt.Errorf("lane %s's setup is already running → wait for it; aw shows its progress", ui.Clean(l.Name))
	}
	if err != nil {
		return err
	}
	stdout.Printf("Lane %s is set up.\n", ui.Clean(l.Name))
	return nil
}

func newBackgroundSetupCmd() *cobra.Command {
	return &cobra.Command{
		Use:    app.BackgroundSetup + " <lane number>",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			n, err := strconv.Atoi(args[0])
			if err != nil {
				return err
			}
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			l, err := state.LaneByNumber(w.Store.DB(), n)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
			defer stop()
			var projects []string
			if lifecycle.Lazy(w.Cfg) {
				projects = []string{} // the steps at claim time; each project's wait for its first use
			}
			return w.RunSetup(ctx, w.Lanes(), l, nil, projects, false)
		}),
	}
}
