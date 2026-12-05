package policy

import (
	"path/filepath"
	"strings"

	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/shell"
)

func GuardTargets(s Scope, paths []string) Decision {
	s.Owner = shell.Resolve(s.Owner)
	first := allow()
	for _, p := range paths {
		// The destination is the entry itself: a symlink is removed or recreated, never written
		// through, so only its parent directories are resolved.
		p = entryPath(p)
		d := s.guardsOnPath(p)
		if d.Verdict == Allow && s.safeguard("secrets") && s.isSecret(p) {
			d = ask("secrets", problem.New("restoring these files writes a configured secret", "approve this only if the human asked for this destination").Protecting("the workspace's secrets"))
		}
		if d.Verdict == Deny {
			return d
		}
		if d.Verdict == Ask && first.Verdict == Allow {
			first = d
		}
	}
	return first
}

func archiveCommand(s Scope, c shell.Command) (Decision, bool) {
	if !isAW(c) {
		return allow(), false
	}
	sub, rest := subcommand(c.Args[1:])
	words := wordTexts(rest)
	isClean := sub == "sweep" && hasArg(rest, "--clean-ignored") && hasArg(rest, "--apply")
	isRestore := sub == "archives" && hasArg(rest, "--files") && hasArg(rest, "--restore")
	if !isClean && !isRestore {
		return allow(), false
	}
	id, flag := "", "--check"
	if isRestore {
		flag = "--restore"
	}
	to := ""
	for i, a := range words {
		if strings.HasPrefix(a, flag+"=") {
			id = strings.TrimPrefix(a, flag+"=")
		} else if a == flag && i+1 < len(words) {
			id = words[i+1]
		}
		if strings.HasPrefix(a, "--to=") {
			to = strings.TrimPrefix(a, "--to=")
		} else if a == "--to" && i+1 < len(words) {
			to = words[i+1]
		}
	}
	if len(s.Guards) == 0 && !s.safeguard("secrets") && (!isRestore || to == "") {
		return allow(), true // no path protection could match; the command validates the manifest itself
	}
	if s.ArchiveTargets == nil {
		return deny("archive", problem.New("cleanup manifest cannot be read", "run aw sweep --clean-ignored <lane> to preview a fresh selection")), true
	}
	if id == "" {
		return deny("archive", problem.New("cleanup manifest is missing, invalid or belongs to another workspace", "run aw sweep --clean-ignored <lane> to preview a fresh selection")), true
	}
	if to != "" {
		var ok bool
		to, ok = absolute(to, c.Dir)
		if !ok {
			return deny("archive", problem.New("restore destination cannot be resolved", "write an absolute --to directory")), true
		}
	}
	paths, err := s.ArchiveTargets(id, to)
	if err != nil {
		return deny("archive", problem.New("cleanup manifest has an escaping destination", "preview the cleanup again")), true
	}
	if isRestore && to != "" {
		for _, p := range paths {
			p = entryPath(p)
			if d := s.unattachedWrite(p); d.Verdict != Allow {
				return d, true
			}
			if d := s.boundary(p, p); d.Verdict != Allow {
				return d, true
			}
		}
	}
	return GuardTargets(s, paths), true
}

func entryPath(p string) string {
	p = filepath.Clean(p)
	return filepath.Join(shell.Resolve(filepath.Dir(p)), filepath.Base(p))
}

func archiveTargetsRule(s Scope, c shell.Command) Decision { d, _ := archiveCommand(s, c); return d }
