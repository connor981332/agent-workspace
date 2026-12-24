package lanes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// Park shelves a lane on purpose: it is protected from cleanup until it is unparked (R79). It
// returns what the lane held when it was parked, read in the same transaction, for the caller to
// give back: a later holder of the same slot is never among them.
func (m *Manager) Park(ctx context.Context, l state.Lane) (state.Lane, broker.Holdings, error) {
	var h broker.Holdings
	switch l.State {
	case state.LanePool:
		return l, h, fmt.Errorf("lane %s is in the pool, with no work to park", Dir(l.Number, m.Cfg.Lanes.Max))
	case state.LaneClaiming:
		return l, h, fmt.Errorf("lane %s is still being created → retry in a moment", l.Name)
	}
	l, err := m.setState(ctx, l, state.LaneParked, &h)
	return l, h, err
}

// Unpark returns a parked lane to working.
func (m *Manager) Unpark(ctx context.Context, l state.Lane) (state.Lane, error) {
	if l.State != state.LaneParked {
		return l, fmt.Errorf("lane %s is not parked", l.Name)
	}
	return m.setState(ctx, l, state.LaneClaimed, nil)
}

// setState moves l to state s if it is still the same allocation in the same state. With held, it
// also reads what the lane holds in that transaction.
func (m *Manager) setState(ctx context.Context, l state.Lane, s string, held *broker.Holdings) (state.Lane, error) {
	err := m.Store.Write(ctx, func(tx *sql.Tx) error {
		cur, err := state.LaneByNumber(tx, l.Number)
		if err != nil {
			return err
		}
		if !sameAllocation(cur, l) || cur.State != l.State {
			return fmt.Errorf("lane %s changed while this ran → run the command again", Dir(l.Number, m.Cfg.Lanes.Max))
		}
		if held != nil {
			if *held, err = broker.LaneHoldings(tx, cur.Number); err != nil {
				return err
			}
		}
		if cur.State == s {
			l = cur
			return nil
		}
		cur.State, cur.Updated = s, state.Now()
		l = cur
		return state.UpdateLane(tx, cur)
	})
	return l, err
}

// Discard abandons a lane's unmerged work (R27): every branch is archived under
// refs/aw/archive/<name>/<time> first, then the lane is destroyed. A lane with uncommitted work is
// refused, unless force says the human chose to lose it: committed work is still archived, and only
// the uncommitted changes go.
func (m *Manager) Discard(ctx context.Context, l state.Lane, now time.Time, force bool, release func() error) ([]string, error) {
	unlock, err := m.useLock(ctx, l.Number)
	if err != nil {
		return nil, err
	}
	defer unlock()
	current, err := state.LaneByNumber(m.Store.DB(), l.Number)
	if err != nil || !sameAllocation(current, l) || current.State != l.State {
		return nil, fmt.Errorf("lane changed; inspect it with aw sweep before discarding")
	}

	ctx, err = m.authorizeRefs(ctx)
	if err != nil {
		return nil, err
	}
	if l.State == state.LanePool || l.State == state.LaneClaiming {
		return nil, fmt.Errorf("lane %s has no work to discard", Dir(l.Number, m.Cfg.Lanes.Max))
	}
	repos, err := m.laneRepos(ctx, m.Store.DB(), l.Number)
	if err != nil {
		return nil, err
	}
	var dirty []string
	for _, r := range repos {
		if _, err := os.Stat(r.Path); err != nil {
			continue
		}
		status, err := run.In(r.Path).Run(ctx, "status", "--porcelain=v1", "-uall")
		if err != nil {
			return nil, err
		}
		status = workspace.WithoutMaterialized(r.Path, status)
		if status != "" {
			dirty = append(dirty, fmt.Sprintf("%s (%d)", repoLabel(r), strings.Count(status, "\n")))
		}
	}
	work, err := m.rootWork(l.Number, repos)
	if err != nil {
		return nil, err
	}
	if len(work) > 0 && !force {
		return nil, problem.Errorf("lane %s's root has %s, so aw discard would lose them; nothing was changed", l.Name, rootWorkText(work)).
			WithFix(fmt.Sprintf("copy what should stay from %s into %s and delete the rest, then discard again; aw discard --force loses them", m.Root(l.Number), m.WS.Owner))
	}
	if len(work) > 0 {
		dirty = append(dirty, fmt.Sprintf("the lane root (%d)", len(work)))
	}
	if len(dirty) > 0 {
		if !force {
			return nil, fmt.Errorf("lane %s has uncommitted work in %s, which aw discard would lose; nothing was changed → commit it in the lane (the commits are archived), or remove it yourself, then discard again; aw discard --force loses it",
				l.Name, strings.Join(dirty, ", "))
		}
		m.say("losing its uncommitted work in %s", strings.Join(dirty, ", "))
	}
	// Keep the allocation locked from validation through release and removal.
	// The slot may have been reused while the human considered the prompt.
	if err := release(); err != nil {
		return nil, err
	}
	stamp := now.UTC().Format("20060102-150405")
	var archived []string
	for _, r := range repos {
		owner := filepath.Join(m.WS.Owner, m.relOf(r))
		g := run.In(owner)
		for _, b := range r.Owned() {
			head, err := g.Line(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+b.Branch)
			if err != nil {
				continue
			}
			name := archiveName(l.Name, r, b.Branch)
			ref := fmt.Sprintf("refs/aw/archive/%s/%s", name, stamp)
			for n := 2; ok(g.OK(ctx, "rev-parse", "--verify", "--quiet", ref)); n++ {
				ref = fmt.Sprintf("refs/aw/archive/%s/%s-%d", name, stamp, n) // the same name, discarded within a second
			}
			if _, err := g.Run(ctx, "update-ref", ref, head, ""); err != nil {
				return archived, fmt.Errorf("archiving %s: %w; nothing was removed", branchLabel(r, b.Branch), err)
			}
			archived = append(archived, fmt.Sprintf("%s %s", branchLabel(r, b.Branch), ref))
		}
	}
	return archived, m.destroy(ctx, l, repos, true, force)
}

