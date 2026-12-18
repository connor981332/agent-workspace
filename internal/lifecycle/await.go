package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// Await waits, in lane n, for the steps a command in project depends on (S12), and with lazy setup
// runs what is left of them with run, given the projects to set up. Callers that arrive together
// share one activation of each data block: one runs the setup while the others wait for it, then
// see its result, a failure included. Nothing but an explicit aw setup retries a failed step.
func Await(ctx context.Context, store *state.Store, c *config.Config, n int, project string, after []string, out io.Writer,
	run func(ctx context.Context, l state.Lane, projects []string) error) error {
	l, err := state.LaneByNumber(store.DB(), n)
	if err != nil {
		return nil // Locate says what is wrong with a lane with no record
	}
	need := Needed(c, project, after)
	said, tried := "", false
	// With lazy setup, the first command that needs a project sets it up, here in the foreground,
	// once nothing else is running the lane's setup (docs/spec/sessions.md, "Lazy per-project setup").
	for {
		if l, err = state.LaneByNumber(store.DB(), n); err != nil {
			return err
		}
		steps, err := state.Steps(store.DB(), l.Number, l.Generation)
		if err != nil {
			return err
		}
		waiting, why := "", ""
		for _, s := range steps {
			if need(s.Name) && !s.Finished() && s.Status != state.StepFailed {
				waiting = s.Name
				if s.Status == state.StepWaiting {
					why = s.Detail
				}
				break
			}
		}
		if waiting == "" {
			break // everything it needs has finished, or failed
		}
		if Busy(store.DB(), l) {
			if err := Recover(ctx, store); err != nil {
				return err
			}
			if why != "" && why != said {
				said = why
				fmt.Fprintf(out, "aw: %s is %s\n", waiting, why)
			} else if said == "" {
				said = waiting
				fmt.Fprintf(out, "aw: waiting for %s to finish\n", waiting)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		todo, err := Unstarted(c, store.DB(), l, need)
		if err != nil {
			return err
		}
		if len(todo) == 0 || tried {
			break // a second pass would only repeat what the first could not finish
		}
		named := slices.DeleteFunc(slices.Clone(todo), func(p string) bool { return p == "" })
		// Scoped data belongs to no project: when it is all that is left, the projects that demand
		// it are what select it, so the run is given them (#192).
		var pending []string
		for _, s := range steps {
			if need(s.Name) && !s.Finished() && s.Status != state.StepFailed {
				pending = append(pending, s.Name)
			}
		}
		users := []string{project}
		for _, a := range after {
			users = append(users, StepProject(a))
		}
		for _, p := range Demanders(c, users, pending) {
			if !slices.Contains(named, p) {
				named = append(named, p)
			}
		}
		if len(named) > 0 {
			fmt.Fprintf(out, "aw: setting up %s in lane %s, on its first use\n", strings.Join(named, ", "), ui.Clean(l.Name))
		}
		err = run(ctx, l, named)
		if errors.Is(err, ErrRunning) {
			// Another command took the setup first: wait for it, then look again.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		tried = true
		if err != nil {
			return err
		}
	}
	// Nothing is running: whatever is left failed, or did not start.
	steps, err := state.Steps(store.DB(), l.Number, l.Generation)
	if err != nil {
		return err
	}
	for _, s := range steps {
		if need(s.Name) && s.Status == state.StepFailed {
			return Incomplete(l.Name, s)
		}
	}
	for _, s := range steps {
		if need(s.Name) && !s.Finished() {
			return problem.Errorf("lane %s's setup did not get to %s", ui.Clean(l.Name), s.Name).WithFix(fmt.Sprintf("run aw setup %s", ui.Clean(l.Name)))
		}
	}
	return nil
}
