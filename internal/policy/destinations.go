package policy

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/shell"
)

// destination is what a resolved write would change, inside the workspace: the owner's own files, a
// lane's worktrees, aw's state, or the repositories' shared Git metadata. Refusals name it, so a
// session is never told that another lane's file is "the owner checkout".
type destination struct {
	kind string // "owner", "lane", "state" or "git"
	lane string // the lane's directory name, such as "02", for kind "lane"
}

// destinationOf classifies a resolved path. ok is false outside the owner checkout's tree, which is
// not aw's concern for an unattached session. It reads only the path, never the disk.
func (s Scope) destinationOf(abs string) (destination, bool) {
	if !within(abs, s.Owner) {
		return destination{}, false
	}
	rel, err := filepath.Rel(s.Owner, abs)
	if err != nil {
		return destination{kind: "owner"}, true
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, p := range parts {
		switch p {
		case ".git":
			if i == 0 && len(parts) > 1 && parts[1] == "aw" {
				return destination{kind: "state"}, true
			}
			return destination{kind: "git"}, true
		case ".worktrees":
			if i+1 < len(parts) {
				return destination{kind: "lane", lane: parts[i+1]}, true
			}
			return destination{kind: "lane"}, true
		}
	}
	return destination{kind: "owner"}, true
}

// unattachedRefusal refuses an unattached session's write by what it would change, with the exits
// that actually reach it: attach or pair for the owner's files; aw's archive cleanup, the
// housekeeping grant or pair for another lane (attach cannot take an existing lane); aw's own
// commands or pair for its state and shared Git metadata.
func (s Scope) unattachedRefusal(what, given string, d destination) Decision {
	q := shell.Quote(given)
	switch d.kind {
	case "lane":
		lane := "a lane"
		if d.lane != "" {
			lane = "lane " + d.lane
		}
		fix := s.laneHint(d.lane)
		if s.PreviousLane != "" {
			// It may be the lane this session released, which attaching again takes back.
			fix = s.attachHint() + "; to clear ignored leftovers there instead, aw sweep --clean-ignored " + laneNumber(d.lane) + " archives them first"
		}
		return deny("attach", problem.Errorf("%s changes %s in %s, which this session does not hold", what, q, lane).WithFix(fix).Protecting(lane+"'s work"))
	case "state":
		return deny("attach", problem.Errorf("%s changes %s in aw's own state", what, q).WithFix("use aw's commands for it (aw doctor diagnoses; aw sweep, aw detach and aw archives act on it); for a direct change, "+s.pairHint()).Protecting("aw's state, which every session relies on"))
	case "git":
		return deny("attach", problem.Errorf("%s changes %s in the repositories' shared Git metadata", what, q).WithFix("use git or aw commands, which keep it consistent; for a direct change, "+s.pairHint()).Protecting("the Git metadata every lane shares"))
	}
	return deny("attach", problem.Errorf("%s changes %s, and this session is not attached to a lane: the owner checkout belongs to the human", what, q).WithFix(s.attachHint()).Protecting("the owner checkout, which belongs to the human"))
}

// laneNumber is a lane's directory name as aw's commands take it: "02" is lane 2.
func laneNumber(lane string) string {
	if n := strings.TrimLeft(lane, "0"); n != "" {
		return n
	}
	return "<lane>"
}

// laneHint is the way to clear a lane's leftovers without a raw delete, and the grant that covers
// it, then the broader grant for anything else there. It never offers attach, which only claims a
// new or pooled lane.
func (s Scope) laneHint(lane string) string {
	n := laneNumber(lane)
	hint := fmt.Sprintf("if these are that lane's undeclared ignored files, run aw sweep --clean-ignored %s, which archives them first, and the apply command it prints", n)
	if !s.Housekeeping && s.Session != "" {
		hint += "; the human can cover that and sweeping for this session with aw delegate --scope housekeeping --session " + shell.Quote(s.Session)
	}
	return hint + "; for any other change there, " + s.pairHint()
}

func (s Scope) pairHint() string {
	if s.Session == "" {
		return "the human can start a pair session with aw pair"
	}
	return "run bin/aw pair --session " + shell.Quote(s.Session) + ", which asks the human to make this a pair session"
}
