package sessions

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/connor981332/agent-workspace/internal/platform"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/state"
)

const Housekeeping = "housekeeping"

// Grant is bound to a workspace and either an exact running process or a bounded session life.
// It authorizes operations, never arbitrary filesystem writes. The state is protected by hooks,
// like pair records; it is not a security boundary against a writer bypassing those hooks.
type Grant = state.HousekeepingGrant

// NewGrant refuses lane identities and requires a bounded grant when a process cannot be verified.
func NewGrant(workspace string, s state.Session, ttl time.Duration) (Grant, error) {
	g := Grant{Scope: Housekeeping, Workspace: workspace, Harness: s.Harness, Session: s.HarnessSession, Started: s.Started, Granted: time.Now().UTC()}
	if s.State != state.SessionActive || s.HarnessSession == "" || s.Started == "" || !s.Alive() || (s.LaneGeneration > 0 && (s.Released == "" || s.Home == state.HomeLane)) {
		return g, problem.New("housekeeping requires an existing running owner session", "detach from the lane first, or start an owner session")
	}
	g.PID = LivePID(s)
	if g.PID > 0 {
		g.ProcessStart, _ = platform.ProcessIdentity(g.PID)
	}
	if ttl < 0 || ttl > state.MaxDelegation || (ttl > 0 && ttl < 5*time.Minute) {
		return g, fmt.Errorf("--ttl must be from 5m to 8h")
	}
	if g.PID == 0 && ttl == 0 {
		return g, problem.New("this session has no verifiable process", "pass --ttl 1h (5m to 8h), or start it again with aw")
	}
	if ttl > 0 {
		end := g.Granted.Add(ttl)
		g.Expires = &end
	}
	return g, nil
}

func SaveGrant(tx *sql.Tx, s state.Session, g Grant) error { return state.SaveHousekeeping(tx, g) }

// CurrentGrant never uses location as authority. Process identity permits /clear but not restart.
func CurrentGrant(q state.Querier, workspace string, s state.Session) (Grant, bool) {
	var g Grant
	if s.State != state.SessionActive || (s.LaneGeneration > 0 && (s.Released == "" || s.Home == state.HomeLane)) {
		return g, false
	}
	for _, v := range state.HousekeepingGrants(q, s) {
		if v.Scope != Housekeeping || v.Workspace != workspace || v.Harness != s.Harness || v.Session == "" || v.Started == "" {
			continue
		}
		now := time.Now()
		if v.Granted.IsZero() || v.Granted.After(now) {
			continue
		}
		if v.Expires != nil && (!v.Expires.After(now) || !v.Expires.After(v.Granted) || v.Expires.Sub(v.Granted) > state.MaxDelegation) {
			continue
		}
		if v.PID > 0 && v.ProcessStart != "" {
			start, e := platform.ProcessIdentity(v.PID)
			if e != nil || start != v.ProcessStart || !s.Has(v.PID, start) {
				continue
			}
		} else if v.PID != 0 || v.ProcessStart != "" || v.Expires == nil || v.Session != s.HarnessSession || v.Started != s.Started || len(s.Processes()) > 0 {
			continue
		}
		return v, true
	}
	return g, false
}

func RevokeGrant(tx *sql.Tx, s state.Session) error { return state.RevokeHousekeeping(tx, s) }
