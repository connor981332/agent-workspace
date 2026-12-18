package providers

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/state"
)

// Recovery and reuse of per-lane data (#192), against a real store and an external provider that
// logs every call it receives and fails the calls a test asks it to.

const fakeProvider = `data=$1 verb=$2
cat > /dev/null
echo "$data $verb" >> "$FAKE/calls"
if [ -e "$FAKE/fail-$data-$verb" ]; then echo '{"ok":false,"error":"injected failure"}'; exit 0; fi
case $verb in
create|reset) echo "{\"ok\":true,\"names\":[\"${data}_a\",\"${data}_b\"]}" ;;
snapshot) echo "{\"ok\":true,\"objects\":[\"${data}_snap\"]}" ;;
env) echo "{\"ok\":true,\"env\":{\"URL\":\"$data-$(cat "$FAKE/generation" 2>/dev/null)\"}}" ;;
*) echo '{"ok":true}' ;;
esac
`

type dataFixture struct {
	t     *testing.T
	dir   string
	set   *Set
	store *state.Store
}

func newDataFixture(t *testing.T, blocks ...string) *dataFixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fake.sh"), []byte(fakeProvider), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE", dir)
	store, err := state.Open(filepath.Join(dir, "state"), state.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	cfg := &config.Config{}
	cfg.Lanes.Data = map[string]*config.Data{}
	for _, b := range blocks {
		cfg.Lanes.Data[b] = &config.Data{Provider: "external", Command: "sh " + filepath.Join(dir, "fake.sh") + " " + b}
	}
	f := &dataFixture{t: t, dir: dir, store: store}
	f.set = &Set{Cfg: cfg, Store: store, Owner: dir, StateDir: func(lane int) (string, error) {
		return filepath.Join(dir, "lanes", strconv.Itoa(lane)), nil
	}}
	return f
}

// lane records a lane at generation with the given blocks planned, those in ready done.
func (f *dataFixture) lane(n, generation int, planned, ready []string) Lane {
	f.t.Helper()
	f.write(func(tx *sql.Tx) error {
		l := state.Lane{Number: n, Name: "l" + strconv.Itoa(n), Purpose: "t", State: state.LaneClaimed, Generation: generation, Created: state.Now(), Updated: state.Now()}
		if _, err := state.LaneByNumber(tx, n); err == nil {
			if err := state.UpdateLane(tx, l); err != nil {
				return err
			}
		} else if err := state.InsertLane(tx, l); err != nil {
			return err
		}
		names := []string{}
		for _, p := range planned {
			names = append(names, state.DataStep(p))
		}
		if err := state.PlanSetup(tx, n, generation, generation > 1, names); err != nil {
			return err
		}
		for _, r := range ready {
			if err := state.EndStep(tx, n, generation, state.DataStep(r), state.StepDone, "", nil); err != nil {
				return err
			}
		}
		return nil
	})
	os.WriteFile(filepath.Join(f.dir, "generation"), []byte(strconv.Itoa(generation)), 0o600)
	return Lane{Number: n, Name: "l" + strconv.Itoa(n), Generation: generation}
}

func (f *dataFixture) write(fn func(tx *sql.Tx) error) {
	f.t.Helper()
	if err := f.store.Write(context.Background(), fn); err != nil {
		f.t.Fatal(err)
	}
}

