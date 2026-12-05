package state

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func TestGrantOfferIsExactSingleUseAndExpires(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	args := []string{"--scope", "housekeeping", "--session", "claude:one", "--ttl", "1h"}
	if err := RecordGrantOffer(dir, "claude:one", args); err != nil {
		t.Fatal(err)
	}
	consume := func(session string, args []string) bool {
		t.Helper()
		var ok bool
		if err := s.Write(context.Background(), func(tx *sql.Tx) error { ok = ConsumeGrantOffer(tx, session, args); return nil }); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if consume("claude:two", args) || consume("claude:one", append(args, "--json")) {
		t.Fatal("offer widened")
	}
	if !consume("claude:one", args) || consume("claude:one", args) {
		t.Fatal("offer must be single use")
	}
	if err := RecordGrantOffer(dir, "claude:one", args); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`UPDATE meta SET value=? WHERE key=?`, time.Now().Add(-3*time.Minute).Format(time.RFC3339Nano), offerKey("claude:one", args)); err != nil {
		t.Fatal(err)
	}
	if consume("claude:one", args) {
		t.Fatal("expired offer accepted")
	}
}

func TestHousekeepingEndInvalidatesSameProcessAlias(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rec := Session{Harness: "claude", HarnessSession: "cleared", PID: 123, PIDStart: "same", State: SessionActive}
	if err := s.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := SaveSession(tx, rec); err != nil {
			return err
		}
		return SaveHousekeeping(tx, HousekeepingGrant{Harness: "claude", Session: "original", PID: 123, ProcessStart: "same"})
	}); err != nil {
		t.Fatal(err)
	}
	if len(HousekeepingGrants(s.DB(), rec)) != 1 {
		t.Fatal("missing fixture")
	}
	if err := EndHousekeeping(dir, "claude", "cleared"); err != nil {
		t.Fatal(err)
	}
	if len(HousekeepingGrants(s.DB(), rec)) != 0 {
		t.Fatal("ended alias retained grant")
	}
}
