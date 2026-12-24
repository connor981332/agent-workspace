package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// inLane is the lane this command runs in, for snapshots: a lane's data is what they copy.
func inLane(w *app.App, m *lanes.Manager, verb string) (state.Lane, error) {
	n := m.CallerLane()
	if n == 0 {
		return state.Lane{}, fmt.Errorf("aw %s acts on a lane's data → run it in the lane's directory", verb)
	}
	return state.LaneByNumber(w.Store.DB(), n)
}

func newSnapshotCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "snapshot <name>",
		Short: "Copy this lane's data under a name that every lane can restore",
		Long: `Copy this lane's data under a name. Names are shared across the workspace, so that one onboarded
snapshot can seed other lanes, and a name in use is never overwritten. The lane's servers stop while
the copy is made, and start again afterwards.`,
		Args: cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			stdout := ui.NewOut(cmd.OutOrStdout())
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			m := w.Lanes()
			l, err := inLane(w, m, "snapshot")
			if err != nil {
				return err
			}
			if err := w.AwaitSetup(cmd.Context(), m, "", nil, cmd.ErrOrStderr()); err != nil {
				return err
			}
			resume, err := w.Quiesce(cmd.Context(), m, l.Number)
			if err != nil {
				return err
			}
			taken, err := m.Data().Snapshot(cmd.Context(), m.ProviderLane(l), args[0])
			if rerr := resume(); rerr != nil && err == nil {
				err = rerr
			}
			if err != nil {
				return err
			}
			stdout.Printf("Took snapshot %s of %s.\n", ui.Clean(args[0]), strings.Join(taken, ", "))
			return nil
		}),
	}
}

func newRestoreCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restore <name>",
		Short: "Replace this lane's data with a named snapshot",
		Long: `Replace this lane's data with a named snapshot, then run each project's restore hook, which can
migrate data behind the code. The lane's servers stop first and start again afterwards.`,
		Args: cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			stdout := ui.NewOut(cmd.OutOrStdout())
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			m := w.Lanes()
			l, err := inLane(w, m, "restore")
			if err != nil {
				return err
			}
			if err := w.AwaitSetup(cmd.Context(), m, "", nil, cmd.ErrOrStderr()); err != nil {
				return err
			}
			resume, err := w.Quiesce(cmd.Context(), m, l.Number)
			if err != nil {
				return err
			}
			restored, err := m.Data().Restore(cmd.Context(), m.ProviderLane(l), args[0])
			if err == nil {
				err = w.RunRestoreHooks(cmd.Context(), m, w.Broker(), l)
			}
			if rerr := resume(); rerr != nil && err == nil {
				err = rerr
			}
			if err != nil {
				return err
			}
			stdout.Printf("Restored %s from snapshot %s.\n", strings.Join(restored.Data, ", "), ui.Clean(args[0]))
			switch {
			case len(restored.Kept) > 0 && restored.Legacy:
				stdout.Printf("Left %s as it was: snapshot %s has no copy of it, and was taken before aw recorded which data a snapshot leaves out.\n", strings.Join(restored.Kept, ", "), ui.Clean(args[0]))
			case len(restored.Kept) > 0:
				stdout.Printf("Left %s as it was: snapshot %s has no copy of it.\n", strings.Join(restored.Kept, ", "), ui.Clean(args[0]))
			}
			return nil
		}),
	}
}

func newSnapshotsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "snapshots",
		Short: "List the workspace's named snapshots",
		Args:  cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			stdout := ui.NewOut(cmd.OutOrStdout())
			ws, _, err := loadConfig()
			if err != nil {
				return err
			}
			dir, err := ws.StateDir()
			if err != nil {
				return err
			}
			store, err := state.Open(dir, state.ReadOnly)
			if errors.Is(err, state.ErrNoState) {
				if asJSON {
					return writeJSON(cmd.OutOrStdout(), []state.Snapshot{})
				}
				return nil
			}
			if err != nil {
				return err
			}
			defer store.Close()
			list, err := state.Snapshots(store.DB())
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), list)
			}
			for _, s := range list {
				switch s.Membership {
				case state.SnapshotAbsent:
					continue // the block was not ready: the snapshot holds nothing of it
				case state.SnapshotPending:
					stdout.Printf("%-24s %-10s incomplete: %s left from a failed snapshot\n", ui.Clean(s.Name), ui.Clean(s.Data), ui.Clean(strings.Join(s.Objects, ", ")))
					continue
				}
				stdout.Printf("%-24s %-10s taken %s\n", ui.Clean(s.Name), ui.Clean(s.Data), s.Created)
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the snapshots as JSON")
	return cmd
}