// calls returns the provider calls made since the last look, as "data verb".
func (f *dataFixture) calls() []string {
	f.t.Helper()
	path := filepath.Join(f.dir, "calls")
	b, _ := os.ReadFile(path)
	os.Remove(path)
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func (f *dataFixture) inject(data, verb string, on bool) {
	path := filepath.Join(f.dir, "fail-"+data+"-"+verb)
	if on {
		os.WriteFile(path, nil, 0o600)
	} else {
		os.Remove(path)
	}
}

func (f *dataFixture) owned(lane int, data string) []string {
	f.t.Helper()
	o, err := state.LaneData(f.store.DB(), lane, data)
	if err != nil {
		f.t.Fatal(err)
	}
	return o
}

// A failed reset leaves no variables behind: an earlier generation's never reach the new one's
// commands, and a retry writes them again.
func TestProvisionForgetsEnvBeforeReset(t *testing.T) {
	f := newDataFixture(t, "db")
	ctx := context.Background()
	l := f.lane(1, 1, []string{"db"}, nil)
	if err := f.set.Provision(ctx, l, "db", false); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(f.dir, "lanes", "1", "data", "db.env")
	if b, err := os.ReadFile(env); err != nil || !strings.Contains(string(b), "AW_DB_URL=db-1") {
		t.Fatalf("env after create: %q %v", b, err)
	}
	l = f.lane(1, 2, []string{"db"}, nil)
	f.calls()
	f.inject("db", "reset", true)
	if err := f.set.Provision(ctx, l, "db", true); err == nil {
		t.Fatal("the reset failed, but Provision did not say so")
	}
	if _, err := os.Stat(env); !os.IsNotExist(err) {
		t.Fatalf("the earlier generation's variables survived a failed reset: %v", err)
	}
	if got := f.calls(); !slices.Equal(got, []string{"db reset"}) {
		t.Fatalf("calls %v, want a reset", got)
	}
	f.inject("db", "reset", false)
	if err := f.set.Provision(ctx, l, "db", true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(env); !strings.Contains(string(b), "AW_DB_URL=db-2") {
		t.Fatalf("env after the retried reset: %q", b)
	}
}

// Cleanup drops every recorded object it can, keeps the record of each it cannot, and a retry drops
// exactly those. Another lane's data is never touched.
func TestDropLaneKeepsEvidenceAndRetries(t *testing.T) {
	f := newDataFixture(t, "cache", "db")
	ctx := context.Background()
	one, two := f.lane(1, 1, []string{"cache", "db"}, nil), f.lane(2, 1, []string{"db"}, nil)
	f.write(func(tx *sql.Tx) error {
		for _, r := range [][3]any{{1, "cache", "cache_a"}, {1, "db", "db_a"}, {1, "db", "db_b"}, {2, "db", "db_2"}} {
			if err := state.RecordLaneData(tx, r[0].(int), r[1].(string), r[2].(string)); err != nil {
				return err
			}
		}
		return nil
	})
	f.inject("cache", "drop", true)
	err := f.set.DropLane(ctx, one)
	if err == nil || !strings.Contains(err.Error(), "cache_a") {
		t.Fatalf("got %v, want cache_a's failure", err)
	}
	if got := f.calls(); !slices.Equal(got, []string{"cache drop", "db drop", "db drop"}) {
		t.Fatalf("calls %v: a failure stopped the rest", got)
	}
	if o := f.owned(1, "cache"); !slices.Equal(o, []string{"cache_a"}) {
		t.Fatalf("cache records %v, want cache_a kept as evidence", o)
	}
	if o := f.owned(1, "db"); len(o) != 0 {
		t.Fatalf("db records %v after it was dropped", o)
	}
	f.inject("cache", "drop", false)
	if err := f.set.DropLane(ctx, one); err != nil {
		t.Fatal(err)
	}
	if got := f.calls(); !slices.Equal(got, []string{"cache drop"}) {
		t.Fatalf("retry calls %v, want only the object left", got)
	}
	if o := f.owned(2, "db"); !slices.Equal(o, []string{"db_2"}) {
		t.Fatalf("the other lane's data %v", o)
	}
	// A lane that never used cache drops its db without contacting cache's provider.
	if err := f.set.DropLane(ctx, two); err != nil {
		t.Fatal(err)
	}
	if got := f.calls(); !slices.Equal(got, []string{"db drop"}) {
		t.Fatalf("dropping lane 2 called %v", got)
	}
}

// A snapshot holds the blocks ready in the lane's generation and records the others as absent, never
// contacting a provider nothing activated. A restore replaces only what it holds.
func TestSnapshotMembership(t *testing.T) {
	f := newDataFixture(t, "cache", "db")
	ctx := context.Background()
	l := f.lane(1, 1, []string{"cache", "db"}, []string{"db"})
	f.write(func(tx *sql.Tx) error { return state.RecordLaneData(tx, 1, "db", "db_a") })

	// Nothing ready: no provider is asked, nothing is recorded.
	empty := f.lane(2, 1, []string{"cache", "db"}, nil)
	if _, err := f.set.Snapshot(ctx, empty, "empty"); err == nil || !strings.Contains(err.Error(), "none of this lane's data is ready") {
		t.Fatalf("empty snapshot: %v", err)
	}
	if got := f.calls(); len(got) != 0 {
		t.Fatalf("an empty snapshot called %v", got)
	}
	if rows, _ := state.SnapshotNamed(f.store.DB(), "empty"); len(rows) != 0 {
		t.Fatalf("an empty snapshot left %v", rows)
	}

	// Mixed: db is copied, cache is absent and never contacted.
	taken, err := f.set.Snapshot(ctx, l, "mixed")
	if err != nil || !slices.Equal(taken, []string{"db"}) {
		t.Fatalf("took %v: %v", taken, err)
	}
	if got := f.calls(); !slices.Equal(got, []string{"db snapshot"}) {
		t.Fatalf("calls %v", got)
	}
	cache, _ := state.SnapshotByName(f.store.DB(), "cache", "mixed")
	if cache.Membership != state.SnapshotAbsent {
		t.Fatalf("cache is %q in the snapshot", cache.Membership)
	}

	// A lane with both ready restores db only, and leaves cache alone.
	other := f.lane(3, 1, []string{"cache", "db"}, []string{"cache", "db"})
	f.write(func(tx *sql.Tx) error {
		if err := state.RecordLaneData(tx, 3, "db", "db_3"); err != nil {
			return err
		}
		return state.RecordLaneData(tx, 3, "cache", "cache_3")
	})
	got, err := f.set.Restore(ctx, other, "mixed")
	if err != nil || !slices.Equal(got.Data, []string{"db"}) || !slices.Equal(got.Kept, []string{"cache"}) || got.Legacy {
		t.Fatalf("restored %+v: %v", got, err)
	}
	if c := f.calls(); !slices.Equal(c, []string{"db restore"}) {
		t.Fatalf("restore calls %v", c)
	}

	// A lane where db is not ready is refused before anything is replaced.
	if _, err := f.set.Restore(ctx, empty, "mixed"); err == nil || !strings.Contains(err.Error(), "has not made ready") {
		t.Fatalf("restore into an unready lane: %v", err)
	}
	if c := f.calls(); len(c) != 0 {
		t.Fatalf("a refused restore called %v", c)
	}
}

// A snapshot taken before membership was recorded restores what it holds and says that what it
// lacks may simply not have existed.
func TestRestoreLegacySnapshot(t *testing.T) {
	f := newDataFixture(t, "cache", "db")
	l := f.lane(1, 1, []string{"cache", "db"}, []string{"cache", "db"})
	f.write(func(tx *sql.Tx) error {
		if err := state.RecordLaneData(tx, 1, "db", "db_a"); err != nil {
			return err
		}
		if err := state.RecordLaneData(tx, 1, "cache", "cache_a"); err != nil {
			return err
		}
		return state.RecordSnapshot(tx, state.Snapshot{Data: "db", Name: "old", Lane: 1, Objects: []string{"db_snap"}, Membership: state.SnapshotLegacy})
	})
	got, err := f.set.Restore(context.Background(), l, "old")
	if err != nil || !got.Legacy || !slices.Equal(got.Data, []string{"db"}) || !slices.Equal(got.Kept, []string{"cache"}) {
		t.Fatalf("restored %+v: %v", got, err)
	}
}

// A snapshot that fails part-way drops the copies it made, and frees its name. A copy that cannot be
// dropped stays recorded, and the snapshot is never restored.
func TestFailedSnapshotCleansUp(t *testing.T) {
	f := newDataFixture(t, "a", "b")
	ctx := context.Background()
	l := f.lane(1, 1, []string{"a", "b"}, []string{"a", "b"})
	f.write(func(tx *sql.Tx) error {
		if err := state.RecordLaneData(tx, 1, "a", "a_a"); err != nil {
			return err
		}
		return state.RecordLaneData(tx, 1, "b", "b_a")
	})
	f.inject("b", "snapshot", true)
	if _, err := f.set.Snapshot(ctx, l, "s"); err == nil {
		t.Fatal("the snapshot failed, but Snapshot did not say so")
	}
	if got := f.calls(); !slices.Equal(got, []string{"a snapshot", "b snapshot", "a drop"}) {
		t.Fatalf("calls %v", got)
	}
	if rows, _ := state.SnapshotNamed(f.store.DB(), "s"); len(rows) != 0 {
		t.Fatalf("a cleaned-up snapshot left %v", rows)
	}

	f.inject("a", "drop", true)
	if _, err := f.set.Snapshot(ctx, l, "s"); err == nil || !strings.Contains(err.Error(), "a_snap") {
		t.Fatalf("got %v, want the copy that could not be removed", err)
	}
	f.calls()
	a, err := state.SnapshotByName(f.store.DB(), "a", "s")
	if err != nil || a.Membership != state.SnapshotPending || !slices.Equal(a.Objects, []string{"a_snap"}) {
		t.Fatalf("evidence %+v: %v", a, err)
	}
	if _, err := f.set.Restore(ctx, l, "s"); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("restoring an incomplete snapshot: %v", err)
	}
	if _, err := f.set.Snapshot(ctx, l, "s"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("the name of an incomplete snapshot was reused: %v", err)
	}
	if c := f.calls(); len(c) != 0 {
		t.Fatalf("refusals called %v", c)
	}
}
