package lanes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
)

// Recover marks active sessions whose process has gone (a crash, a closed terminal, a reboot) as
// interrupted, so they no longer hold their lanes. The lanes stay (R23, R80). State-changing
// commands call it; read-only views only compute it.
func (m *Manager) Recover(ctx context.Context) error {
	all, err := state.Sessions(m.Store.DB())
	if err != nil {
		return err
	}
	var dead []int
	for _, s := range all {
		if sessions.Gone(s) {
			dead = append(dead, s.ID)
		}
	}
	if len(dead) == 0 {
		return nil
	}
	return m.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, id := range dead {
			if err := state.InterruptIfActive(tx, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// Detached is what aw detach did.
type Detached struct {
	Lane     *state.Lane `json:"lane,omitempty"` // the lane released, or nil when the session held none
	Home     string      `json:"home"`           // the scope the session is in now
	Released bool        `json:"released"`
	// Holdings is what the lane held when the hold was released, for the caller to give back. It is
	// empty when another session still holds the lane.
	Holdings broker.Holdings `json:"-"`
}

// Detach ends a session's hold on its lane and returns it to its home (docs/spec/sessions.md): the
// owner checkout, or the lane itself when it started there. It cannot widen anything. Detaching a
// session that holds nothing changes nothing.
func (m *Manager) Detach(ctx context.Context, who sessions.Identity) (*Detached, error) {
	return m.detach(ctx, who, false, 0)
}

// DetachOther releases a named session's hold only when no recorded process proves it alive.
// An unknown process requires the caller's explicit choice, never automatic recovery.
func (m *Manager) DetachOther(ctx context.Context, who sessions.Identity, lane int) (*Detached, error) {
	return m.detach(ctx, who, true, lane)
}

func (m *Manager) detach(ctx context.Context, who sessions.Identity, other bool, lane int) (*Detached, error) {
	if !who.Known() {
		return nil, errNoSession
	}
	d := &Detached{Home: state.HomeUnattached}
	err := m.Store.Write(ctx, func(tx *sql.Tx) error {
		s, err := state.SessionByHarnessID(tx, who.Harness, who.Session)
		if errors.Is(err, state.ErrNotFound) {
			if other {
				return problem.Errorf("session %s:%s is not recorded", who.Harness, who.Session).WithFix("run aw sweep to see the sessions holding lanes")
			}
			return nil
		}
		if err != nil {
			return err
		}
		if lane > 0 && s.Lane != lane {
			return problem.Errorf("session %s:%s does not hold lane %02d", who.Harness, who.Session, lane).WithFix("run aw sweep to check its lane")
		}
		d.Home = s.Home
		if s.Pair {
			d.Home = state.HomePair
			return nil
		}
		if s.Lane == 0 || s.Released != "" {
			return nil
		}
		l, err := state.LaneByNumber(tx, s.Lane)
		if err != nil || l.Generation != s.LaneGeneration {
			return nil // its lane has moved on: it held nothing
		}
		if other {
			if pid := sessions.LivePID(s); pid > 0 {
				return problem.Errorf("session %s:%s is alive (pid %d); its hold protects lane %02d %s's work", who.Harness, who.Session, pid, l.Number, l.Name).
					WithFix("end that session, or run aw detach in it").Protecting(fmt.Sprintf("lane %02d %s's live session and work", l.Number, l.Name))
			}
		}
		d.Lane, d.Released = &l, true
		if err := state.ReleaseSession(tx, s.ID); err != nil {
			return err
		}
		d.Holdings, err = unheldHoldings(tx, l)
		return err
	})
	return d, err
}

var errNoSession = errors.New("this is not a harness session that aw can identify, so it holds no lane → run it from the session, or end the session itself")
