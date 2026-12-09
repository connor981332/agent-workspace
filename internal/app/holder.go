package app

import (
	"fmt"
	"os"

	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
)

// InPairSession reports whether this process, an agent's, belongs to a live pair session. A session aw
// has no record of is placed by its directory, as the hook places it.
func (w *App) InPairSession() bool {
	byDefault, known := w.Cfg.User.PairByDefault(), false
	ids, _ := sessions.IssuedBy(os.Getenv)
	for _, id := range ids {
		if rec, _, err := sessions.Lookup(w.Store.DB(), os.Getenv, id.Harness, id.ID); err == nil {
			if sessions.LivePair(rec, byDefault) {
				return true
			}
			known = true
		}
	}
	return byDefault && !known && w.WS.LaneRoot == ""
}

// callerSession is the record of the session this process belongs to.
func (w *App) callerSession() (state.Session, bool) {
	ids, err := sessions.IssuedBy(os.Getenv)
	if err != nil || len(ids) != 1 {
		return state.Session{}, false
	}
	rec, _, err := sessions.Lookup(w.Store.DB(), os.Getenv, ids[0].Harness, ids[0].ID)
	return rec, err == nil
}

// Holder says who is asking for a seat. The owner is the human, or a pair session acting for the
// human (R61). An agent in the owner checkout with no lane is neither. agent says why this process
// is an agent's, or "" for a person; it is asked only when the caller has no lane.
func (w *App) Holder(agent func() string) (broker.Holder, error) {
	n := w.Lanes().CallerLane()
	if n == 0 {
		if why := agent(); why != "" && !w.InPairSession() {
			return broker.Holder{}, problem.New(fmt.Sprintf("seats go to lanes, and the owner's seat to the human; this is an agent session with no lane (%s)", why), `run bin/aw attach "<what you are working on>" and work in the lane root`)
		}
		return broker.Holder{Name: "owner"}, nil
	}
	l, err := state.LaneByNumber(w.Store.DB(), n)
	if err != nil {
		return broker.Holder{}, problem.Errorf("this lane has no record in the state (%v)", err).WithFix("run aw doctor")
	}
	return broker.Holder{Lane: n, Generation: l.Generation, Name: l.Name}, nil
}
