package state

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

func TestApprovalRunsOnlyOnceAfterTheHarnessAsked(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	call := Approval{Harness: "codex", Session: "one", Cwd: "/w", Command: "git push --force"}
	take := func(code string) (Approval, error) {
		t.Helper()
		var a Approval
		var taken error
		if err := s.Write(context.Background(), func(tx *sql.Tx) error { a, taken = TakeApproval(tx, code); return nil }); err != nil {
			t.Fatal(err)
		}
		return a, taken
	}

	code, err := RecordApproval(dir, call)
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := s.DB().QueryRow(`SELECT group_concat(key || value) FROM meta WHERE key LIKE 'approval:%'`).Scan(&raw); err != nil || strings.Contains(raw, code) {
		t.Fatalf("the code itself is stored, or nothing is: %v %q", err, raw)
	}
	// Another session's prompt, or another code, marks nothing; unasked, the call does not run.
	if err := MarkApprovalAsked(dir, "codex", "two", code); err != nil {
		t.Fatal(err)
	}
	if _, err := take(code); err == nil || !strings.Contains(err.Error(), "did not ask") {
		t.Fatalf("unasked call: %v", err)
	}
	if _, err := take(code); err == nil || !strings.Contains(err.Error(), "no call waiting") {
		t.Fatalf("a refused call stays usable: %v", err)
	}

	code, err = RecordApproval(dir, call)
	if err != nil {
		t.Fatal(err)
	}
	if err := MarkApprovalAsked(dir, "codex", "one", code); err != nil {
		t.Fatal(err)
	}
	got, err := take(code)
	if err != nil || got.Command != call.Command || got.Cwd != "/w" || got.Session != "one" {
		t.Fatalf("asked call: %+v %v", got, err)
	}
	if _, err := take(code); err == nil {
		t.Fatal("a call ran twice")
	}

	// An old call expires, and storing another drops it.
	code, err = RecordApproval(dir, call)
	if err != nil {
		t.Fatal(err)
	}
	_ = MarkApprovalAsked(dir, "codex", "one", code)
	old := time.Now().Add(-ApprovalTTL - time.Minute).UTC().Format(time.RFC3339Nano)
	if _, err := s.DB().Exec(`UPDATE meta SET value=json_set(value,'$.created',?) WHERE key=?`, old, approvalKey(code)); err != nil {
		t.Fatal(err)
	}
	if _, err := take(code); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired call: %v", err)
	}
	code, _ = RecordApproval(dir, call)
	if _, err := s.DB().Exec(`UPDATE meta SET value=json_set(value,'$.created',?) WHERE key=?`, old, approvalKey(code)); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordApproval(dir, call); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.DB().QueryRow(`SELECT count(*) FROM meta WHERE key=?`, approvalKey(code)).Scan(&n); err != nil || n != 0 {
		t.Fatalf("expired call kept: %d %v", n, err)
	}
}
