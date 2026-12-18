package harness

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/connor981332/agent-workspace/internal/policy"
	"github.com/connor981332/agent-workspace/internal/shell"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// Codex cannot be told to ask by a hook (its PreToolUse "ask" is not supported, and lets the call
// through), but it asks before a command one of its rules marks "prompt", and a hook can rewrite a
// call. So for a shell command the human should decide, aw stores the command and rewrites the call
// to `<owner>/bin/aw approve <code> '<why>' '<command>'`, which the rule written by aw setup
// (sandbox.CodexRulesFile) matches. Codex's PermissionRequest hook marks the stored call asked, and
// aw approve runs it only then: where the rule is not loaded, Codex runs aw approve without asking,
// and aw approve refuses (docs/spec/trust.md, "The human decides in place").

// codexRewriteSince is the first Codex release that applies a PreToolUse hook's updatedInput
// (openai/codex#20527, in 0.131.0). An older one would run the original call.
var codexRewriteSince = [3]int{0, 131, 0}

var codexVersion = regexp.MustCompile(`"cli_version"\s*:\s*"(\d+)\.(\d+)\.(\d+)`)

// CodexCanRewrite reports whether the Codex that wrote this session file applies rewritten calls.
// Its version is in the file's first record; a file aw cannot read means no.
func CodexCanRewrite(transcript string) bool {
	if !filepath.IsAbs(transcript) {
		return false
	}
	f, err := os.Open(transcript)
	if err != nil {
		return false
	}
	defer f.Close()
	head, _ := io.ReadAll(io.LimitReader(f, 64<<10))
	m := codexVersion.FindSubmatch(head)
	if m == nil {
		return false
	}
	for i := range 3 {
		n, _ := strconv.Atoi(string(m[i+1]))
		if n != codexRewriteSince[i] {
			return n > codexRewriteSince[i]
		}
	}
	return true
}

// ApproveCommand is the command Codex asks the human about. The reason and the command are there
// for the human to read; aw approve runs the stored command, not these words. They are single-quoted
// with no quote inside, so that Codex can split the line into words and match its rule.
func ApproveCommand(owner, code, why, command string) string {
	shown := func(s string) string {
		s = strings.Join(strings.Fields(s), " ")
		return "'" + strings.ReplaceAll(s, "'", "’") + "'"
	}
	return quoteWord(filepath.Join(owner, "bin", "aw")) + " approve " + code + " " + shown(why) + " " + shown(command)
}

func quoteWord(s string) string {
	if strings.ContainsAny(s, " \t'\"\\$`*?[]{}()<>|&;#~!") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

// codexApproval stores the call and returns the hook's reply that hands Codex aw approve instead.
// false: the call cannot go to the human this way, and it is refused as before.
func codexApproval(p Payload, scope policy.Scope, stateDir string, d policy.Decision) (string, bool) {
	if stateDir == "" || p.Session == "" || !CodexCanRewrite(p.Transcript) {
		return "", false
	}
	code, err := state.RecordApproval(stateDir, state.Approval{Harness: p.Harness, Session: p.Session, Cwd: p.Call.Cwd, Command: p.Call.Command, Reason: waitingText(d.Message())})
	if err != nil {
		return "", false
	}
	out, err := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":      "PreToolUse",
		"permissionDecision": "allow",
		"updatedInput":       map[string]any{"command": ApproveCommand(scope.Owner, code, "aw: "+d.Problem.What, p.Call.Command)},
	}})
	return string(out), err == nil
}

// noteAsked marks the stored call a Codex approval prompt is about as asked (best effort: unmarked,
// aw approve refuses it).
func noteAsked(p Payload) {
	code, ok := approveCode(p.Call.Command, p.Cwd)
	if !ok {
		return
	}
	if dir := approvalStateDir(p.Cwd); dir != "" {
		_ = state.MarkApprovalAsked(dir, p.Harness, p.Session, code)
	}
}

// clearApprovalWaiting clears the dashboard when a turn ends, including after denial without
// another tool call. It does not grant or consume approval.
func clearApprovalWaiting(p Payload) {
	if dir := approvalStateDir(p.Cwd); dir != "" {
		_ = state.ClearApprovalWaiting(dir, p.Harness, p.Session)
	}
}

func approvalStateDir(cwd string) string {
	ws, err := workspace.Find(cwd)
	if err != nil {
		return ""
	}
	dir, _ := ws.StateDir()
	return dir
}

// approveCode is the code in an `aw approve <code> …` command line.
func approveCode(command, cwd string) (string, bool) {
	parsed, err := shell.Parse(command, shell.Dir{Logical: cwd, Physical: shell.Resolve(cwd), Known: true}, nil)
	if err != nil || len(parsed.Commands) != 1 {
		return "", false
	}
	args := parsed.Commands[0].Args
	if len(args) < 3 || !args[0].Known || filepath.Base(args[0].Text) != "aw" || args[1].Text != "approve" || !args[2].Known {
		return "", false
	}
	return args[2].Text, true
}

// OfferGrants records, for each aw command in a call the human is asked about, that it was offered:
// the commands that check for an agent caller accept exactly such a call once it is approved
// (state.ConsumeGrantOffer).
func OfferGrants(stateDir, session, command, cwd string) {
	parsed, err := shell.Parse(command, shell.Dir{Logical: cwd, Physical: shell.Resolve(cwd), Known: true}, nil)
	if err != nil {
		return
	}
	for _, c := range parsed.Commands {
		if c.Name() != "aw" && c.Name() != "bin/aw" {
			continue
		}
		words := []string{}
		for _, w := range c.Args[1:] {
			if !w.Known {
				words = nil
				break
			}
			words = append(words, w.Text)
		}
		if len(words) > 0 {
			if words[0] == "delegate" {
				_ = state.RecordGrantOffer(stateDir, session, words[1:])
			}
			if words[0] == "sweep" || words[0] == "archives" || words[0] == "config" {
				_ = state.RecordGrantOffer(stateDir, session, words)
			}
		}
	}
}
