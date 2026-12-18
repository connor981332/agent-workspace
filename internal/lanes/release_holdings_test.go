package lanes

import (
	"database/sql"
	"testing"

	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
)

// These tests stop each command at the point where it has decided to release a lane, change the
// lane underneath it, and then let the release run: only what was held at the decision is given back.

func addLease(t *testing.T, m *Manager, l state.Lane, resource string) int {
	t.Helper()
	var id int
	err := m.Store.Write(t.Context(), func(tx *sql.Tx) (err error) {
		id, err = state.InsertLease(tx, state.Lease{Resource: resource, Lane: l.Number, Generation: l.Generation, LaneName: l.Name, Seat: 1, State: "held", Granted: state.Now()})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func enqueue(t *testing.T, m *Manager, l state.Lane, resource, request string) {
	t.Helper()
	err := m.Store.Write(t.Context(), func(tx *sql.Tx) error {
		return state.Enqueue(tx, state.QueueEntry{Request: request, Resource: resource, Lane: l.Number, Generation: l.Generation, LaneName: l.Name, Enqueued: state.Now()})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func attach(t *testing.T, m *Manager, l state.Lane, who sessions.Identity) {
	t.Helper()
	err := m.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := state.SaveSession(tx, state.Session{Harness: who.Harness, HarnessSession: who.Session, Lane: l.Number, LaneGeneration: l.Generation, State: state.SessionActive})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func leaseIDs(t *testing.T, m *Manager) map[int]bool {
	t.Helper()
	ls, err := state.Leases(m.Store.DB())
	if err != nil {
		t.Fatal(err)
	}
	ids := map[int]bool{}
	for _, l := range ls {
		ids[l.ID] = true
	}
	return ids
}

func queued(t *testing.T, m *Manager) map[string]bool {
	t.Helper()
	q, err := state.QueueEntries(m.Store.DB())
	if err != nil {
		t.Fatal(err)
	}
	r := map[string]bool{}
	for _, e := range q {
		r[e.Request] = true
	}
	return r
}

func testBroker(m *Manager) *broker.Broker { return &broker.Broker{Store: m.Store, Cfg: m.Cfg} }

// A park confirmed against a slot that has since been reused refuses, and gives back nothing:
// before, aw park released the slot's seats by number first, the replacement's included.
func TestStaleParkKeepsReplacementHoldings(t *testing.T) {
	m, _, req := pairingFixture(t)
	c, err := m.Claim(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	seat := addLease(t, m, c.Lane, "db")
	enqueue(t, m, c.Lane, "queue-a", "replacement-wait")
	stale := c.Lane
	stale.Created = "2000-01-01T00:00:00Z"
	_, held, err := m.Park(t.Context(), stale)
	if err == nil || !held.Empty() {
		t.Fatalf("stale park: err=%v, holdings=%+v", err, held)
	}
	if err := testBroker(m).ReleaseHoldings(t.Context(), held); err != nil {
		t.Fatal(err)
	}
	if !leaseIDs(t, m)[seat] || !queued(t, m)["replacement-wait"] {
		t.Fatal("the replacement's seat or place in line was given back")
	}
}

// Park gives back what was held at the decision, once; a seat granted and a request queued after
// it stay.
func TestParkReleasesOnlyDecidedHoldings(t *testing.T) {
	m, _, req := pairingFixture(t)
	c, err := m.Claim(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	old := addLease(t, m, c.Lane, "db")
	enqueue(t, m, c.Lane, "queue-a", "old-wait")
	parked, held, err := m.Park(t.Context(), c.Lane)
	if err != nil || parked.State != state.LaneParked || len(held.Leases) != 1 || len(held.Requests) != 1 {
		t.Fatalf("park: %v %+v %+v", err, parked, held)
	}
	later := addLease(t, m, c.Lane, "cache") // granted between the decision and the release
	enqueue(t, m, c.Lane, "queue-b", "later-wait")
	b := testBroker(m)
	for range 2 { // a retried release changes nothing more
		if err := b.ReleaseHoldings(t.Context(), held); err != nil {
			t.Fatal(err)
		}
	}
	ids, q := leaseIDs(t, m), queued(t, m)
	if ids[old] || q["old-wait"] || !ids[later] || !q["later-wait"] {
		t.Fatalf("leases %v, queue %v", ids, q)
	}
}

// Detach gives back nothing while another session still holds the lane, and the lane's holdings
// once the last one goes.
func TestDetachKeepsSurvivingAttachmentHoldings(t *testing.T) {
	m, _, req := pairingFixture(t)
	c, err := m.Claim(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	other := sessions.Identity{Harness: "claude", Session: "survivor"}
	attach(t, m, c.Lane, other)
	seat := addLease(t, m, c.Lane, "db")
	d, err := m.Detach(t.Context(), req.Who)
	if err != nil || !d.Released || !d.Holdings.Empty() {
		t.Fatalf("first detach: %v %+v", err, d)
	}
	if err := testBroker(m).ReleaseHoldings(t.Context(), d.Holdings); err != nil || !leaseIDs(t, m)[seat] {
		t.Fatalf("the surviving attachment's seat was given back: %v", err)
	}
	d, err = m.Detach(t.Context(), other)
	if err != nil || !d.Released || len(d.Holdings.Leases) != 1 || d.Holdings.Leases[0].ID != seat {
		t.Fatalf("last detach: %v %+v", err, d)
	}
}

// Finish's release reads holdings in the transaction that ends the session's hold: none from a
// reused slot, none while another session holds the lane.
func TestFinishReleaseScopesHoldings(t *testing.T) {
	m, _, req := pairingFixture(t)
	c, err := m.Claim(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	seat := addLease(t, m, c.Lane, "db")
	stale := c.Lane
	stale.Created = "2000-01-01T00:00:00Z"
	if done, held, err := m.release(t.Context(), req.Who, stale); err != nil || done || !held.Empty() {
		t.Fatalf("stale release: %v %v %+v", done, held, err)
	}
	other := sessions.Identity{Harness: "claude", Session: "survivor"}
	attach(t, m, c.Lane, other)
	if done, held, err := m.release(t.Context(), req.Who, c.Lane); err != nil || !done || !held.Empty() {
		t.Fatalf("release with a surviving attachment: %v %+v %v", done, held, err)
	}
	if done, held, err := m.release(t.Context(), other, c.Lane); err != nil || !done || len(held.Leases) != 1 || held.Leases[0].ID != seat {
		t.Fatalf("last release: %v %+v %v", done, held, err)
	}
}

// A full aw finish hands the finishing session's seats off.
func TestFinishReturnsHoldings(t *testing.T) {
	m, _, req := pairingFixture(t)
	c, err := m.Claim(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	seat := addLease(t, m, c.Lane, "db")
	// Whatever the fixture's harness setup wrote is committed, as a lane's work would be.
	g := run.In(c.Root)
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "work"}} {
		if _, err := g.Run(t.Context(), args...); err != nil {
			t.Fatal(err)
		}
	}
	f, err := m.Finish(t.Context(), c.Lane, FinishOptions{Summary: "done", Who: req.Who})
	if err != nil {
		t.Fatal(err)
	}
	if !f.Released || len(f.Holdings.Leases) != 1 || f.Holdings.Leases[0].ID != seat {
		t.Fatalf("finish: %+v", f)
	}
}
