package policy

import (
	"path/filepath"
	"testing"
)

// The coordinating commands by who runs them (docs/spec/trust.md, "Coordinating agents").
func TestCoordination(t *testing.T) {
	f := newFixture(t)
	own := filepath.Base(f.lane)
	const silent, noted, asked = "silent", "noted", "asked"
	for _, tc := range []struct{ src, pair, unattached, lane string }{
		{"aw new 'fix the tax' --prompt \"$BRIEF\"", silent, silent, noted},
		{"aw open done", silent, silent, noted},
		{"aw resume", silent, silent, noted},
		{"aw park idle", silent, silent, noted},
		{"aw unpark idle", silent, silent, noted},
		{"aw sweep", silent, silent, silent},
		{"aw sweep --refresh", silent, silent, silent},
		{"aw sweep --apply", silent, silent, noted},
		{"aw sweep --pushed", silent, silent, silent},
		{"aw sweep --pushed --apply", silent, asked, asked},
		{"aw --pushed=true sweep --apply", silent, asked, asked},
		{"aw sweep --apply --unknown", silent, asked, asked},
		{"aw sweep --retry 4", silent, asked, asked},
		{"aw sweep --clean-ignored other --apply", silent, asked, asked},
		{"aw sweep --clean-ignored " + own + " --apply", silent, asked, noted},
		{"aw sweep --clean-ignored " + own + " --clean-ignored other --apply", silent, asked, asked},
		{"aw archives", silent, silent, silent},
		{"aw archives --restore x", silent, noted, noted},
		{"aw archives --files --restore x", silent, noted, noted},
		{"aw containers up", silent, noted, noted},
		{"aw containers recreate", silent, asked, asked},
		{"aw discard idle --yes", silent, silent, noted},
		{"aw discard held --yes", asked, asked, asked},
		{"aw discard \"$LANE\" --yes", asked, asked, asked},
		{"aw discard idle --force --yes", silent, asked, asked},
		{"aw --force=true discard idle --yes", silent, asked, asked},
		{"aw discard held --force --yes", asked, asked, asked},
		{"aw delegate --scope maintenance", silent, asked, asked},
		{"aw upgrade", silent, asked, asked},
	} {
		for role, want := range map[Role]string{Pair: tc.pair, Unattached: tc.unattached, Lane: tc.lane} {
			s := f.scope(role)
			s.AskSupported = true
			s.Safeguards = nil // the archived files' own destinations have their own rule
			s.LaneHeld = func(ref string) bool { return ref == "held" }
			cwd := f.owner
			if role == Lane {
				cwd = f.lane
			}
			d := Decide(s, Call{Tool: Shell, Cwd: cwd, Command: tc.src})
			got := d.Verdict.String()
			switch {
			case d.Verdict == Ask:
				got = asked
			case d.Verdict == Allow && d.Note != "":
				got = noted
			case d.Verdict == Allow:
				got = silent
			}
			if got != want {
				t.Errorf("%v: %s: %s, want %s (%s: %s%s)", role, tc.src, got, want, d.Rule, d.Message(), d.Note)
			}
		}
	}
}

// Git's own worktrees are the human's affair in the owner checkout, and aw's in a lane.
func TestWorktrees(t *testing.T) {
	f := newFixture(t)
	run(t, f.scope(Pair), f.owner, []tcase{{"git worktree add /tmp/x", Allow, ""}, {"git worktree list", Allow, ""}})
	run(t, f.scope(Lane), f.lane, []tcase{{"git worktree add /tmp/x", Deny, "git"}})
}
