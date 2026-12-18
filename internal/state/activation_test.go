package state

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

var (
	ownerA = Owner{PID: 101, Start: "a"}
	ownerB = Owner{PID: 202, Start: "b"}
)

// liveSet says which owners are running, as a test decides.
type liveSet struct {
	mu   sync.Mutex
	dead map[Owner]bool
}

func (l *liveSet) live(o Owner) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.dead[o]
}

func (l *liveSet) kill(o Owner) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dead == nil {
		l.dead = map[Owner]bool{}
	}
	l.dead[o] = true
}

// twoHandles opens one database twice, as two aw processes do, with lane 1 at generation 1 planning
// data.db.
func twoHandles(t *testing.T) (*Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	a, err := Open(dir, ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	write(t, a, func(tx *sql.Tx) error {
		if err := InsertLane(tx, Lane{Number: 1, Name: "one", State: LaneClaimed, Generation: 1, Created: Now(), Updated: Now()}); err != nil {
			return err
		}
		return PlanSetup(tx, 1, 1, false, []string{"prepare", "data.db", "app.install"})
	})
	b, err := Open(dir, ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return a, b
}

func write(t *testing.T, s *Store, fn func(*sql.Tx) error) {
	t.Helper()
	if err := s.Write(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

func claim(s *Store, o Owner, retry bool, l *liveSet) (Activation, bool, error) {
	var a Activation
	var won bool
	err := s.Write(context.Background(), func(tx *sql.Tx) error {
		var err error
		a, won, err = ClaimActivation(tx, Claim{Lane: 1, Generation: 1, Data: "db", Owner: o, Retry: retry, Live: l.live, Log: "db.log"})
		return err
	})
	return a, won, err
}

func complete(s *Store, generation int, o Owner, status, detail string) error {
	return s.Write(context.Background(), func(tx *sql.Tx) error {
		return CompleteActivation(tx, 1, generation, "db", o, status, detail)
	})
}

func activation(t *testing.T, s *Store, generation int) Activation {
	t.Helper()
	a, err := ActivationOf(s.DB(), 1, generation, "db")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// Two processes claim at once: exactly one activates, and the other is told who holds it.
func TestClaimActivationHasOneWinner(t *testing.T) {
	for i := 0; i < 25; i++ {
		a, b := twoHandles(t)
		l := &liveSet{}
		start := make(chan struct{})
		type result struct {
			o   Owner
			act Activation
			won bool
			err error
		}
		results := make(chan result, 2)
		var wg sync.WaitGroup
		for _, c := range []struct {
			s *Store
			o Owner
		}{{a, ownerA}, {b, ownerB}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				act, won, err := claim(c.s, c.o, false, l)
				results <- result{c.o, act, won, err}
			}()
		}
		close(start)
		wg.Wait()
		close(results)
		var winner Owner
		var losers []result
		for r := range results {
			if r.err != nil {
				t.Fatal(r.err)
			}
			if r.won {
				if winner != (Owner{}) {
					t.Fatal("both claimed the activation")
				}
				winner = r.o
			} else {
				losers = append(losers, r)
			}
		}
		if winner == (Owner{}) || len(losers) != 1 {
			t.Fatalf("winner %v, losers %v", winner, losers)
		}
		if lo := losers[0].act; lo.Status != StepRunning || lo.Holder != winner {
			t.Fatalf("the loser saw %+v, not the winner running", lo)
		}
	}
}

// A waiter sees the holder's failure as it was recorded, and runs it again only when it asks to.
func TestActivationFailureIsCoherentAndRetryIsExplicit(t *testing.T) {
	a, b := twoHandles(t)
	l := &liveSet{}
	if _, won, err := claim(a, ownerA, false, l); err != nil || !won {
		t.Fatalf("claim: %v %v", won, err)
	}
	if err := complete(a, 1, ownerA, StepFailed, "the provider is unreachable"); err != nil {
		t.Fatal(err)
	}
	got := activation(t, b, 1)
	if got.Status != StepFailed || got.Detail != "the provider is unreachable" || got.Ready() {
		t.Fatalf("the waiter saw %+v", got)
	}
	if got, won, err := claim(b, ownerB, false, l); err != nil || won || got.Status != StepFailed {
		t.Fatalf("a claim without retry: %+v %v %v", got, won, err)
	}
	// A still holds the lane's setup, for its other steps: B waits until A's run finishes.
	if got, won, err := claim(b, ownerB, true, l); err != nil || won || got.Holder != ownerA {
		t.Fatalf("a retry while A holds the lane: %+v %v %v", got, won, err)
	}
	write(t, a, func(tx *sql.Tx) error { return SetSetupRunner(tx, 1, 0, "") })
	if _, won, err := claim(b, ownerB, true, l); err != nil || !won {
		t.Fatalf("an explicit retry: %v %v", won, err)
	}
	// The first holder's second word is too late: B has the lane now.
	if err := complete(a, 1, ownerA, StepDone, ""); !errors.Is(err, ErrStale) {
		t.Fatalf("a late completion: %v", err)
	}
	if err := complete(b, 1, ownerB, StepDone, ""); err != nil {
		t.Fatal(err)
	}
	if got := activation(t, a, 1); !got.Ready() {
		t.Fatalf("after the retry: %+v", got)
	}
	// Ready data is not activated again.
	if got, won, err := claim(a, ownerA, true, l); err != nil || won || !got.Ready() {
		t.Fatalf("a claim of ready data: %+v %v %v", got, won, err)
	}
}

// A process that stops part-way leaves its objects owned and its activation failed, never ready.
func TestInterruptedActivationKeepsOwnership(t *testing.T) {
	a, b := twoHandles(t)
	l := &liveSet{}
	if _, won, err := claim(a, ownerA, false, l); err != nil || !won {
		t.Fatalf("claim: %v %v", won, err)
	}
	write(t, a, func(tx *sql.Tx) error { return RecordLaneData(tx, 1, "db", "lane_1_dev") })
	// While A lives, B waits.
	if got, won, _ := claim(b, ownerB, false, l); won || got.Holder != ownerA {
		t.Fatalf("while A runs: %+v %v", got, won)
	}
	l.kill(ownerA)
	got, won, err := claim(b, ownerB, false, l)
	if err != nil || won || got.Status != StepFailed || got.Holder != (Owner{}) {
		t.Fatalf("after A stopped: %+v %v %v", got, won, err)
	}
	if !slices.Equal(got.Owned, []string{"lane_1_dev"}) {
		t.Fatalf("owned %v", got.Owned)
	}
	if err := complete(a, 1, ownerA, StepDone, ""); !errors.Is(err, ErrStale) {
		t.Fatalf("the interrupted holder's late completion: %v", err)
	}
	if _, won, err := claim(b, ownerB, true, l); err != nil || !won {
		t.Fatalf("retry: %v %v", won, err)
	}
	if got := activation(t, b, 1); got.Holder != ownerB || !slices.Equal(got.Owned, []string{"lane_1_dev"}) {
		t.Fatalf("retrying: %+v", got)
	}
}

// Another process holding the lane's setup for other work holds activation too.
func TestPendingActivationWaitsForTheLaneHolder(t *testing.T) {
	a, b := twoHandles(t)
	l := &liveSet{}
	write(t, a, func(tx *sql.Tx) error { return SetSetupRunner(tx, 1, ownerA.PID, ownerA.Start) })
	got, won, err := claim(b, ownerB, false, l)
	if err != nil || won || got.Status != StepPending || got.Holder != ownerA {
		t.Fatalf("%+v %v %v", got, won, err)
	}
	// The holder itself claims it.
	if _, won, err := claim(a, ownerA, false, l); err != nil || !won {
		t.Fatalf("holder: %v %v", won, err)
	}
}

// A lane recycled while its provider runs rejects the old generation's completion, and the new
// generation starts unactivated while ownership of what was made carries over.
func TestRecycledLaneRejectsLateCompletion(t *testing.T) {
	a, b := twoHandles(t)
	l := &liveSet{}
	if _, won, err := claim(a, ownerA, false, l); err != nil || !won {
		t.Fatalf("claim: %v %v", won, err)
	}
	write(t, a, func(tx *sql.Tx) error { return RecordLaneData(tx, 1, "db", "lane_1_dev") })
	write(t, b, func(tx *sql.Tx) error {
		lane, err := LaneByNumber(tx, 1)
		if err != nil {
			return err
		}
		lane.Generation = 2
		if err := UpdateLane(tx, lane); err != nil {
			return err
		}
		if err := SetSetupRunner(tx, 1, 0, ""); err != nil {
			return err
		}
		return PlanSetup(tx, 1, 2, true, []string{"data.db"})
	})
	if err := complete(a, 1, ownerA, StepDone, ""); !errors.Is(err, ErrStale) {
		t.Fatalf("late completion: %v", err)
	}
	if _, _, err := claim(a, ownerA, false, l); !errors.Is(err, ErrStale) {
		t.Fatalf("a claim for the old generation: %v", err)
	}
	// A provider still recording objects late records them as the lane's: they need cleanup.
	write(t, a, func(tx *sql.Tx) error { return RecordLaneData(tx, 1, "db", "lane_1_test") })
	got := activation(t, b, 2)
	if got.Status != StepPending || got.Ready() || !slices.Equal(got.Owned, []string{"lane_1_dev", "lane_1_test"}) {
		t.Fatalf("generation 2: %+v", got)
	}
	if old := activation(t, b, 1); old.Status != ActivationUnplanned {
		t.Fatalf("generation 1 is still planned: %+v", old)
	}
}

// Objects recorded without a step for the generation, as legacy data or a configuration change
// leaves them, are owned but not ready, and cannot be claimed.
func TestUnplannedDataIsOwnedNotReady(t *testing.T) {
	a, _ := twoHandles(t)
	write(t, a, func(tx *sql.Tx) error { return RecordLaneData(tx, 1, "cache", "lane_1_cache") })
	all, err := Activations(a.DB(), 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if c := all["cache"]; c.Status != ActivationUnplanned || c.Ready() || !slices.Equal(c.Owned, []string{"lane_1_cache"}) {
		t.Fatalf("cache: %+v", c)
	}
	if d := all["db"]; d.Status != StepPending || len(all) != 2 {
		t.Fatalf("activations: %+v", all)
	}
	err = a.Write(context.Background(), func(tx *sql.Tx) error {
		_, _, err := ClaimActivation(tx, Claim{Lane: 1, Generation: 1, Data: "cache", Owner: ownerA, Live: (&liveSet{}).live})
		return err
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("claiming unplanned data: %v", err)
	}
}

// A populated workspace from before scoped data upgrades, with only snapshot membership added: every
// cleanup identifier and snapshot survives, data set up then reads as ready, and the pool lane's
// inherited objects stay owned without being ready.
func TestPopulatedOldWorkspaceUpgrades(t *testing.T) {
	old := migrations
	t.Cleanup(func() { migrations, SchemaVersion = old, len(old) })
	const at = 10 // the first schema with lane_data, lane_steps and snapshots
	migrations, SchemaVersion = old[:at], at

	dir := t.TempDir()
	s, err := Open(dir, ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.DB().Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range []struct {
		n, gen int
		state  string
	}{{1, 1, "working"}, {2, 3, "pooled"}} {
		exec(`INSERT INTO lanes (number, name, purpose, state, generation, created, updated) VALUES (?, ?, '', ?, ?, '', '')`, l.n, "lane"+string(rune('0'+l.n)), l.state, l.gen)
	}
	exec(`INSERT INTO lane_setups (lane, generation, created) VALUES (1, 1, ''), (2, 2, '')`)
	exec(`INSERT INTO lane_steps (lane, generation, step, seq, status) VALUES (1, 1, 'data.db', 0, 'done'), (2, 2, 'data.db', 0, 'done')`)
	objects := map[int][]string{1: {"lane_1_dev", "lane_1_test"}, 2: {"lane_2_dev", "lane_2_test", "lane_2_test_1"}}
	for lane, objs := range objects {
		for _, o := range objs {
			exec(`INSERT INTO lane_data (lane, data, object) VALUES (?, 'db', ?)`, lane, o)
		}
	}
	exec(`INSERT INTO snapshots (data, name, lane, objects, created) VALUES ('db', 'seed', 1, '["lane_1_dev"]', '')`)
	s.Close()

	migrations, SchemaVersion = old, len(old)
	s, err = Open(dir, ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Version() != len(old) {
		t.Fatalf("version %d", s.Version())
	}
	for lane, objs := range objects {
		if got, err := LaneData(s.DB(), lane, "db"); err != nil || !slices.Equal(got, objs) {
			t.Errorf("lane %d owns %v, %v", lane, got, err)
		}
	}
	// A snapshot from before membership was recorded is restored as it was, and says so.
	if snap, err := SnapshotByName(s.DB(), "db", "seed"); err != nil || !slices.Equal(snap.Objects, []string{"lane_1_dev"}) ||
		snap.Membership != SnapshotLegacy || !snap.Represented() {
		t.Errorf("snapshot %+v, %v", snap, err)
	}
	// Lane 2's setup is of generation 2: generation 3 came from the pool, so its data is reset.
	if reused, err := GenerationReused(s.DB(), 2, 3); err != nil || !reused {
		t.Errorf("lane 2 at generation 3 reused = %v, %v", reused, err)
	}
	if a, err := ActivationOf(s.DB(), 1, 1, "db"); err != nil || !a.Ready() {
		t.Errorf("lane 1: %+v, %v", a, err)
	}
	// Lane 2 moved to generation 3 in the pool: what generation 2 set up is not this generation's.
	a, err := ActivationOf(s.DB(), 2, 3, "db")
	if err != nil || a.Ready() || a.Status != ActivationUnplanned || len(a.Owned) != 3 {
		t.Errorf("lane 2: %+v, %v", a, err)
	}
	if backup := BackupPath(filepath.Join(dir, File), at); !exists(backup) {
		t.Errorf("no backup at %s", backup)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Replanning keeps a failed activation failed and turns one cut short into a failure, while a
// project's failed step is pending again as before. Only RetryActivations reopens the data.
func TestReplanAndRetryActivations(t *testing.T) {
	a, _ := twoHandles(t)
	write(t, a, func(tx *sql.Tx) error {
		if err := PlanSetup(tx, 1, 1, false, []string{"prepare", "data.db", "data.cache", "app.install"}); err != nil {
			return err
		}
		if err := EndStep(tx, 1, 1, "data.db", StepFailed, "unreachable", nil); err != nil {
			return err
		}
		if err := StartStep(tx, 1, 1, "data.cache", ""); err != nil {
			return err
		}
		if err := EndStep(tx, 1, 1, "app.install", StepFailed, "exit 1", nil); err != nil {
			return err
		}
		return PlanSetup(tx, 1, 1, false, []string{"prepare", "data.db", "data.cache", "app.install"})
	})
	status := func() map[string]string {
		steps, err := Steps(a.DB(), 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, s := range steps {
			out[s.Name] = s.Status + ":" + s.Detail
		}
		return out
	}
	st := status()
	if st["data.db"] != StepFailed+":unreachable" || st["data.cache"] != StepFailed+":"+Interrupted || st["app.install"] != StepPending+":exit 1" {
		t.Fatalf("after replanning: %v", st)
	}
	write(t, a, func(tx *sql.Tx) error { return RetryActivations(tx, 1, 1) })
	if st := status(); st["data.db"] != StepPending+":" || st["data.cache"] != StepPending+":" {
		t.Fatalf("after retry: %v", st)
	}
}

// Holds says whether a process still holds a lane's setup in a generation.
func TestHolds(t *testing.T) {
	a, _ := twoHandles(t)
	write(t, a, func(tx *sql.Tx) error { return SetSetupRunner(tx, 1, ownerA.PID, ownerA.Start) })
	if err := Holds(a.DB(), 1, 1, ownerA); err != nil {
		t.Fatalf("holder: %v", err)
	}
	for _, tc := range []struct {
		gen int
		o   Owner
	}{{1, ownerB}, {2, ownerA}, {1, Owner{PID: ownerA.PID, Start: "reused"}}} {
		if err := Holds(a.DB(), 1, tc.gen, tc.o); !errors.Is(err, ErrStale) {
			t.Errorf("generation %d, %+v: %v, want stale", tc.gen, tc.o, err)
		}
	}
	if err := Holds(a.DB(), 9, 1, ownerA); !errors.Is(err, ErrStale) {
		t.Errorf("no lane: %v", err)
	}
}
