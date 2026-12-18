package lanes

import (
	"strings"
	"testing"

	"github.com/connor981332/agent-workspace/internal/state"
)

func TestShellHoldNamesTheShellNotAnAgent(t *testing.T) {
	seen := state.Session{Harness: "shell", HarnessSession: "new-1", PID: 42, PIDStart: "x"}
	unseen := state.Session{Harness: "shell", HarnessSession: "new-2"}
	agent := state.Session{Harness: "claude", HarnessSession: "a", PID: 43, PIDStart: "y"}
	if onlyShells(nil) || onlyShells([]state.Session{seen, agent}) || !onlyShells([]state.Session{seen, unseen}) {
		t.Fatal("onlyShells is wrong")
	}
	cases := []struct {
		holders      []state.Session
		handoff      *HandoffStatus
		section, why string
	}{
		{[]state.Session{seen}, nil, Running, "your shell holds it until it exits"},
		{[]state.Session{seen}, &HandoffStatus{}, NeedsYou, "handed off; your shell still holds it until it exits"},
		{[]state.Session{seen}, &HandoffStatus{Stale: true}, Running, "your shell holds it until it exits"},
		{[]state.Session{unseen}, &HandoffStatus{}, NeedsYou, "handed off; your shell still holds it, and aw cannot see whether it is still open (it was opened in its own tab) → once it has exited, aw detach --lane 3 --session shell:new-2"},
		{[]state.Session{unseen, unseen}, nil, Running, "for each of shell:new-2, shell:new-2"},
	}
	for _, c := range cases {
		section, why := shellHold(&LaneStatus{Number: 3, holders: c.holders, Handoff: c.handoff})
		if section != c.section || !strings.HasSuffix(why, c.why) {
			t.Errorf("shellHold(%v, %v) = %q, %q; want %q, ...%q", c.holders, c.handoff, section, why, c.section, c.why)
		}
	}
}
