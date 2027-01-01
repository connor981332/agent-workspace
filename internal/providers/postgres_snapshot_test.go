package providers

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/state"
)

// fakePsql keeps databases as files under $FAKE/pg. Copying from, or dropping, a database named in
// $FAKE/busy fails, as it does while something is connected to it.
const fakePsql = `#!/bin/sh
for sql; do :; done
busy() { if grep -qx "$1" "$FAKE/busy" 2>/dev/null; then echo "ERROR:  database \"$1\" is being accessed by other users" >&2; exit 1; fi; }
name=$(printf '%s' "$sql" | cut -d'"' -f2)
case "$sql" in
"CREATE DATABASE "*)
	from=$(printf '%s' "$sql" | cut -d'"' -f4)
	if [ -e "$FAKE/pg/$name" ]; then echo "ERROR:  database \"$name\" already exists" >&2; exit 1; fi
	busy "$from"
	cp "$FAKE/pg/$from" "$FAKE/pg/$name" ;;
"DROP DATABASE IF EXISTS "*)
	busy "$name"
	rm -f "$FAKE/pg/$name" ;;
*) echo "unexpected statement: $sql" >&2; exit 1 ;;
esac
`

// newPostgresFixture is a lane whose db block has the databases shop_01 and audit_01, copied in
// that order.
func newPostgresFixture(t *testing.T) (*dataFixture, Lane) {
	t.Helper()
	f := newDataFixture(t)
	bin := filepath.Join(f.dir, "bin")
	for _, dir := range []string{bin, filepath.Join(f.dir, "pg")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "psql"), []byte(fakePsql), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	f.set.Cfg.Workspace.Namespace = "ns"
	f.set.Cfg.Lanes.Data["db"] = &config.Data{Provider: "postgres", URL: "postgres://postgres@localhost:5432", Databases: []string{"shop", "audit"}}
	l := f.lane(1, 1, []string{"db"}, []string{"db"})
	l.Dir = "01"
	for _, name := range []string{"shop_01", "audit_01"} {
		f.database(name, name)
		f.write(func(tx *sql.Tx) error { return state.RecordLaneData(tx, 1, "db", name) })
	}
	return f, l
}

func (f *dataFixture) database(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, "pg", name), []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *dataFixture) busy(names ...string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, "busy"), []byte(strings.Join(names, "\n")+"\n"), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *dataFixture) wantDatabases(want ...string) {
	f.t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.dir, "pg"))
	if err != nil {
		f.t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		f.t.Fatalf("databases %v, want %v", got, want)
	}
}

// A Postgres snapshot whose second copy fails drops the first, so that its name can be used again.
func TestPostgresPartialSnapshotIsDropped(t *testing.T) {
	f, l := newPostgresFixture(t)
	ctx := context.Background()
	f.busy("audit_01")
	if _, err := f.set.Snapshot(ctx, l, "s"); err == nil || !strings.Contains(err.Error(), "audit_01") {
		t.Fatalf("got %v, want the failed copy of audit_01", err)
	}
	f.wantDatabases("shop_01", "audit_01")
	if rows, err := state.SnapshotNamed(f.store.DB(), "s"); err != nil || len(rows) != 0 {
		t.Fatalf("a cleaned-up snapshot left %v: %v", rows, err)
	}

	f.busy()
	if _, err := f.set.Snapshot(ctx, l, "s"); err != nil {
		t.Fatalf("taking it again under the same name: %v", err)
	}
	f.wantDatabases("shop_01", "audit_01", "ns_snapshot_s_shop", "ns_snapshot_s_audit")
	s, err := state.SnapshotByName(f.store.DB(), "db", "s")
	if err != nil || s.Membership != state.SnapshotMember || !slices.Equal(s.Objects, []string{"ns_snapshot_s_shop", "ns_snapshot_s_audit"}) {
		t.Fatalf("recorded %+v: %v", s, err)
	}
}

// A copy that cannot be dropped stays recorded, keeps the snapshot's name, and is never restored.
func TestPostgresPartialSnapshotKeepsWhatItCannotDrop(t *testing.T) {
	f, l := newPostgresFixture(t)
	ctx := context.Background()
	f.busy("audit_01", "ns_snapshot_s_shop")
	if _, err := f.set.Snapshot(ctx, l, "s"); err == nil || !strings.Contains(err.Error(), "removing ns_snapshot_s_shop") {
		t.Fatalf("got %v, want the copy that could not be removed", err)
	}
	s, err := state.SnapshotByName(f.store.DB(), "db", "s")
	if err != nil || s.Membership != state.SnapshotPending || !slices.Equal(s.Objects, []string{"ns_snapshot_s_shop"}) {
		t.Fatalf("evidence %+v: %v", s, err)
	}

	f.busy()
	f.database("shop_01", "newer work")
	if _, err := f.set.Restore(ctx, l, "s"); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("restoring an incomplete snapshot: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.dir, "pg", "shop_01")); string(b) != "newer work" {
		t.Fatalf("a refused restore changed the lane's database to %q", b)
	}
	if _, err := f.set.Snapshot(ctx, l, "s"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("the name of an incomplete snapshot was reused: %v", err)
	}
	f.wantDatabases("shop_01", "audit_01", "ns_snapshot_s_shop")
}

// Cleanup drops only the copies the failed snapshot made: a database already there under a copy's
// name, first or later, is someone else's.
func TestPostgresPartialSnapshotKeepsExistingDatabases(t *testing.T) {
	for _, existing := range []string{"ns_snapshot_s_shop", "ns_snapshot_s_audit"} {
		t.Run(existing, func(t *testing.T) {
			f, l := newPostgresFixture(t)
			f.database(existing, "someone else's")
			if _, err := f.set.Snapshot(context.Background(), l, "s"); err == nil || !strings.Contains(err.Error(), "already exists") {
				t.Fatalf("got %v, want a refusal to overwrite %s", err, existing)
			}
			f.wantDatabases("shop_01", "audit_01", existing)
			if b, _ := os.ReadFile(filepath.Join(f.dir, "pg", existing)); string(b) != "someone else's" {
				t.Fatalf("%s now holds %q", existing, b)
			}
			if rows, err := state.SnapshotNamed(f.store.DB(), "s"); err != nil || len(rows) != 0 {
				t.Fatalf("the snapshot recorded %v: %v", rows, err)
			}
		})
	}
}

// Cancelling the command while a later copy is being made still removes the earlier ones.
func TestPostgresPartialSnapshotCleansUpWhenCancelled(t *testing.T) {
	f, l := newPostgresFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The second copy waits here until it is cancelled.
	stub := strings.Replace(fakePsql, "case \"$sql\" in\n", "case \"$sql\" in\n*'TEMPLATE \"audit_01\"') : > \"$FAKE/waiting\"; exec sleep 60 ;;\n", 1)
	if err := os.WriteFile(filepath.Join(f.dir, "bin", "psql"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(f.dir, "waiting")); err == nil {
				cancel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if _, err := f.set.Snapshot(ctx, l, "s"); err == nil {
		t.Fatal("the snapshot was cancelled, but Snapshot did not say so")
	}
	if ctx.Err() == nil {
		t.Fatal("the snapshot failed before its second copy began")
	}
	f.wantDatabases("shop_01", "audit_01")
	if rows, err := state.SnapshotNamed(f.store.DB(), "s"); err != nil || len(rows) != 0 {
		t.Fatalf("a cancelled snapshot left %v: %v", rows, err)
	}
}
