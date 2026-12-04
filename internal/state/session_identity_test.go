package state

import (
	"context"
	"database/sql"
	"testing"
)

func TestSessionIdentityAdoptionIsAtomicAndKeepsLaunchAlias(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var id int
	if err := s.Write(context.Background(), func(tx *sql.Tx) error {
		id, err = SaveSession(tx, Session{Harness: "claude", HarnessSession: "new-launch", State: SessionActive})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	lock, err := s.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Exec(`UPDATE sessions SET purpose = 'lock'`); err != nil {
		t.Fatal(err)
	}
	if err := RecordSessionIdentity(dir, id, "first", 123, "start", true); err == nil {
		t.Fatal("a busy database must reject the whole observation without waiting")
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	rec, err := SessionByHarnessID(s.DB(), "claude", "new-launch")
	if err != nil || rec.PID != 0 || len(rec.Joined) != 0 || rec.HarnessSession != "new-launch" {
		t.Fatalf("partial adoption: %+v, %v", rec, err)
	}
	for _, real := range []string{"first", "cleared", "cleared-again"} {
		if err := RecordSessionIdentity(dir, id, real, 123, "start", true); err != nil {
			t.Fatal(err)
		}
		rec, err := SessionByHarnessID(s.DB(), "claude", "new-launch")
		if err != nil || rec.ID != id || rec.HarnessSession != real || rec.PID != 123 || len(rec.Joined) != 0 {
			t.Fatalf("lost launch identity after %s: %+v, %v", real, rec, err)
		}
	}
}

func TestProcessChangesSessionWithoutDuplicatingItsHold(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ids := map[string]int{}
	if err := s.Write(context.Background(), func(tx *sql.Tx) error {
		for _, rec := range []Session{
			{Harness: "claude", HarnessSession: "old", PID: 123, PIDStart: "primary"},
			{Harness: "claude", HarnessSession: "new", PID: 456, PIDStart: "new"},
			{Harness: "claude", HarnessSession: "reused-pid", PID: 123, PIDStart: "different-start"},
			{Harness: "codex", HarnessSession: "other-harness", PID: 123, PIDStart: "primary"},
		} {
			rec.State = SessionActive
			id, err := SaveSession(tx, rec)
			if err != nil {
				return err
			}
			ids[rec.HarnessSession] = id
		}
		return JoinSession(tx, ids["old"], 789, "resumed")
	}); err != nil {
		t.Fatal(err)
	}
	if err := RecordSessionIdentity(dir, ids["new"], "new", 123, "primary", true); err != nil {
		t.Fatal(err)
	}
	old, err := SessionByHarnessID(s.DB(), "claude", "old")
	if err != nil || old.Has(123, "primary") || !old.Has(789, "resumed") || old.State != SessionActive {
		t.Fatalf("the other resumed process must keep its session: %+v, %v", old, err)
	}
	// Moving the last joined process must interrupt the empty record, rather than converting it
	// into an unknown PID-less holder. PID reuse and another harness are untouched.
	if err := RecordSessionIdentity(dir, ids["new"], "new", 789, "resumed", true); err != nil {
		t.Fatal(err)
	}
	old, err = SessionByHarnessID(s.DB(), "claude", "old")
	if err != nil || old.State != SessionInterrupted || len(old.Processes()) != 0 {
		t.Fatalf("old record still holds: %+v, %v", old, err)
	}
	for _, rec := range []struct{ harness, session string }{{"claude", "reused-pid"}, {"codex", "other-harness"}} {
		got, err := SessionByHarnessID(s.DB(), rec.harness, rec.session)
		if err != nil || got.PID != 123 || got.State != SessionActive {
			t.Fatalf("unrelated record changed: %+v, %v", got, err)
		}
	}
}
