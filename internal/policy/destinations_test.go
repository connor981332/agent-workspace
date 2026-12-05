package policy

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDestinationOf(t *testing.T) {
	f := newFixture(t)
	s := f.scope(Unattached)
	for _, tc := range []struct {
		rel, kind, lane string
		ok              bool
	}{
		{"README.md", "owner", "", true},
		{"api/src/x.go", "owner", "", true},
		{".worktrees/02/cypress/a.png", "lane", "02", true},
		{"api/.worktrees/01/src/x.go", "lane", "01", true},
		{".worktrees", "lane", "", true},
		{".git/aw/state.db", "state", "", true},
		{".git/config", "git", "", true},
		{"api/.git/index", "git", "", true},
	} {
		d, ok := s.destinationOf(filepath.Join(f.owner, tc.rel))
		if ok != tc.ok || d.kind != tc.kind || d.lane != tc.lane {
			t.Errorf("%s: got %+v %v, want %s %q", tc.rel, d, ok, tc.kind, tc.lane)
		}
	}
	if _, ok := s.destinationOf(filepath.Join(f.home, "x")); ok {
		t.Error("a path outside the owner checkout is not a workspace destination")
	}
}

// An unattached session is refused by what it would change, with exits that reach it: never attach
// for another lane, and the grant only when it has none.
func TestUnattachedRefusalNamesTheDestination(t *testing.T) {
	f := newFixture(t)
	s := f.scope(Unattached)
	s.Session = "claude:owner"
	lane := Decide(s, Call{Tool: Write, Cwd: f.owner, Paths: []string{filepath.Join(f.owner, ".worktrees", "02", "x")}})
	msg := lane.Message()
	if lane.Verdict != Deny || !strings.Contains(msg, "in lane 02, which this session does not hold") ||
		!strings.Contains(msg, "aw sweep --clean-ignored 2") || !strings.Contains(msg, "aw delegate --scope housekeeping --session claude:owner") ||
		strings.Contains(msg, "bin/aw attach") {
		t.Errorf("a write in another lane: %v", lane)
	}
	s.Housekeeping = true
	if msg := Decide(s, Call{Tool: Write, Cwd: f.owner, Paths: []string{filepath.Join(f.owner, ".worktrees", "02", "x")}}).Message(); strings.Contains(msg, "aw delegate") {
		t.Errorf("a granted session is not offered the grant again: %s", msg)
	}
	state := Decide(s, Call{Tool: Write, Cwd: f.owner, Paths: []string{filepath.Join(f.owner, ".git", "aw", "state.db")}})
	if state.Verdict != Deny || !strings.Contains(state.Message(), "aw's own state") {
		t.Errorf("a write to aw's state: %v", state)
	}
	// From inside a lane's directory the session is still unattached: cwd changes no authority.
	owner := Decide(s, Call{Tool: Write, Cwd: f.lane, Paths: []string{filepath.Join(f.owner, "AGENTS.md")}})
	if owner.Verdict != Deny || !strings.Contains(owner.Message(), "the owner checkout belongs to the human") {
		t.Errorf("a write to the owner's files from a lane directory: %v", owner)
	}
}

// The owner's secret is still the owner's file when the secrets safeguard is off.
func TestUnattachedSecretWriteRefused(t *testing.T) {
	f := newFixture(t)
	s := f.scope(Unattached)
	s.Safeguards = nil
	secret := filepath.Join(f.owner, "api", ".env")
	if d := Decide(s, Call{Tool: Write, Cwd: f.owner, Paths: []string{secret}}); d.Verdict != Deny {
		t.Errorf("an unattached write to the owner's secret: %v", d)
	}
	if d := Decide(s, Call{Tool: Read, Cwd: f.owner, Paths: []string{secret}}); d.Verdict != Allow {
		t.Errorf("a read with the secrets safeguard off: %v", d)
	}
}
