package policy

import (
	"slices"
	"strings"

	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/shell"
)

// Coordination reports whether an aw command coordinates lanes without losing anyone's work: starting
// sessions, shelving lanes, removing what is proven merged or archived first, bringing archives back and
// starting containers. Any agent may run these (docs/spec/trust.md, "Coordinating agents"). It is shared
// by the hook and the commands. A lane that a live session holds is still the human's to discard, which
// the caller checks, since the words alone do not say. args are every word but the command's own name.
func Coordination(command string, args []string) bool {
	switch command {
	case "new", "open", "resume", "park", "unpark", "archives":
		return true
	case "discard":
		return !flagSet(args, "--force") // which loses uncommitted work
	case "sweep":
		// With no retries known, this refuses --retry, --pushed and any flag aw does not know.
		return HousekeepingOperation(command, args, nil) && !(flagGiven(args, "--clean-ignored") && flagSet(args, "--apply"))
	case "containers":
		return slices.Contains(args, "up")
	}
	return false
}

// flagGiven reports whether a flag is written at all, before the -- that ends aw's own.
func flagGiven(args []string, name string) bool {
	return slices.ContainsFunc(ownFlags(args), func(a string) bool { return a == name || strings.HasPrefix(a, name+"=") })
}

// flagSet is flagGiven for a switch, which =false turns off.
func flagSet(args []string, name string) bool {
	return slices.ContainsFunc(ownFlags(args), func(a string) bool {
		return a == name || strings.HasPrefix(a, name+"=") && a != name+"=false"
	})
}

func ownFlags(args []string) []string {
	if i := slices.Index(args, "--"); i >= 0 {
		return args[:i]
	}
	return args
}

// commandWords are an aw command's words without the subcommand's name. Options may stand before it, so
// they are read too.
func commandWords(c shell.Command, sub string) (words []string, known bool) {
	named := false
	known = true
	for _, w := range c.Args[1:] {
		if !named && w.Known && w.Text == sub {
			named = true
			continue
		}
		known = known && w.Known
		words = append(words, w.Text)
	}
	return words, known
}

// foremanRule decides the coordinating commands: silent for a session in the owner checkout, which may
// direct the lanes, and a note for a lane's, which does its own work. ok is false for any other command.
func foremanRule(s Scope, sub string, c shell.Command) (d Decision, ok bool) {
	words, known := commandWords(c, sub)
	if !known && (sub == "discard" || sub == "sweep" || sub == "containers") {
		return allow(), false // what it does depends on words aw cannot read; a purpose or prompt may be anything
	}
	if sub == "sweep" && s.Role == Lane && flagSet(words, "--apply") && HousekeepingOperation(sub, words, nil) && ownLaneRef(s, flagValue(words, "--clean-ignored")) {
		return allowWith(problem.New("aw: this archives this lane's ignored files and removes them; aw archives --files --restore brings them back", "")), true
	}
	if !Coordination(sub, words) {
		return allow(), false
	}
	switch {
	case sub == "discard":
		if d := discardRule(s, words); d.Verdict != Allow {
			return d, true
		}
	case sub == "sweep" && !flagSet(words, "--apply"):
		return allow(), true // a report, or a fetch asked for by name
	case sub == "archives":
		if !flagGiven(words, "--restore") {
			return allow(), true
		}
		return allowWith(problem.New("aw: this adds the archived work back beside what is there, and removes nothing; tell the human where it went", "")), true
	case sub == "containers":
		return allowWith(problem.New("aw: the human and every lane share this container; aw leaves one in use alone, and replaces an idle one whose configuration changed", "")), true
	}
	if s.Role == Lane {
		return allowWith(problem.Errorf("aw: aw %s directs other work, and this session has a lane of its own to finish; go ahead if this task needs it, or ask the human in the conversation", sub)), true
	}
	return allow(), true
}

// discardRule asks before a lane that another live session holds is discarded: that is someone else's
// work in progress. It applies to pair sessions too.
func discardRule(s Scope, words []string) Decision {
	for _, w := range words {
		if strings.HasPrefix(w, "-") || (s.Role == Lane && ownLaneRef(s, w)) {
			continue
		}
		if s.LaneHeld != nil && s.LaneHeld(w) {
			return ask("owner-only", problem.Errorf("a running session holds lane %s, and aw discard would take its work away, so the human decides", w).WithFix("approve it if that session's work should go; its branches are archived first").Protecting("another session's work in progress"))
		}
	}
	return allow()
}

// pairDiscardRule is the one coordinating command a pair session is asked about: taking a lane that a
// live session holds.
func pairDiscardRule(s Scope, c shell.Command) Decision {
	if !isAW(c) {
		return allow()
	}
	sub, rest := subcommand(c.Args[1:])
	if sub != "discard" || hasArg(rest, "--help", "-h") {
		return allow()
	}
	words, known := commandWords(c, sub)
	if !known {
		return unreadable("owner-only", "aw cannot determine which lane this discards", "write the lane's name", "another session's work in progress")
	}
	return discardRule(s, words)
}

func forcedDiscard(where string) Decision {
	return ask("owner-only", problem.Errorf("aw discard --force loses the lane's uncommitted work, which no archive keeps, so the human decides%s", where).WithFix("approve it if that work should go; without --force, aw discard archives every commit and refuses while anything is uncommitted").Protecting("uncommitted work, which cannot be brought back"))
}

// flagValue is a flag's value: the last one given, which is the one that counts.
func flagValue(args []string, name string) (value string) {
	args = ownFlags(args)
	for i, a := range args {
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			value = v
		} else if a == name && i+1 < len(args) {
			value = args[i+1]
		}
	}
	return value
}