// FinishOptions are aw finish's arguments.
type FinishOptions struct {
	Summary string
	Plan    string            // a file inside the lane
	Who     sessions.Identity // the session finishing, which then releases the lane
}

// Finished is what aw finish recorded.
type Finished struct {
	Lane    state.Lane        `json:"lane"`
	Heads   map[string]string `json:"heads"`
	Summary string            `json:"summary"`
	Plan    string            `json:"plan,omitempty"`
	Already bool              `json:"already"` // the same heads were already handed off
	// Released says the session that finished no longer holds the lane.
	Released bool `json:"released"`
	// Holdings is what the lane held when it was released, for the caller to give back. It is empty
	// when another session still holds the lane, or the lane moved on to another allocation.
	Holdings broker.Holdings `json:"-"`
	// Incomplete says the lane's setup had not completed. The work is handed off as it is: its
	// branches are what is reviewed, and setup is for working in the lane.
	Incomplete bool `json:"incomplete,omitempty"`
}

// Finish hands a lane off for review (R78): it records the exact head of every repository and the
// handoff note, and moves the lane to ready, where it stays protected. It refuses, listing every
// problem at once, when a repository is dirty, detached, or moves while it runs. It needs no
// network: whether the branch is pushed is the human's concern when reviewing.
func (m *Manager) Finish(ctx context.Context, l state.Lane, o FinishOptions) (*Finished, error) {
	if strings.TrimSpace(o.Summary) == "" {
		return nil, fmt.Errorf(`aw finish needs a summary of the work → aw finish --summary "what changed, and what to verify"`)
	}
	steps, err := state.Steps(m.Store.DB(), l.Number, l.Generation)
	if err != nil {
		return nil, err
	}
	// A step still pending in a lane whose setup ended waits for its first use, as lazy setup and
	// project-scoped data intend (#192): only a lane left incomplete, or a failed step, is unfinished.
	incomplete := l.State == state.LaneIncomplete || slices.ContainsFunc(steps, func(s state.Step) bool { return s.Status == state.StepFailed })
	switch l.State {
	case state.LaneClaimed, state.LaneParked, state.LaneIncomplete:
	default:
		return nil, fmt.Errorf("lane %s is %s, so it cannot be finished", Dir(l.Number, m.Cfg.Lanes.Max), l.State)
	}
	repos, err := m.laneRepos(ctx, m.Store.DB(), l.Number)
	if err != nil {
		return nil, err
	}
	root := m.Root(l.Number)
	plan := ""
	var problems []string
	if o.Plan != "" {
		if plan, err = planInLane(root, o.Plan); err != nil {
			problems = append(problems, err.Error())
		}
	}
	readHeads := func() (map[string]string, []string) {
		heads := map[string]string{}
		var probs []string
		for _, r := range repos {
			g := run.In(r.Path)
			on, err := currentBranch(ctx, r)
			if err != nil {
				probs = append(probs, err.Error())
				continue
			}
			if status, err := g.Run(ctx, "status", "--porcelain=v1", "-uall"); err != nil {
				probs = append(probs, repoLabel(r)+": "+err.Error())
			} else if status = workspace.WithoutMaterialized(r.Path, status); status != "" {
				probs = append(probs, fmt.Sprintf("%s has %d uncommitted changes → commit or remove them", repoLabel(r), strings.Count(status, "\n")))
			}
			head, err := g.Line(ctx, "rev-parse", "--verify", "HEAD^{commit}")
			if err != nil {
				probs = append(probs, repoLabel(r)+": its head cannot be read")
				continue
			}
			others := map[string]string{}
			for _, b := range m.branchesOf(ctx, r) {
				if b.Branch == on.Branch {
					continue
				}
				if others[b.Branch], err = g.Line(ctx, "rev-parse", "--verify", "refs/heads/"+b.Branch); err != nil {
					probs = append(probs, branchLabel(r, b.Branch)+": its head cannot be read")
				}
			}
			handoffHeads(heads, repoKey(r), on.Branch, head, others)
		}
		return heads, probs
	}
	heads, probs := readHeads()
	problems = append(problems, probs...)
	if len(problems) > 0 {
		return nil, fmt.Errorf("lane %s was not finished:\n  %s", l.Name, strings.Join(problems, "\n  "))
	}

	if h, err := state.LatestHandoff(m.Store.DB(), l.Number, l.Generation); err == nil && h.Archived == "" {
		var old map[string]string
		if json.Unmarshal([]byte(h.Heads), &old) == nil && sameHeads(old, heads) && h.Summary == o.Summary && h.Plan == plan {
			released, held, err := m.release(ctx, o.Who, l)
			if l.State == state.LaneClaimed {
				l.State = Ready
			}
			return &Finished{Lane: l, Heads: heads, Summary: h.Summary, Plan: h.Plan, Already: true, Released: released, Holdings: held}, err
		}
	}
	// The heads must not move while the handoff is written: read them again under the lock.
	data, _ := json.Marshal(heads)
	err = m.Store.Write(ctx, func(tx *sql.Tx) error {
		again, probs := readHeads()
		if len(probs) > 0 || !sameHeads(again, heads) {
			return fmt.Errorf("lane %s was not finished: a repository changed while aw finish ran → finish again when the work is settled", l.Name)
		}
		cur, err := state.LaneByNumber(tx, l.Number)
		if err != nil || cur.Generation != l.Generation {
			return fmt.Errorf("lane %s changed while aw finish ran → run it again", Dir(l.Number, m.Cfg.Lanes.Max))
		}
		if err := state.AddHandoff(tx, state.Handoff{Lane: l.Number, Generation: l.Generation, Summary: o.Summary, Plan: plan, Heads: string(data)}); err != nil {
			return err
		}
		cur.Updated = state.Now() // ready for review follows from the handoff
		if cur.State == state.LaneIncomplete {
			cur.State = state.LaneClaimed // its work is handed off as committed; setup is for working in it
		}
		l = cur
		return state.UpdateLane(tx, cur)
	})
	if err != nil {
		return nil, err
	}
	released, held, err := m.release(ctx, o.Who, l)
	if l.State == state.LaneClaimed {
		l.State = Ready // what the lane now is, unless another session holds it
	}
	return &Finished{Lane: l, Heads: heads, Summary: o.Summary, Plan: plan, Incomplete: incomplete, Released: released, Holdings: held}, err
}

