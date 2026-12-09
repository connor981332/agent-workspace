package harness

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/connor981332/agent-workspace/internal/policy"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/shell"
	"github.com/connor981332/agent-workspace/internal/state"
)

// place is a directory a session writes in, and where it is from the workspace root: a lane's
// worktree of web is at web, wherever it is on the disk.
type place struct{ dir, at string }

// besideNotes records the files an allowed call writes, and returns what a session in the owner
// checkout should know about them: that another session is writing there too, and that a lane has
// also changed the file (docs/spec/trust.md, "The owner checkout"). All of it is advice, so any
// failure says nothing.
func besideNotes(scope policy.Scope, p Payload, n pendingNotes) []string {
	if p.Session == "" || scope.NotSetUp || scope.Broken != "" || (scope.Role != policy.Pair && scope.Role != policy.Lane) {
		return nil
	}
	places := n.places
	if scope.Role == policy.Pair {
		places = []place{{shell.Resolve(scope.Owner), "."}}
	}
	var paths []string
	for _, abs := range policy.Written(scope, p.Call) {
		if rel := fromWorkspace(places, abs); rel != "" {
			paths = append(paths, rel)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	me := p.Harness + ":" + p.Session
	others, lanes, _ := state.RecordWrites(n.stateDir, me, n.lane, n.generation, paths)
	var notes []string
	for _, o := range others {
		if !runningSession(n.stateDir, o.Session) {
			continue
		}
		notes = append(notes, fmt.Sprintf("aw: another session (%s) is also changing files in this checkout, most recently %s. If your work overlaps with its, tell the human.", o.Session, shell.Quote(o.Path)))
		_ = state.RecordBesideHint(n.stateDir, me, o.Session) // best effort: told again next time
	}
	for _, l := range lanes {
		notes = append(notes, fmt.Sprintf("aw: lane %s has changed %s too, so the two versions will have to be merged; bin/aw recap %s shows its work.", l.Lane, shell.Quote(l.Path), shell.Quote(l.Lane)))
	}
	return notes
}

// fromWorkspace is a path from the workspace root, by the innermost place it is in, or "" when it is
// in none, or is Git's, aw's or another lane's.
func fromWorkspace(places []place, abs string) string {
	best, out := -1, ""
	for _, pl := range places {
		rel, err := filepath.Rel(pl.dir, abs)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || len(pl.dir) <= best {
			continue
		}
		best, out = len(pl.dir), filepath.ToSlash(filepath.Join(pl.at, rel))
	}
	parts := strings.Split(out, "/")
	if slices.Contains(parts, ".git") || slices.Contains(parts, ".worktrees") || strings.HasPrefix(out, ".aw/state/") {
		return ""
	}
	return out
}

func runningSession(stateDir, session string) bool {
	h, id, _ := strings.Cut(session, ":")
	s, err := state.Open(stateDir, state.ReadOnly)
	if err != nil {
		return false
	}
	defer s.Close()
	rec, err := state.SessionByHarnessID(s.DB(), h, id)
	return err == nil && sessions.Running(rec)
}
