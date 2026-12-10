package harness

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/connor981332/agent-workspace/internal/policy"
	"github.com/connor981332/agent-workspace/internal/problem"
)

func TestCodexCanRewrite(t *testing.T) {
	dir := t.TempDir()
	for version, want := range map[string]bool{"0.130.9": false, "0.131.0": true, "0.174.0": true, "0.173.0-alpha.4.1": true, "1.0.0": true, "": false} {
		path := filepath.Join(dir, "rollout-"+version+".jsonl")
		meta := `{"type":"session_meta","payload":{"id":"x","cwd":"/w","originator":"codex-tui"}}`
		if version != "" {
			meta = `{"type":"session_meta","payload":{"id":"x","cwd":"/w","cli_version":"` + version + `","source":"cli"}}`
		}
		if err := os.WriteFile(path, []byte(meta+"\n{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := CodexCanRewrite(path); got != want {
			t.Errorf("version %q: %v, want %v", version, got, want)
		}
	}
	if CodexCanRewrite("") || CodexCanRewrite("relative.jsonl") || CodexCanRewrite(filepath.Join(dir, "missing")) {
		t.Error("a session file aw cannot read must mean no")
	}
}

func TestApproveCommandShowsTheCallAndKeepsItsCode(t *testing.T) {
	cmd := ApproveCommand("/home/me/ws", "0123abcd", "aw: it's the human's call", "git push --force origin 'x'\n&& echo \"$HOME\"")
	want := `/home/me/ws/bin/aw approve 0123abcd 'aw: it’s the human’s call' 'git push --force origin ’x’ && echo "$HOME"'`
	if cmd != want {
		t.Fatalf("got  %s\nwant %s", cmd, want)
	}
	if code, ok := approveCode(cmd, "/home/me/ws"); !ok || code != "0123abcd" {
		t.Errorf("code %q %v", code, ok)
	}
	spaced := ApproveCommand("/home/me/my ws", "c0de", "why", "ls")
	if !strings.HasPrefix(spaced, `'/home/me/my ws/bin/aw' approve c0de `) {
		t.Errorf("owner with a space: %s", spaced)
	}
	if code, ok := approveCode(spaced, "/"); !ok || code != "c0de" {
		t.Errorf("code %q %v", code, ok)
	}
	for _, other := range []string{"ls", "bin/aw approve", "bin/aw sweep x", "bin/aw approve x; rm -rf y", "echo $(bin/aw approve x)"} {
		if code, ok := approveCode(other, "/w"); ok {
			t.Errorf("%q read as approving %q", other, code)
		}
	}
}

func TestCodexPermissionRequestPayload(t *testing.T) {
	raw := `{"session_id":"s","turn_id":"t","transcript_path":"/h/r.jsonl","cwd":"/w","hook_event_name":"PermissionRequest","model":"m","permission_mode":"default","tool_name":"Bash","tool_input":{"command":"/w/bin/aw approve c0de 'why' 'ls'"}}`
	p, a, err := Normalize("codex", PermissionRequest, []byte(raw))
	if err != nil || a.name != "codex" || p.Event != PermissionRequest || p.Transcript != "/h/r.jsonl" {
		t.Fatalf("%+v %v", p, err)
	}
	if code, ok := approveCode(p.Call.Command, p.Cwd); !ok || code != "c0de" {
		t.Errorf("code %q %v", code, ok)
	}
}

func TestOpenCodeAsksOnlyWhereThePluginCan(t *testing.T) {
	asked := policy.Decision{Verdict: policy.Ask, Problem: problem.Problem{What: "push?"}}
	for _, canAsk := range []bool{false, true} {
		raw := `{"hook_event_name":"pre-tool-use","sessionID":"s","cwd":"/w","tool":"shell","input":{"command":"ls"}}`
		if canAsk {
			raw = strings.Replace(raw, `{`, `{"ask":true,`, 1)
		}
		p, a, err := Normalize("opencode", PreToolUse, []byte(raw))
		if err != nil || p.CanAsk != canAsk {
			t.Fatalf("%v: %+v %v", canAsk, p, err)
		}
		var out, errOut bytes.Buffer
		code := a.reply(p, asked, &out, &errOut)
		want := Deny
		if canAsk {
			want = AskInPlace
		}
		if code != want || !strings.Contains(errOut.String(), "push?") {
			t.Errorf("%v: status %d, %q", canAsk, code, errOut.String())
		}
	}
}
