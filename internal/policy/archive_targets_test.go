package policy

import (
	"os"
	"path/filepath"
	"testing"
)

// A built-in cleanup removes or recreates a symlink entry itself, so guards judge the link's own
// path in the lane, not wherever it points.
func TestGuardTargetsJudgeSymlinkEntriesThemselves(t *testing.T) {
	owner, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(owner, ".worktrees", "01", "cypress")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	s := Scope{Owner: owner, Guards: []TeamGuard{{Name: "output", Paths: []string{"cypress/**"}, Message: "keep output"}}}
	if d := GuardTargets(s, []string{link}); d.Verdict != Deny {
		t.Fatalf("a guarded symlink entry escaped its guard by pointing outside: %+v", d)
	}
	inner := filepath.Join(owner, "secret")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inner, link); err != nil {
		t.Fatal(err)
	}
	s.Guards = []TeamGuard{{Name: "secret", Paths: []string{"secret/**", "secret"}, Message: "keep secret"}}
	if d := GuardTargets(s, []string{link}); d.Verdict != Allow {
		t.Fatalf("removing a link was judged as writing its target: %+v", d)
	}
	s.Guards[0].Ask = true
	s.Guards = append(s.Guards, TeamGuard{Name: "output", Paths: []string{"cypress/**"}, Ask: true, Message: "ask first"})
	if d := GuardTargets(s, []string{link}); d.Verdict != Ask {
		t.Fatalf("an ask guard on the entry did not ask: %+v", d)
	}
}
