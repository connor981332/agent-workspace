package sessions

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/connor981332/agent-workspace/internal/state"
)

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

// aw new's made-up ID stops matching once a hook has recorded the harness's own, or after /clear, and
// a lane claimed under it would belong to nobody the hook can recognize.
func TestIssuedPrefersTheHarnessID(t *testing.T) {
	got, err := IssuedBy(env(map[string]string{"CLAUDE_CODE_SESSION_ID": "real-id", Var: "claude:new-abc"}))
	if err != nil || len(got) != 1 || got[0] != (Issued{"claude", "real-id", "CLAUDE_CODE_SESSION_ID"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if got, _ = IssuedBy(env(map[string]string{"CLAUDE_CODE_SESSION_ID": "real-id", Var: "claude:chosen-by-the-harness"})); got[0].ID != "chosen-by-the-harness" {
		t.Errorf("a real %s was replaced: %+v", Var, got)
	}
	if got, _ = IssuedBy(env(map[string]string{Var: "claude:new-abc"})); got[0].ID != "new-abc" || got[0].Source != Var {
		t.Errorf("no harness ID yet: %+v", got)
	}
	if _, err := IssuedBy(env(map[string]string{Var: "claude"})); err == nil || !strings.Contains(err.Error(), "not <harness>:<session id>") {
		t.Errorf("a malformed %s: %v", Var, err)
	}
	got, _ = IssuedBy(env(map[string]string{"CODEX_THREAD_ID": "t1", "GROK_SESSION_ID": "g1"}))
	if len(got) != 2 || got[0].Harness != "codex" || got[1].Harness != "grok" {
		t.Errorf("each harness's variable: %+v", got)
	}
}

func TestIdentify(t *testing.T) {
	me := strconv.Itoa(os.Getpid())
	who, err := Identify(env(map[string]string{"CODEX_THREAD_ID": "t1", PIDVar: me}), "", "")
	if err != nil || who != (Identity{"codex", "t1", os.Getpid()}) || !who.Known() {
		t.Fatalf("Identify = %+v, %v", who, err)
	}
	if who, err := Identify(env(nil), "", ""); err != nil || who.Known() {
		t.Errorf("a person at a terminal: %+v, %v", who, err)
	}
	both := env(map[string]string{"CODEX_THREAD_ID": "t1", "GROK_SESSION_ID": "g1", PIDVar: me})
	for _, c := range []struct{ harness, session, want string }{
		{"", "", "choose with --harness"},
		{"", "g1", "go together"},
		{"claude", "", "not running inside a claude session"},
		{"grok", "other", "is not the session GROK_SESSION_ID says"},
	} {
		if _, err := Identify(both, c.harness, c.session); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Identify(%q, %q) = %v, want %q", c.harness, c.session, err, c.want)
		}
	}
	if who, err := Identify(both, "grok", "g1"); err != nil || who.Session != "g1" {
		t.Errorf("--harness grok --session g1: %+v, %v", who, err)
	}
	if _, err := Identify(env(map[string]string{"CODEX_THREAD_ID": "t1", PIDVar: "999999999"}), "", ""); err == nil || !strings.Contains(err.Error(), "not a running process") {
		t.Errorf("a gone %s: %v", PIDVar, err)
	}
}

func TestEnvAndMadeUp(t *testing.T) {
	if got := Env("claude", "new-1", 0); len(got) != 1 || got[0] != "AW_SESSION=claude:new-1" {
		t.Errorf("Env without a PID = %v", got)
	}
	if got := Env("claude", "x", 42); len(got) != 2 || got[1] != "AW_SESSION_PID=42" {
		t.Errorf("Env = %v", got)
	}
	h, id, ok := FromEnv(env(map[string]string{Var: "codex:abc"}))
	if !ok || h != "codex" || id != "abc" {
		t.Errorf("FromEnv = %q %q %v", h, id, ok)
	}
	for _, k := range []Kind{New, Pair, Open} {
		if id := NewID(k); !MadeUp(id) || !strings.HasPrefix(id, string(k)+"-") || len(id) != len(k)+17 {
			t.Errorf("NewID(%s) = %q", k, id)
		}
	}
	if MadeUp("0b4f-real") {
		t.Error("a harness's own ID counted as made up")
	}
}

func TestLiveness(t *testing.T) {
	gone := state.Session{State: state.SessionActive, PID: 999999999, PIDStart: "1"}
	unknown := state.Session{State: state.SessionActive}
	ended := state.Session{State: state.SessionEnded}
	if Running(gone) || !Gone(gone) {
		t.Error("a session whose process has gone is running")
	}
	if !Running(unknown) || Gone(unknown) {
		t.Error("a session with no known process must count as running: unknown protects")
	}
	if Running(ended) || Gone(ended) {
		t.Error("an ended session")
	}
	pair := unknown
	pair.Pair = true
	if !LivePair(pair, false) || LivePair(unknown, false) {
		t.Error("LivePair")
	}
}

func TestPaired(t *testing.T) {
	for _, c := range []struct {
		name              string
		s                 state.Session
		byDefault, always bool
	}{
		{"started in the owner checkout", state.Session{Home: state.HomeUnattached}, true, false},
		{"granted by the human", state.Session{Pair: true, Home: state.HomePair}, true, true},
		{"working in a lane", state.Session{Home: state.HomeUnattached, Lane: 1, LaneGeneration: 1}, false, false},
		{"released its lane", state.Session{Home: state.HomeUnattached, Lane: 1, LaneGeneration: 1, Released: "x"}, true, false},
		{"its lane was taken from under it", state.Session{Home: state.HomeUnattached, LaneGeneration: 1}, false, false},
		{"started in a lane and released it", state.Session{Home: state.HomeLane, Lane: 1, LaneGeneration: 1, Released: "x"}, false, false},
		{"started in a lane that is gone", state.Session{Home: state.HomeLane, LaneGeneration: 1, Released: "x"}, false, false},
	} {
		if got := Paired(c.s, true); got != c.byDefault {
			t.Errorf("%s: paired by default is %v", c.name, got)
		}
		if got := Paired(c.s, false); got != c.always {
			t.Errorf("%s: paired with owner_sessions = lane is %v", c.name, got)
		}
	}
}