// release ends who's hold on lane l, if it has one, and says whether it did. In the same
// transaction it reads what the lane holds, for the caller to give back, unless the slot has moved
// on to another allocation or another session still holds the lane.
func (m *Manager) release(ctx context.Context, who sessions.Identity, l state.Lane) (bool, broker.Holdings, error) {
	done := false
	var held broker.Holdings
	err := m.Store.Write(ctx, func(tx *sql.Tx) error {
		done, held = false, broker.Holdings{}
		cur, err := state.LaneByNumber(tx, l.Number)
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !sameAllocation(cur, l) {
			return nil // a later allocation's sessions and seats are not this handoff's
		}
		if who.Known() {
			s, err := state.SessionByHarnessID(tx, who.Harness, who.Session)
			if err != nil && !errors.Is(err, state.ErrNotFound) {
				return err
			}
			if err == nil && !s.Pair && s.Lane == cur.Number && s.LaneGeneration == cur.Generation && s.Released == "" {
				done = true
				if err := state.ReleaseSession(tx, s.ID); err != nil {
					return err
				}
			}
		}
		held, err = unheldHoldings(tx, cur)
		return err
	})
	return done, held, err
}

// unheldHoldings reads what lane l holds, in the transaction that released a hold on it, unless a
// session still holds it: that session's seats and servers stay.
func unheldHoldings(tx *sql.Tx, l state.Lane) (broker.Holdings, error) {
	all, err := state.Sessions(tx)
	if err != nil {
		return broker.Holdings{}, err
	}
	if slices.ContainsFunc(all, func(s state.Session) bool { return s.Holds(l) }) {
		return broker.Holdings{}, nil
	}
	return broker.LaneHoldings(tx, l.Number)
}

func repoKey(r state.LaneRepo) string {
	if r.Project == "" {
		return "."
	}
	return r.Project
}

func sameHeads(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// planInLane resolves a plan path relative to the lane root, following symlinks, and refuses one
// that leaves the lane.
func planInLane(root, plan string) (string, error) {
	p := plan
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", fmt.Errorf("the plan %s cannot be read → give a file inside the lane", plan)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(realRoot, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("the plan %s is outside the lane (it resolves to %s) → give a file inside the lane", plan, real)
	}
	if info, err := os.Stat(real); err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("the plan %s is not a file", plan)
	}
	return rel, nil
}
