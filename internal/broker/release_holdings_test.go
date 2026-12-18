package broker

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/procs"
	"github.com/connor981332/agent-workspace/internal/state"
)

// lateCleanupFixture is a workspace where lane 3 holds "heavy" when it is given up, and lane 7 waits
// for it. Then, before the cleanup runs, a later holder of lane 3 (generation 2) takes a seat on
// "site", with a running server, and waits in line for "db", which lane 5 holds.
func lateCleanupFixture(t *testing.T) (*Broker, Holdings, procs.Proc) {
	t.Helper()
	store, err := state.Open(t.TempDir(), state.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	b := &Broker{Store: store, Cfg: &config.Config{Resources: map[string]*config.Resource{
		"heavy": {Capacity: 1},
		"site":  {Capacity: 3},
		"db":    {Capacity: 1},
	}}}
	request := func(h Holder, name string, want bool) {
		t.Helper()
		out, err := b.Request(t.Context(), h, []string{name})
		if err != nil || out.Granted != want {
			t.Fatalf("lane %d gen %d asking for %s: %+v, %v; want granted %v", h.Lane, h.Generation, name, out, err, want)
		}
	}
	old := Holder{Lane: 3, Generation: 1, Name: "03"}
	request(old, "heavy", true)
	request(Holder{Lane: 5, Generation: 1, Name: "05"}, "db", true)
	request(Holder{Lane: 7, Generation: 1, Name: "07"}, "heavy", false)

	// The grant commits here, with what lane 3 held at that moment.
	held, err := LaneHoldings(store.DB(), 3)
	if err != nil {
		t.Fatal(err)
	}

	// Barrier: the grant's cleanup has not run yet. The next holder of lane 3 starts work.
	next := Holder{Lane: 3, Generation: 2, Name: "03"}
	request(next, "site", true)
	request(next, "db", false)
	p, err := procs.Start(t.Context(), procs.Spec{Command: "sleep 60", Log: filepath.Join(t.TempDir(), "site.log")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { procs.Stop(p, 0) })
	site, err := state.LeaseOf(store.DB(), 3, "site")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.RecordProcs(t.Context(), site.ID, []state.LeaseProc{{Server: "web.app", PID: p.PID, Start: p.Start, Log: p.Log}}); err != nil {
		t.Fatal(err)
	}
	return b, held, p
}

func holders(t *testing.T, b *Broker, name string) map[int]int {
	t.Helper()
	leases, err := state.Leases(b.Store.DB())
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]int{}
	for _, l := range leases {
		if l.Resource == name {
			out[l.Lane] = l.Generation
		}
	}
	return out
}

func waiting(t *testing.T, b *Broker, name string) []int {
	t.Helper()
	queue, err := state.QueueEntries(b.Store.DB())
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, e := range queue {
		if e.Resource == name {
			out = append(out, e.Lane)
		}
	}
	return out
}

// The defect: cleanup by lane number, run late, takes the later holder's seat, place and server.
func TestLateReleaseLaneTakesALaterHoldersSeat(t *testing.T) {
	b, _, p := lateCleanupFixture(t)
	if err := b.ReleaseLane(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	if _, ok := holders(t, b, "site")[3]; ok {
		t.Fatal("ReleaseLane by number is expected to release whatever lane 3 holds now")
	}
	// ReleaseLane has signalled the group. Wait for the child to be reaped
	// without sending another signal that could mask a missed stop.
	deadline := time.Now().Add(3 * time.Second)
	for procs.Alive(p) {
		if time.Now().After(deadline) {
			t.Fatal("ReleaseLane by number is expected to stop the later holder's server")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLateReleaseHoldingsKeepsALaterHoldersSeat(t *testing.T) {
	b, held, p := lateCleanupFixture(t)
	for range 2 { // ordinary cleanup stays idempotent: running it again changes nothing
		if err := b.ReleaseHoldings(t.Context(), held); err != nil {
			t.Fatal(err)
		}
		if got := holders(t, b, "heavy"); len(got) != 1 || got[7] != 1 {
			t.Fatalf("heavy is held by %v; want lane 7, next in line, once lane 3's old lease is given back", got)
		}
		if got := holders(t, b, "site"); len(got) != 1 || got[3] != 2 {
			t.Fatalf("site is held by %v; want lane 3's generation 2 to keep its seat", got)
		}
		if got := holders(t, b, "db"); len(got) != 1 || got[5] != 1 {
			t.Fatalf("db is held by %v; want lane 5 untouched", got)
		}
		if got := waiting(t, b, "db"); len(got) != 1 || got[0] != 3 {
			t.Fatalf("db queue is %v; want lane 3's generation 2 still first in line", got)
		}
		if !procs.Alive(p) {
			t.Fatal("the later holder's server was stopped")
		}
	}
}

// A lease row id can be reused once its row is gone: the cleanup must not mistake the new lease for
// the one it read.
func TestReleaseHoldingsIgnoresAReusedLeaseID(t *testing.T) {
	b, held, _ := lateCleanupFixture(t)
	old := held.Leases[0]
	if _, _, err := b.Release(t.Context(), 3, "heavy"); err != nil {
		t.Fatal(err)
	}
	now, err := state.LeaseOf(b.Store.DB(), 7, "heavy")
	if err != nil {
		t.Fatal(err)
	}
	held.Leases[0].ID = now.ID // as if the new lease had taken the old row's id
	if err := b.ReleaseHoldings(t.Context(), held); err != nil {
		t.Fatal(err)
	}
	if got := holders(t, b, "heavy"); got[7] != 1 {
		t.Fatalf("heavy is held by %v; want lane 7 to keep the lease (old lease was %d)", got, old.ID)
	}
}
