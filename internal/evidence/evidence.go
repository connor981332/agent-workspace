// Package evidence decides whether a lane's work is proven merged (lifecycle.md, "Merge proof"): a
// repository's head is an ancestor of its base, or its commits are patch-equivalent to the base's
// in a history without merges, or merging it into the base would change nothing, or a forge
// reports exactly one merged change at exactly this head. Anything else, including anything that
// cannot be read, is not proof.
package evidence

import (
	"context"
	"errors"
	"fmt"
	"github.com/connor981332/agent-workspace/internal/workspace"
	"slices"
	"strings"

	"github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// Proof kinds.
const (
	Ancestor = "ancestor"         // the head is in the base
	Patch    = "patch-equivalent" // every commit's patch is in the base
	Content  = "content"          // merging the head into the base would change nothing
	Forge    = "forge"            // the forge reports this exact head merged
	// Gone is not a proof of a merge: the worktree and the branch were both already removed, by an
	// earlier removal of the lane that did not finish, so nothing of the lane is left to lose.
	Gone = "gone"
)

// Repo is what is known about one repository of a lane.
type Repo struct {
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	Head    string `json:"head"`
	BaseRef string `json:"base_ref"`
	Base    string `json:"base"`  // the base ref's commit now
	Clean   bool   `json:"clean"` // no tracked changes, no untracked files, no blocking ignored files
	Dirty   string `json:"dirty"` // why not clean
	// Ignored are the ignored files and directories that keep the lane, when those are what makes it
	// not clean.
	Ignored []string `json:"ignored,omitempty"`
	Proof   string   `json:"proof"`   // Ancestor, Patch, Forge, or ""
	Reason  string   `json:"reason"`  // why there is no proof
	Unknown bool     `json:"unknown"` // something could not be read: protect
	// Forge is what the forge said, when it was asked.
	Forge any `json:"forge,omitempty"`
	// ForgeChecked is when that answer was recorded (RFC 3339), when a report shows a recorded one.
	ForgeChecked string `json:"forge_checked,omitempty"`
	// NeedsForge says only the forge could prove it merged, and this report did not ask it now.
	NeedsForge bool `json:"needs_forge,omitempty"`
	// LastFetch is when a remote-tracking base was last updated (RFC 3339), when the repository is
	// not proven merged and that can be read: the proof is only as fresh as it.
	LastFetch string `json:"last_fetch,omitempty"`
	// Others are the lane's other branches in this repository, each proven or not by itself.
	Others []Repo `json:"other_branches,omitempty"`
}

// Tips are the repository's evidence for every branch: the worktree's, then the others'.
func (r Repo) Tips() []Repo { return append([]Repo{r}, r.Others...) }

// Options are what the caller knows about the lane.
type Options struct {
	// Allowed are ignored paths that never block: generated paths (pathspecs) and the links aw made.
	Generated []string
	Ours      []string
	// ExpectBranches are the lane's branches: the worktree must be on one of them.
	ExpectBranches []string
	// DetachedAt, when set, is the one commit a detached HEAD may be at: a repository that an
	// earlier recycle of the lane had already reset to its base before another one failed.
	DetachedAt string
}

// Check examines one worktree.
func Check(ctx context.Context, path, baseRef string, o Options) Repo {
	r := Repo{Path: path, BaseRef: baseRef}
	g := run.In(path)
	unknown := func(format string, args ...any) Repo {
		r.Unknown, r.Reason = true, fmt.Sprintf(format, args...)
		return r
	}

	branch, err := g.Line(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		head, herr := g.Line(ctx, "rev-parse", "--verify", "HEAD^{commit}")
		if o.DetachedAt == "" || herr != nil || head != o.DetachedAt {
			return unknown("the worktree is on a detached HEAD, not on its branch")
		}
		branch = "" // already reset by an earlier recycle; its proof and cleanliness still decide
	}
	r.Branch = branch
	if len(o.ExpectBranches) > 0 && !slices.Contains(o.ExpectBranches, branch) {
		return unknown("the worktree is on %s, not on the lane's branch %s", branch, o.ExpectBranches[0])
	}
	if r.Head, err = g.Line(ctx, "rev-parse", "--verify", "HEAD^{commit}"); err != nil {
		return unknown("its head cannot be read")
	}
	if r.Base, err = g.Line(ctx, "rev-parse", "--verify", baseRef+"^{commit}"); err != nil {
		return unknown("its base %s cannot be read", baseRef)
	}

	// Clean: no tracked changes, no untracked files, and no ignored files except generated ones and
	// the links aw made. Ignored files may be someone's work.
	status, err := g.Run(ctx, "status", "--porcelain=v1", "-uall")
	if err != nil {
		return unknown("git status failed: %v", err)
	}
	status = workspace.WithoutMaterialized(g.Dir, status)
	if status != "" {
		r.Dirty = summarize("changed or untracked", status)
	} else {
		kept, err := IgnoredBlockers(ctx, path, o)
		if err != nil {
			return unknown("listing ignored paths failed: %v", err)
		}
		if len(kept) > 0 {
			slices.Sort(kept) // listing a directory's files can name one twice
			kept = slices.Compact(kept)
			r.Ignored = kept
			r.Dirty = summarize(IgnoredKinds(kept)+map[bool]string{true: " that is", false: " that are"}[len(kept) == 1]+" not declared generated", strings.Join(kept, "\n"))
		}
	}
	r.Clean = r.Dirty == ""
	return prove(ctx, g, r, baseRef)
}

// IgnoredKinds names ignored entries for people: "2 ignored paths (directories)" is what Git listed,
// where "2 ignored files" would hide that each may hold many. Directories end in "/". The count
// itself is left to the caller.
func IgnoredKinds(entries []string) string {
	dirs := 0
	for _, e := range entries {
		if strings.HasSuffix(e, "/") {
			dirs++
		}
	}
	files := len(entries) - dirs
	noun := "ignored paths"
	if len(entries) == 1 {
		noun = "ignored path"
	}
	plural := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	switch {
	case files == 0 && dirs == 1:
		return noun + " (a directory)"
	case files == 0:
		return noun + " (directories)"
	case dirs == 0 && files == 1:
		return noun + " (a file)"
	case dirs == 0:
		return noun + " (files)"
	default:
		return noun + " (" + plural(dirs, "directory", "directories") + ", " + plural(files, "file", "files") + ")"
	}
}

// IgnoredBlockers is the shared discovery used by sweep and recoverable file cleanup. NUL-delimited
// Git output preserves unusual and non-UTF8 names; a collapsed ignored parent is expanded when it
// contains declarations, so generated output never hides undeclared material.
func IgnoredBlockers(ctx context.Context, path string, o Options) ([]string, error) {
	g := run.In(path)
	listed, err := g.Run(ctx, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return nil, err
	}
	// Some Git versions list an unignored parent alongside its ignored children. Only paths
	// that check-ignore confirms may be archived; this also removes overlapping phantom parents.
	if listed != "" {
		filtered, e := g.RunInput(ctx, []byte(listed), "check-ignore", "-z", "--stdin")
		var ge *run.Error
		if e != nil && !(errors.As(e, &ge) && ge.ExitCode() == 1) {
			return nil, e
		}
		listed = filtered
	}
	var kept []string
	for _, e := range strings.Split(listed, "\x00") {
		if e == "" || Declared(e, o.Generated, o.Ours) {
			continue
		}
		if strings.HasSuffix(e, "/") && declaresInside(e, o.Generated, o.Ours) {
			inside, err := g.Run(ctx, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--", e)
			if err != nil {
				return nil, err
			}
			for _, f := range strings.Split(inside, "\x00") {
				if f != "" && !Declared(f, o.Generated, o.Ours) {
					kept = append(kept, f)
				}
			}
		} else {
			kept = append(kept, e)
		}
	}
	slices.Sort(kept)
	return slices.Compact(kept), nil
}

// CheckRemoved examines a repository whose worktree an earlier removal of the lane already took
// away, so that a retry can finish what it started (#113). With no worktree there is no uncommitted
// work: what is left to protect is the branch, in the owner checkout at owner, and it is proven or
// not as Check proves a worktree's head. With the branch gone too, nothing is left.
func CheckRemoved(ctx context.Context, owner, path, branch, baseRef string) Repo {
	r := Repo{Path: path, Branch: branch, BaseRef: baseRef, Clean: true}
	g := run.In(owner)
	if branch == "" {
		r.Proof = Gone
		return r
	}
	head, err := g.Line(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		r.Proof = Gone
		return r
	}
	r.Head = head
	if r.Base, err = g.Line(ctx, "rev-parse", "--verify", baseRef+"^{commit}"); err != nil {
		r.Unknown, r.Reason = true, fmt.Sprintf("its base %s cannot be read", baseRef)
		return r
	}
	return prove(ctx, g, r, baseRef)
}

// prove works out whether r.Head is merged into r.Base, in the repository g.
func prove(ctx context.Context, g run.Git, r Repo, baseRef string) Repo {
	unknown := func(format string, args ...any) Repo {
		r.Unknown, r.Reason = true, fmt.Sprintf(format, args...)
		return r
	}
	switch ok, err := g.OK(ctx, "merge-base", "--is-ancestor", r.Head, r.Base); {
	case err != nil:
		return unknown("checking ancestry failed: %v", err)
	case ok:
		r.Proof = Ancestor
		return r
	}
	merges, err := g.Line(ctx, "rev-list", "--merges", r.Base+".."+r.Head)
	if err != nil {
		return unknown("listing the lane's commits failed: %v", err)
	}
	if merges != "" {
		r.Reason = "not proven merged: its head is not in " + baseRef + ", its history has merge commits, which patch equivalence cannot prove"
	} else {
		cherry, err := g.Run(ctx, "cherry", r.Base, r.Head)
		if err != nil {
			return unknown("comparing patches failed: %v", err)
		}
		var unmerged int
		for _, line := range strings.Split(strings.TrimSpace(cherry), "\n") {
			if strings.HasPrefix(line, "+") {
				unmerged++
			}
		}
		if unmerged == 0 {
			r.Proof = Patch
			return r
		}
		r.Reason = fmt.Sprintf("not proven merged: %d commit%s not in %s: its head is not there, no commit there has the same patch", unmerged, ui.Plural(unmerged), baseRef)
	}
	// A squash or rebase merge leaves neither the commits nor their patches in the base, but the
	// base then holds every change the lane made: merging the lane in would change nothing. This
	// proves that nothing would be lost, not who merged it, which is what recycling needs. A
	// conflict, or any difference, leaves the lane unproven.
	switch ok, why := sameAsBase(ctx, g, r.Base, r.Head); {
	case ok:
		r.Proof, r.Reason = Content, ""
	case why != "":
		r.Reason += ", and " + why
	}
	return r
}

// sameAsBase reports whether merging head into base would leave base's tree unchanged, and if not,
// why, in words for a reason.
func sameAsBase(ctx context.Context, g run.Git, base, head string) (bool, string) {
	out, err := g.Run(ctx, "merge-tree", "--write-tree", "--no-messages", base, head)
	merged, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	var ge *run.Error
	switch {
	case errors.As(err, &ge) && ge.ExitCode() == 1:
		return false, "merging it would conflict with the base"
	case errors.As(err, &ge) && (strings.Contains(ge.Stderr, "usage:") || strings.Contains(ge.Stderr, "unknown option")):
		return false, "this Git cannot compare content (Git 2.38 or later can)"
	case err != nil:
		return false, "comparing its content with the base failed"
	}
	tree, err := g.Line(ctx, "rev-parse", "--verify", base+"^{tree}")
	if err != nil {
		return false, ""
	}
	if merged == tree {
		return true, ""
	}
	changed, err := g.Run(ctx, "diff-tree", "-r", "--name-only", tree, merged)
	if err != nil {
		return false, "merging it would change the base"
	}
	n := len(strings.Fields(changed))
	return false, fmt.Sprintf("merging it would change %d file%s", n, ui.Plural(n))
}

// declaresInside reports whether a declared path could lie inside dir ("dir/"): one under it, or a
// pattern without a slash, which matches at any depth.
func declaresInside(dir string, lists ...[]string) bool {
	for _, list := range lists {
		for _, p := range list {
			p = strings.TrimPrefix(p, "/")
			if strings.HasPrefix(p, dir) || (strings.ContainsAny(p, "*?[") && !strings.Contains(strings.TrimSuffix(p, "/"), "/")) {
				return true
			}
		}
	}
	return false
}

// allowed reports whether an ignored entry (a file, or a directory as "dir/") is a declared
// generated path, one of aw's own links, or under one of them. A directory Git collapsed above a
// declared path is not allowed here: Check lists what it holds instead.
// Declared reports whether an ignored entry (a path, or a directory ending in /) is covered by one
// of the lists: the path itself or a directory above it, or a glob. As in .gitignore, ** spans any
// number of directories wherever it is, a pattern without a slash matches a name at any depth unless
// it starts with one, and
// a pattern that matches a directory covers everything in it. aw sweep, aw inspect, aw rehearse and
// aw doctor --projects (accepted_findings) all use it, so a path one counts as declared, all do.
func Declared(entry string, lists ...[]string) bool {
	e := strings.Trim(entry, "/")
	segs := strings.Split(e, "/")
	for _, list := range lists {
		for _, p := range list {
			anchored := strings.HasPrefix(p, "/")
			p = strings.Trim(p, "/")
			if p == "" {
				continue
			}
			if !anchored && !strings.Contains(p, "/") {
				p = "**/" + p // as in .gitignore: a pattern without a slash matches at any depth
			}
			ps := strings.Split(p, "/")
			// A pattern that matches a directory above the entry covers it too.
			for i := len(segs); i >= 1; i-- {
				if workspace.MatchSegments(ps, segs[:i]) {
					return true
				}
			}
		}
	}
	return false
}

func summarize(what, out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	shown := lines
	if len(shown) > 3 {
		shown = shown[:3]
	}
	for i, l := range shown {
		shown[i] = strings.TrimSpace(l)
	}
	more := ""
	if len(lines) > 3 {
		more = fmt.Sprintf(" and %d more", len(lines)-3)
	}
	return fmt.Sprintf("%d %s (%s%s)", len(lines), what, strings.Join(shown, ", "), more)
}
