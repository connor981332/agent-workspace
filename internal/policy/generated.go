package policy

import (
	"path/filepath"

	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/shell"
)

// generatedConfigRule decides aw config generated add --apply by the file it writes. The proposal
// alone is a read anyone may make. Applying edits the team's workspace.toml: a lane's own copy,
// which its merge request reviews; or, in a pair session, the owner checkout's, under the human's
// review. Neither housekeeping nor maintenance covers it: a one-off cleanup is not approval of a
// standing deletion policy. Team guards on the destination still apply.
func generatedConfigRule(s Scope, c shell.Command) Decision {
	if !isAW(c) {
		return allow()
	}
	sub, rest := subcommand(c.Args[1:])
	if sub != "config" {
		return allow()
	}
	if sub, rest = subcommand(rest); sub != "generated" {
		return allow()
	}
	if sub, rest = subcommand(rest); sub != "add" || !hasArg(rest, "--apply") || hasArg(rest, "--help", "-h") {
		return allow()
	}
	var target string
	switch {
	case s.Role == Lane && s.LaneRoot != "":
		target = filepath.Join(s.LaneRoot, "workspace.toml")
	case s.Role == Pair:
		target = filepath.Join(s.Owner, "workspace.toml")
	default:
		fix := "run it without --apply to show the human the diff; the human can apply it, or make this a pair session"
		if s.Session != "" {
			fix += " with aw pair --session " + s.Session
		}
		return deny("owner-only", problem.New("aw config generated add --apply changes the team's workspace.toml, which needs the human's review; housekeeping does not cover it", fix).Protecting("the team's configuration"))
	}
	return s.guardsOnPath(shell.Resolve(target))
}
