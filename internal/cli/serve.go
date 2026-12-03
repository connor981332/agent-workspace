package cli

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/procs"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/timing"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// queuedError exits with ExitQueued: not a failure, but the caller does not have the seat yet.
type queuedError struct{ message string }

func (e *queuedError) Error() string { return e.message }

// pairSession reports whether this process belongs to a live pair session.
func pairSession(w *app.App) bool {
	ids, _ := issuedIdentities()
	for _, id := range ids {
		if rec, err := state.SessionByHarnessID(w.Store.DB(), id.harness, id.id); err == nil && rec.Pair && rec.State == state.SessionActive && rec.Alive() {
			return true
		}
	}
	return false
}

// holder says who is asking. The owner is the human, or a pair session acting for the human (R61). An
// agent in the owner checkout with no lane is neither.
func holder(w *app.App, m *lanes.Manager) (broker.Holder, error) {
	n := m.CallerLane()
	if n == 0 {
		if why := agentContext(); why != "" && !pairSession(w) {
			return broker.Holder{}, fmt.Errorf(`seats go to lanes, and the owner's seat to the human; this is an agent session with no lane (%s) → run bin/aw attach "<what you are working on>" and work in the lane root`, why)
		}
		return broker.Holder{Name: "owner"}, nil
	}
	l, err := state.LaneByNumber(w.Store.DB(), n)
	if err != nil {
		return broker.Holder{}, fmt.Errorf("this lane has no record in the state (%v) → run aw doctor", err)
	}
	return broker.Holder{Lane: n, Generation: l.Generation, Name: l.Name}, nil
}

// served is what a seat gives its holder, for output.
type served struct {
	Resource string            `json:"resource"`
	Seat     int               `json:"seat"`
	Token    string            `json:"token,omitempty"`
	URLs     map[string]string `json:"urls,omitempty"`
}

func newServeCmd() *cobra.Command {
	var wait, asJSON bool
	cmd := &cobra.Command{
		Use:   "serve <resource> [--wait]",
		Short: "Take a seat on a resource, and start its servers",
		Long: `Take a seat on a resource. For a process resource, aw starts its servers for this lane on the seat's
ports. For a token resource, it hands out a token. If every seat is taken, this joins the queue,
says its position and exits with status 3; you are told on a later tool call when a seat is yours.
With --wait it waits in the foreground instead. The owner goes to the front of the queue.`,
		Args: cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			m, b := manager(w), w.Broker()
			r, err := b.Lookup(args[0])
			if err != nil {
				return err
			}
			h, err := holder(w, m)
			if err != nil {
				return err
			}
			// A server needs what its project's setup makes, and a held seat should not wait for it.
			for _, full := range r.Servers {
				project, _, _ := strings.Cut(full, ".")
				if err := awaitSetup(cmd.Context(), w, m, project, nil, cmd.ErrOrStderr()); err != nil {
					return err
				}
			}
			if r.Kind == "token" && h.Lane > 0 {
				if ids, _ := issuedIdentities(); len(ids) == 1 {
					if rec, err := state.SessionByHarnessID(w.Store.DB(), ids[0].harness, ids[0].id); err == nil {
						h.PID, h.Start = rec.PID, rec.PIDStart
					}
				}
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
			defer stop()
			out, err := b.Request(ctx, h, []string{r.Name})
			if err != nil {
				return err
			}
			position := 0
			for wait && !out.Granted {
				if p := out.Positions[r.Name]; p != position {
					position = p
					fmt.Fprintf(cmd.ErrOrStderr(), "aw: waiting for a seat on %s: position %d in line\n", r.Name, p)
				}
				select {
				case <-ctx.Done():
					// Leaving the line is the human's choice: the place must not stay behind.
					if _, _, err := b.Release(context.Background(), h.Lane, r.Name); err != nil && !errors.Is(err, broker.ErrNotHeld) {
						return err
					}
					return errors.New("stopped waiting, and left the queue")
				case <-time.After(100 * time.Millisecond):
				}
				if out, err = b.Request(ctx, h, []string{r.Name}); err != nil {
					return err
				}
			}
			for _, e := range out.Evicted {
				fmt.Fprintf(cmd.ErrOrStderr(), "aw: stopping %s, held by lane %s\n", e.Resource, ui.Clean(e.Lane))
			}
			broker.Stop(ctx, out.Evicted)
			if !out.Granted {
				msg := fmt.Sprintf("position %d in line for %s → you will be told when a seat is yours; or wait with bin/aw serve %s --wait", out.Positions[r.Name], r.Name, r.Name)
				if asJSON {
					_ = writeJSON(cmd.OutOrStdout(), map[string]any{"queued": true, "resource": r.Name, "position": out.Positions[r.Name]})
				}
				return &queuedError{msg}
			}
			l := out.Leases[0]
			if err := w.Provision(ctx, m, b, r, &l, cmd.ErrOrStderr()); err != nil {
				return app.GiveBack(b, h.Lane, r.Name, err)
			}
			res := served{Resource: r.Name, Seat: l.Seat, Token: l.Token}
			if r.Kind == "process" {
				res.URLs = app.URLsOf(w.Cfg, r, l)
			}
			stdout := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(stdout, res)
			}
			fmt.Fprintf(stdout, "Holding seat %d on %s.\n", l.Seat, r.Name)
			if position > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "aw: a seat on %s is yours, after waiting at position %d\n", r.Name, position)
			}
			if res.Token != "" {
				fmt.Fprintf(stdout, "  token %s (AW_TOKEN_%s)\n", ui.Clean(res.Token), app.EnvName(r.Name))
			}
			for _, full := range r.Servers {
				if _, name, _ := app.ServerOf(w.Cfg, full); res.URLs[name] != "" {
					fmt.Fprintf(stdout, "  %s %s\n", name, res.URLs[name])
				}
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "wait in the foreground for a seat")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return cmd
}

func newStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop <resource>",
		Short: "Give up a seat, or a place in line, and stop this lane's servers on it",
		Args:  cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			t := timing.Start()
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			t.Mark("open")
			m, b := manager(w), w.Broker()
			r, err := b.Lookup(args[0])
			if err != nil {
				return err
			}
			h, err := holder(w, m)
			if err != nil {
				return err
			}
			stop, grace, err := b.Release(cmd.Context(), h.Lane, r.Name)
			t.Mark("release")
			w.Close()
			t.Mark("close")
			if timing.Debug() {
				t.Report(cmd.ErrOrStderr(), "stop")
			}
			if errors.Is(err, broker.ErrNotHeld) {
				fmt.Fprintf(cmd.OutOrStdout(), "This lane holds no seat on %s.\n", r.Name)
				return nil
			}
			if err != nil {
				return err
			}
			for _, p := range stop {
				procs.Stop(p, grace)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Released %s.\n", r.Name)
			return nil
		}),
	}
}

func newQueueCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "queue",
		Short: "Show who holds and who waits for each resource",
		Long:  "Show who holds and who waits for each resource. It only reads: a dead holder is shown, and left for the next command that changes something to recover.",
		Args:  cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			ws, cfg, err := loadConfig()
			if err != nil {
				return err
			}
			dir, err := ws.StateDir()
			if err != nil {
				return err
			}
			type row struct {
				Resource string             `json:"resource"`
				Capacity int                `json:"capacity"`
				Holders  []state.Lease      `json:"holders"`
				Waiting  []state.QueueEntry `json:"waiting"`
			}
			var rows []row
			b := &broker.Broker{Cfg: cfg}
			var leases []state.Lease
			var queue []state.QueueEntry
			store, err := state.Open(dir, state.ReadOnly)
			switch {
			case errors.Is(err, state.ErrNoState):
			case err != nil:
				return err
			default:
				defer store.Close()
				if leases, err = state.Leases(store.DB()); err != nil {
					return err
				}
				if queue, err = state.QueueEntries(store.DB()); err != nil {
					return err
				}
			}
			for _, r := range b.Resources() {
				one := row{Resource: r.Name, Capacity: r.Capacity, Holders: []state.Lease{}, Waiting: []state.QueueEntry{}}
				for _, l := range leases {
					if l.Resource == r.Name {
						one.Holders = append(one.Holders, l)
					}
				}
				for _, e := range queue {
					if e.Resource == r.Name {
						one.Waiting = append(one.Waiting, e)
					}
				}
				rows = append(rows, one)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				if rows == nil {
					rows = []row{}
				}
				return writeJSON(out, map[string]any{"resources": rows})
			}
			who := func(lane int, name string) string {
				if lane == 0 {
					return "owner"
				}
				return ui.Clean(name)
			}
			for _, r := range rows {
				fmt.Fprintf(out, "%s (%d of %d)\n", r.Resource, len(r.Holders), r.Capacity)
				for _, l := range r.Holders {
					fmt.Fprintf(out, "  seat %d  %-20s %s\n", l.Seat, who(l.Lane, l.LaneName), l.State)
				}
				for i, e := range r.Waiting {
					fmt.Fprintf(out, "  %d. waiting  %s\n", i+1, who(e.Lane, e.LaneName))
				}
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the queue as JSON")
	return cmd
}
