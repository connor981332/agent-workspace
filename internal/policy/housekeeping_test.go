package policy

import "testing"

func TestHousekeepingOperationDoesNotWiden(t *testing.T) {
	for _, c := range []struct {
		command string
		args    []string
		want    bool
	}{
		{"sweep", []string{"--apply", "02"}, true}, {"sweep", []string{"--apply=true", "--retry=4"}, true},
		{"sweep", []string{"--retry", "5"}, false}, {"sweep", []string{"--retry=6"}, false},
		{"sweep", []string{"--pushed=false", "--apply"}, false}, {"sweep", []string{"--force"}, false},
		{"park", []string{"02"}, true}, {"unpark", []string{"02"}, true}, {"park", []string{"02", "--json"}, true}, {"unpark", nil, true}, {"setup", nil, false}, {"delegate", nil, false},
	} {
		if got := HousekeepingOperation(c.command, c.args, map[int]string{4: "recycle", 5: "reclaim", 6: "discard"}); got != c.want {
			t.Errorf("%s %v = %v", c.command, c.args, got)
		}
	}
	s := Scope{Owner: "/owner", Role: Unattached, Session: "claude:one", Housekeeping: true, AskSupported: true}
	for _, src := range []string{"aw sweep --apply", "bash -c 'aw sweep --apply'", "env X=y aw sweep --apply=true 02", "echo $(aw sweep --apply)", "aw park 02 && aw unpark 02"} {
		if d := Decide(s, Call{Tool: Shell, Cwd: "/owner", Command: src}); d.Verdict != Allow {
			t.Errorf("%s: %+v", src, d)
		}
	}
	for _, src := range []string{"aw sweep --apply --pushed=true", "aw sweep --apply --unknown", "aw sweep --retry=9", "aw delegate --scope housekeeping --session claude:two"} {
		if d := Decide(s, Call{Tool: Shell, Cwd: "/owner", Command: src}); d.Verdict == Allow {
			t.Errorf("widened: %s", src)
		}
	}
}
