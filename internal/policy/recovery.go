package policy

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/shell"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// decideBroken decides a call while the workspace's configuration cannot be read. The way back out is
// open: aw's diagnostics, Git commands that only read what Git tracks, the session's own copy of the
// configuration, and, for a pair session acting for the human, switching branch and upgrading aw. What
// is refused whatever the configuration says still is. The rest goes to the human, because the rules
// that would decide it, such as the team's guards and its secrets, are in the file aw cannot read.
func decideBroken(s Scope, c Call, cwd shell.Dir) Decision {
	const protects = "every lane and the owner checkout, while the guards cannot read their configuration"
	rewrite := "fix workspace.toml with your file tools, which may read and edit it and .aw/; bin/aw config validate checks it, and bin/aw doctor, git status, git log, git diff, git switch and bin/aw upgrade work too"
	if s.Role == Lane {
		rewrite = "bin/aw doctor, bin/aw config validate, git status, git log and git diff still work; workspace.toml in the owner checkout, " + shell.Quote(s.Owner) + ", needs the fix, or bin/aw upgrade if it needs a newer aw, from the human or a session there"
	}
	question := ask("config", problem.Errorf("the workspace configuration is invalid, so guards cannot decide, and the human does: %s", s.Broken).WithFix("approve it if you can see that it is safe, or have workspace.toml fixed first").Protecting(protects))
	question.Rewrite = rewrite

	if c.Tool != Shell {
		if s.configFiles(s.Owner, c.Paths, cwd) {
			if s.Role == Lane && c.Tool == Write {
				return question // the owner's copy is the broken one, and a lane changes it only with the human
			}
			return allow()
		}
		if s.Role == Lane && s.configFiles(s.LaneRoot, c.Paths, cwd) {
			return allow()
		}
	} else if p, err := shell.Parse(c.Command, cwd, &shell.Env{Home: s.Home}); err == nil && len(p.Commands) > 0 &&
		!slices.ContainsFunc(p.Commands, func(cmd shell.Command) bool { return !recoveryCommand(s, cmd) }) {
		return allow()
	}
	if s.Role != Unattached { // whose refusals name aw attach, which needs the configuration
		s.Broken = ""
		if d := decide(s, c, cwd); d.Verdict == Deny {
			return d
		}
	}
	return question
}

// configFiles reports whether paths are all the workspace's own configuration under root, the owner
// checkout or a lane: workspace.toml and what is in .aw, but not aw's state.
func (s Scope) configFiles(root string, paths []string, cwd shell.Dir) bool {
	root = shell.Resolve(root)
	for _, p := range paths {
		abs, ok := absolute(p, cwd)
		if !ok || abs != filepath.Join(root, "workspace.toml") && !within(abs, filepath.Join(root, ".aw")) ||
			within(abs, filepath.Join(root, filepath.FromSlash(workspace.LocalStateDir))) {
			return false
		}
	}
	return len(paths) > 0
}

// recoveryCommand is one command of the way back out.
func recoveryCommand(s Scope, c shell.Command) bool {
	for _, r := range c.Redirs {
		if strings.Contains(r.Op, ">") && !isDup(r) && !harmless[r.Target.Text] {
			return false
		}
	}
	for _, a := range c.Args {
		if !a.Known {
			return false
		}
	}
	if len(c.Args) == 0 {
		return true
	}
	args := c.Args[1:]
	switch c.Name() {
	case "cd", "true", "pwd":
		return true
	case "aw":
		sub, rest := subcommand(args)
		switch sub {
		case "doctor", "version", "whoami", "changelog", "detach":
			return true
		case "delegate":
			return hasArg(rest, "--status", "--revoke") && !hasArg(rest, "--ttl")
		case "config":
			st, _ := subcommand(rest)
			return st == "validate" || st == "explain" || st == "get" || st == "reference"
		case "upgrade":
			return s.Role == Pair
		}
	case "git":
		_, sub, rest, unknown := gitGlobal(args)
		if unknown {
			return false
		}
		switch sub {
		case "status", "log", "show", "rev-parse", "fetch":
			return true
		case "diff":
			return !hasArg(rest, "--no-index") // an untracked file may be a secret
		case "branch":
			return isReadOnly(c)
		case "switch", "checkout":
			// Git itself refuses to switch over uncommitted changes, unless forced.
			return s.Role == Pair && !hasArg(rest, "--force", "--discard-changes", "--orphan", "--") &&
				!hasShortFlag(rest, 'f') && !slices.ContainsFunc(rest, func(w shell.Word) bool { return w.Text == "." })
		}
	}
	return false
}
