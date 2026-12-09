package lanes

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connor981332/agent-workspace/internal/gitx/branches"
	"github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// A lane owns every branch it makes, not only the one aw gave it (docs/spec/lifecycle.md, "A lane's
// branches"). The ref hook records each as Git makes it, and renames are followed here.

// laneRepos are a lane's repositories with the branches it has in each now: a branch that was renamed
// is found under its new name. It only reads.
func (m *Manager) laneRepos(ctx context.Context, q state.Querier, n int) ([]state.LaneRepo, error) {
	repos, err := state.LaneRepos(q, n)
	if err != nil {
		return nil, err
	}
	for i := range repos {
		repos[i] = m.followRenames(ctx, repos[i])
	}
	return repos, nil
}

func (m *Manager) followRenames(ctx context.Context, r state.LaneRepo) state.LaneRepo {
	if r.Branch == "" {
		return r
	}
	git, ok := m.gitRefs(ctx, r)
	if !ok {
		return r
	}
	// Only a branch that is no longer there can have been renamed.
	missing := !git.Exists("refs/heads/" + r.Branch)
	for _, b := range r.Others {
		missing = missing || b.Gone || !git.Exists("refs/heads/"+b.Branch)
	}
	if !missing {
		return r
	}
	list, err := git.Git("for-each-ref", "--format=%(refname:lstrip=2)", "refs/heads/")
	if err != nil {
		return r
	}
	found := r
	found.Others = append([]state.LaneBranch(nil), r.Others...)
	for _, name := range strings.Fields(list) {
		if _, owned := r.On(name); owned {
			continue
		}
		if b, ok := git.Renamed(r, name); ok {
			found.Others = append(dropBranchRecord(found.Others, name), b)
		}
	}
	return found
}

func dropBranchRecord(all []state.LaneBranch, name string) []state.LaneBranch {
	out := all[:0]
	for _, b := range all {
		if b.Branch != name {
			out = append(out, b)
		}
	}
	return out
}

// gitRefs reads the refs of the repository a lane's worktree belongs to.
func (m *Manager) gitRefs(ctx context.Context, r state.LaneRepo) (branches.Repo, bool) {
	owner := filepath.Join(m.WS.Owner, m.relOf(r))
	common, err := workspace.GitCommonDir(owner)
	if err != nil {
		return branches.Repo{}, false
	}
	return branches.Repo{Common: common, Git: func(args ...string) (string, error) { return run.In(owner).Run(ctx, args...) }}, true
}

// branchesOf are the lane's branches in r that exist, aw's own first.
func (m *Manager) branchesOf(ctx context.Context, r state.LaneRepo) []state.LaneRepo {
	owned := r.Owned()
	git, ok := m.gitRefs(ctx, r)
	if !ok {
		return owned
	}
	var out []state.LaneRepo
	for _, b := range owned {
		if git.Exists("refs/heads/" + b.Branch) {
			out = append(out, b)
		}
	}
	return out
}

// currentBranch is r on the branch its worktree has checked out, or an error that says what is wrong
// and how to get back to one of the lane's own.
func currentBranch(ctx context.Context, r state.LaneRepo) (state.LaneRepo, error) {
	name, err := run.In(r.Path).Line(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return r, fmt.Errorf("%s is on a detached HEAD → check out the lane's branch %s", repoLabel(r), r.Branch)
	}
	on, ok := r.On(name)
	if !ok {
		return r, fmt.Errorf("%s is on %s, not the lane's branch %s → switch back to %s", repoLabel(r), name, r.Branch, r.Branch)
	}
	return on, nil
}

// branchLabel names a branch's repository, and the branch when it is not the one aw gave the lane.
func branchLabel(r state.LaneRepo, branch string) string {
	if branch == "" || branch == r.Branch {
		return repoLabel(r)
	}
	return repoLabel(r) + " (" + branch + ")"
}

// archiveName is what a branch's tip is archived under: the lane's name, and the branch for one the
// lane made, so that aw archives tells them apart.
func archiveName(lane string, r state.LaneRepo, branch string) string {
	if branch == "" || branch == r.Branch {
		return lane
	}
	return lane + "." + strings.Trim(notRefWord.ReplaceAllString(strings.ReplaceAll(branch, ".", "-"), "-"), "-")
}

// handoffHeads are one repository's heads as a handoff records them: its worktree's, and, when the lane
// has several branches there, every branch's.
func handoffHeads(heads map[string]string, key, branch, head string, others map[string]string) {
	heads[key] = head
	if len(others) == 0 {
		return
	}
	if branch != "" {
		heads[key+":"+branch] = head
	}
	for b, h := range others {
		heads[key+":"+b] = h
	}
}

// headsMoved reports whether a repository's heads changed since a handoff. With several branches,
// having another of them checked out is not a change.
func headsMoved(recorded, now map[string]string, key string) bool {
	of := func(heads map[string]string) map[string]string {
		out := map[string]string{}
		for k, h := range heads {
			if strings.HasPrefix(k, key+":") {
				out[k] = h
			}
		}
		return out
	}
	was, is := of(recorded), of(now)
	if len(was) == 0 && len(is) == 0 {
		return recorded[key] != now[key]
	}
	return !sameHeads(was, is)
}

// ChangedBranches are the lane's branches with commits since it started. In a repository with several,
// one built on another comes after it.
func (m *Manager) ChangedBranches(ctx context.Context, n int) ([]state.LaneRepo, error) {
	repos, err := m.laneRepos(ctx, m.Store.DB(), n)
	if err != nil {
		return nil, err
	}
	var out []state.LaneRepo
	for _, r := range repos {
		commits := map[string]int{}
		var changed []state.LaneRepo
		for _, b := range m.branchesOf(ctx, r) {
			count, err := run.In(r.Path).Line(ctx, "rev-list", "--count", r.BaseSHA+"..refs/heads/"+b.Branch)
			if err != nil {
				return nil, err
			}
			if commits[b.Branch], _ = strconv.Atoi(count); commits[b.Branch] > 0 {
				changed = append(changed, b)
			}
		}
		slices.SortStableFunc(changed, func(a, b state.LaneRepo) int { return commits[a.Branch] - commits[b.Branch] })
		out = append(out, changed...)
	}
	return out, nil
}
