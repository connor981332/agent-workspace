package cli

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/connor981332/agent-workspace/internal/state"
)

func envOf(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

// identityFixture records lane 1 at generation 2 and one session attached to it, under the
// harness ID given.
func identityFixture(t *testing.T, harnessSession string, generation int) string {
	t.Helper()
	dir := t.TempDir()
	s, err := state.Open(dir, state.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Write(context.Background(), func(tx *sql.Tx) error {
		if err := state.InsertLane(tx, state.Lane{Number: 1, Name: "work", State: state.LaneClaimed, Generation: 2, Created: state.Now()}); err != nil {
			return err
		}
		_, err := state.SaveSession(tx, state.Session{Harness: "claude", HarnessSession: harnessSession, State: state.SessionActive,
			Lane: 1, LaneGeneration: generation, Home: state.HomeLane})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWhoamiLabelIsTheIssuedIdentity(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string // "" for no label
		warn bool
	}{
		{"canonical only", map[string]string{"CLAUDE_CODE_SESSION_ID": "real"}, "claude:real", false},
		{"placeholder until the harness says", map[string]string{"AW_SESSION": "claude:new-0123456789abcdef"}, "claude:new-0123456789abcdef", false},
		{"adopted alias", map[string]string{"AW_SESSION": "claude:new-0123456789abcdef", "CLAUDE_CODE_SESSION_ID": "real"}, "claude:real", false},
		{"ambiguous", map[string]string{"CLAUDE_CODE_SESSION_ID": "c1", "CODEX_THREAD_ID": "t1"}, "", false},
		{"malformed, shown as before", map[string]string{"AW_SESSION": "session-1"}, "session-1", true},
		{"none", map[string]string{}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, warned := sessionLabel(envOf(tc.env))
			if (got == nil) != (tc.want == "") || got != nil && *got != tc.want {
				t.Fatalf("label = %v, want %q", got, tc.want)
			}
			if (len(warned) > 0) != tc.warn {
				t.Fatalf("warnings = %v", warned)
			}
			for _, w := range warned {
				if strings.Contains(w, "session-1") {
					t.Fatalf("warning repeats the variable's value: %q", w)
				}
			}
		})
	}
}

// Before the first hook records the harness's own ID, the record is under the launch name: whoami
// finds it as attach's hooks do, and labels it with the harness's ID.
func TestWhoamiFindsAttachmentThroughLaunchAlias(t *testing.T) {
	dir := identityFixture(t, "new-0123456789abcdef", 2)
	env := envOf(map[string]string{"AW_SESSION": "claude:new-0123456789abcdef", "CLAUDE_CODE_SESSION_ID": "real"})
	lane, _, warned := findAttachment(env, dir, 9, false, false)
	if lane == nil || lane.Lane != "01" || lane.Name != "work" || len(warned) != 0 {
		t.Fatalf("attachment = %+v, warnings %v", lane, warned)
	}
	if label, _ := sessionLabel(env); label == nil || *label != "claude:real" {
		t.Fatalf("label = %v", label)
	}
	// Another session's alias is not adopted: the harness names a different session.
	other := envOf(map[string]string{"AW_SESSION": "codex:new-0123456789abcdef", "CLAUDE_CODE_SESSION_ID": "real"})
	if lane, _, _ := findAttachment(other, dir, 9, false, false); lane != nil {
		t.Fatalf("adopted another harness's record: %+v", lane)
	}
}

func TestWhoamiCanonicalOnlyFindsAttachment(t *testing.T) {
	dir := identityFixture(t, "real", 2)
	lane, _, warned := findAttachment(envOf(map[string]string{"CLAUDE_CODE_SESSION_ID": "real"}), dir, 9, false, false)
	if lane == nil || lane.Lane != "01" || len(warned) != 0 {
		t.Fatalf("attachment = %+v, warnings %v", lane, warned)
	}
}

// A recycled lane: the record names an older generation, so no lane is inferred, and it says so.
func TestWhoamiStaleGenerationIsUnknown(t *testing.T) {
	dir := identityFixture(t, "new-0123456789abcdef", 1)
	env := envOf(map[string]string{"AW_SESSION": "claude:new-0123456789abcdef", "CLAUDE_CODE_SESSION_ID": "real"})
	lane, _, warned := findAttachment(env, dir, 9, false, false)
	if lane != nil || len(warned) != 1 || !strings.Contains(warned[0], "stale") {
		t.Fatalf("attachment = %+v, warnings %v", lane, warned)
	}
}
