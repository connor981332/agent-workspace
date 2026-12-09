package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/forge"
	"github.com/connor981332/agent-workspace/internal/gitx/branches"
	gitrun "github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// OwnerRepos are the owner checkout's repositories: the workspace, then the projects it has.
func OwnerRepos(ws *workspace.Workspace, c *config.Config) []string {
	out := []string{ws.Owner}
	names := make([]string, 0, len(c.Projects))
	for name := range c.Projects {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if d := c.Projects[name].Directory; d != "." {
			out = append(out, filepath.Join(ws.Owner, d))
		}
	}
	return out
}

// NotLanes is a pathspec for a repository's own files: the lanes aw keeps in it are not its work,
// and a project need not ignore them.
var NotLanes = []string{".", ":(exclude).worktrees"}

func gitDirty(ctx context.Context, dir string) (bool, error) {
	out, err := gitrun.In(dir).Run(ctx, append([]string{"status", "--porcelain", "--"}, NotLanes...)...)
	return strings.TrimSpace(out) != "", err
}

const (
	tryKey      = "try"
	tryAsideKey = "try-aside"
)

// asideFile is one of aw's own uncommitted files, kept safe while the owner checkout tries a lane.
type asideFile struct {
	Dir     string `json:"dir"`
	Path    string `json:"path"`
	Tracked bool   `json:"tracked"`
}

// splitForTry sorts what is uncommitted in a repository into aw's own workspace files, which aw try
// can keep safe, and everything else, which is someone's work. target is the commit being tried: an
// untracked file it does not have stays where it is, so aw itself is still there to run --back.
func splitForTry(ctx context.Context, dir, target string, isRoot bool) (aside []asideFile, work []string, err error) {
	g := gitrun.In(dir)
	out, err := g.Run(ctx, append([]string{"status", "--porcelain=v1", "-uall", "-z", "--"}, NotLanes...)...)
	if err != nil {
		return nil, nil, err
	}
	tree, err := g.Run(ctx, "ls-tree", "-r", "-z", "--name-only", target)
	if err != nil {
		return nil, nil, err
	}
	inTarget := strings.Split(tree, "\x00")
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		code, path := e[:2], e[3:]
		if strings.ContainsAny(code, "RC") {
			i++ // a rename has its old name in the next field
		}
		switch {
		case isRoot && lanes.IsWorkspaceFile(path) && code == "??":
			if slices.Contains(inTarget, path) {
				aside = append(aside, asideFile{Dir: dir, Path: path})
			}
		case isRoot && lanes.IsWorkspaceFile(path) && (code == " M" || code == "M " || code == "MM"):
			aside = append(aside, asideFile{Dir: dir, Path: path, Tracked: true})
		default:
			work = append(work, path)
		}
	}
	return aside, work, nil
}

func (a asideFile) stored(store string) string {
	return filepath.Join(store, "try-aside", url.PathEscape(a.Dir), filepath.FromSlash(a.Path))
}

// setAside moves a file to the state directory, and leaves a tracked one as its commit has it.
func setAside(ctx context.Context, a asideFile, store string) error {
	to := a.stored(store)
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(a.Dir, filepath.FromSlash(a.Path)), to); err != nil {
		return err
	}
	if a.Tracked {
		_, err := gitrun.In(a.Dir).Run(ctx, "restore", "--source=HEAD", "--staged", "--worktree", "--", a.Path)
		return err
	}
	return nil
}

// restoreAside puts the files back. One already restored is skipped, so it can be run again.
func restoreAside(saved, store string) error {
	var files []asideFile
	if saved == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(saved), &files); err != nil {
		return err
	}
	for _, a := range files {
		from, to := a.stored(store), filepath.Join(a.Dir, filepath.FromSlash(a.Path))
		if _, err := os.Lstat(from); err != nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
	}
	return os.RemoveAll(filepath.Join(store, "try-aside"))
}

// changeOrder puts a change set's projects producer before consumer (R69). "" is the workspace
// repository, which goes last. A cycle is a configuration mistake.
func changeOrder(c *config.Config, changed []string) ([]string, error) {
	var out []string
	seen := map[string]int{}
	var visit func(string) error
	visit = func(name string) error {
		switch seen[name] {
		case 1:
			return problem.Errorf("projects depend on each other through %s, so no merge order exists", name).WithFix("fix depends_on in workspace.toml")
		case 2:
			return nil
		}
		seen[name] = 1
		if p := c.Projects[name]; p != nil {
			deps := slices.Sorted(slices.Values(p.DependsOn))
			for _, d := range deps {
				if slices.Contains(changed, d) {
					if err := visit(d); err != nil {
						return err
					}
				}
			}
		}
		seen[name] = 2
		out = append(out, name)
		return nil
	}
	sorted := slices.Sorted(slices.Values(changed))
	for _, name := range sorted {
		if name != "" {
			if err := visit(name); err != nil {
				return nil, err
			}
		}
	}
	if slices.Contains(changed, "") {
		out = append(out, "")
	}
	return out, nil
}

// OpenedChange is one merge request aw changeset opened.
type OpenedChange struct {
	Project string `json:"project"`
	Branch  string `json:"branch"`
	URL     string `json:"url"`
	Order   int    `json:"order"`
}

// MoveToLane commits the owner checkout's uncommitted work to a new branch in each repository that
// has some, puts the owner checkout back on its branch, claims a lane on the new branch and moves the
// pair session that asked there, or for the human, the one they granted. It returns the lane, its branch and how many sessions moved.
func (w *App) MoveToLane(ctx context.Context, purpose string) (*lanes.Claimed, string, int64, error) {
	name := lanes.Name(purpose)
	branch := w.Cfg.Lanes.BranchPrefix + name
	var moved []string
	for _, dir := range OwnerRepos(w.WS, w.Cfg) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			continue
		}
		dirty, err := gitDirty(ctx, dir)
		if err != nil {
			return nil, "", 0, err
		}
		if !dirty {
			continue
		}
		g := gitrun.In(dir)
		original, err := g.Run(ctx, "rev-parse", "--abbrev-ref", "HEAD")
		if err != nil {
			return nil, "", 0, err
		}
		original = strings.TrimSpace(original)
		if original == "HEAD" {
			return nil, "", 0, problem.Errorf("%s is on a detached HEAD", ui.Clean(dir)).WithFix("run aw try --back, or switch to a branch")
		}
		if err := commitToBranch(ctx, dir, original, branch, purpose); err != nil {
			if len(moved) > 0 {
				err = fmt.Errorf("%w; the work in %s is already on %s, and aw new --branch %s opens a lane on it", err, ui.Clean(strings.Join(moved, ", ")), branch, branch)
			}
			return nil, "", 0, fmt.Errorf("moving the work in %s: %w", ui.Clean(dir), err)
		}
		moved = append(moved, dir)
	}
	if len(moved) == 0 {
		return nil, "", 0, problem.New("the owner checkout has no uncommitted work to move", "aw new starts a lane for new work")
	}
	m := w.Lanes()
	c, err := m.Claim(ctx, lanes.ClaimRequest{Purpose: purpose, Branch: branch})
	if err != nil {
		return nil, "", 0, problem.Errorf("the work is committed on %s, but the lane could not be claimed: %w", branch, err).WithFix(fmt.Sprintf("run aw new with --branch %s", branch))
	}
	caller, known := w.callerSession()
	var movedSessions int64
	if err := w.Store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		if known && sessions.LivePair(caller, w.Cfg.User.PairByDefault()) {
			movedSessions, err = state.MoveSession(tx, caller.ID, c.Lane.Number, c.Lane.Generation) // its own work, not another's
		} else {
			movedSessions, err = state.MovePairSession(tx, c.Lane.Number, c.Lane.Generation)
		}
		return err
	}); err != nil {
		return nil, "", 0, err
	}
	return c, branch, movedSessions, nil
}

// commitToBranch commits a repository's uncommitted work to a new branch and goes back to the
// original one. When the work cannot be committed, the repository is put back on its branch with the
// work still uncommitted, and the new branch is removed.
func commitToBranch(ctx context.Context, dir, original, branch, message string) error {
	// Git refuses to add a pathspec that names an ignored directory, even to exclude it, so the lanes
	// are kept out by the ignore rule itself.
	if err := workspace.Exclude(dir, "/.worktrees/"); err != nil {
		return err
	}
	g := gitrun.In(dir)
	if _, err := g.Run(ctx, "switch", "-c", branch); err != nil {
		return err
	}
	for _, step := range [][]string{{"add", "-A"}, {"commit", "-m", message}} {
		if _, err := g.Run(ctx, step...); err != nil {
			undo := context.WithoutCancel(ctx)
			if _, back := g.Run(undo, "switch", original); back != nil {
				return problem.Errorf("%w; going back to %s failed too: %w", err, original, back).WithFix("the work is uncommitted, on " + branch + "; run git switch " + original + " there")
			}
			_, _ = g.Run(undo, "branch", "-d", branch) // it has no commit of its own
			return problem.Errorf("%w", err).WithFix("the work is still there, uncommitted, on " + original + "; fix that, then run aw move-to-lane again")
		}
	}
	if _, err := g.Run(ctx, "switch", original); err != nil {
		return problem.Errorf("%w", err).WithFix("the work is committed on " + branch + "; run git switch " + original + " there, then aw new --branch " + branch)
	}
	return nil
}

// Trying is what aw try recorded of the branches the owner checkout was on, or "" when it is not
// trying a lane.
func (w *App) Trying() string {
	saved, _ := w.Store.Meta(tryKey)
	return saved
}

// TryBack returns each repository to the branch aw try found it on, and puts aw's setup files back.
func (w *App) TryBack(ctx context.Context, saved string) error {
	places := map[string]string{}
	if err := json.Unmarshal([]byte(saved), &places); err != nil {
		return err
	}
	for dir, branch := range places {
		if _, err := gitrun.In(dir).Run(ctx, "switch", branch); err != nil {
			return problem.Errorf("returning %s to %s: %w", ui.Clean(dir), branch, err).WithFix("commit or stash what changed there, then run this again")
		}
	}
	asideSaved, _ := w.Store.Meta(tryAsideKey)
	if err := restoreAside(asideSaved, filepath.Dir(w.Store.Path())); err != nil {
		return problem.Errorf("putting aw's setup files back: %w", err).WithFix("run aw try --back again")
	}
	if err := w.Store.SetMeta(ctx, tryAsideKey, ""); err != nil {
		return err
	}
	if err := w.Store.SetMeta(ctx, tryKey, ""); err != nil {
		return err
	}
	return nil
}

// Try checks out the named lane's exact heads, detached, in the owner checkout, keeping aw's own
// uncommitted setup files safe. It returns the lane and how many files it set aside.
func (w *App) Try(ctx context.Context, name string) (state.Lane, int, error) {
	if err := lanes.CheckName(name); err != nil {
		return state.Lane{}, 0, err
	}
	l, err := state.LaneByName(w.Store.DB(), name)
	if err != nil {
		return state.Lane{}, 0, problem.Errorf("there is no lane named %s", name).WithFix("aw shows the lanes")
	}
	repos, err := state.LaneRepos(w.Store.DB(), l.Number)
	if err != nil {
		return state.Lane{}, 0, err
	}
	heads, places := map[string]string{}, map[string]string{}
	var aside []asideFile
	for _, r := range repos {
		dir := w.WS.Owner
		if r.Project != "" {
			p := w.Cfg.Projects[r.Project]
			if p == nil || p.Lanes == "shared" {
				continue
			}
			dir = filepath.Join(w.WS.Owner, p.Directory)
		}
		head, err := gitrun.In(r.Path).Run(ctx, "rev-parse", "HEAD")
		if err != nil {
			return state.Lane{}, 0, err
		}
		mine, work, err := splitForTry(ctx, dir, strings.TrimSpace(head), dir == w.WS.Owner)
		if err != nil {
			return state.Lane{}, 0, err
		}
		if len(work) > 0 {
			shown := work[:min(len(work), 5)]
			return state.Lane{}, 0, problem.Errorf("%s has uncommitted work (%s), so aw try would disturb it; nothing was changed", ui.Clean(dir), ui.Clean(strings.Join(shown, ", "))).WithFix("commit it, or move it out of the way, then try again")
		}
		aside = append(aside, mine...)
		branch, err := gitrun.In(dir).Run(ctx, "rev-parse", "--abbrev-ref", "HEAD")
		if err != nil {
			return state.Lane{}, 0, err
		}
		heads[dir], places[dir] = strings.TrimSpace(head), strings.TrimSpace(branch)
	}
	data, err := json.Marshal(places)
	if err != nil {
		return state.Lane{}, 0, err
	}
	asideData, err := json.Marshal(aside)
	if err != nil {
		return state.Lane{}, 0, err
	}
	// Recorded first, so that aw try --back can undo a try that stops partway.
	if err := w.Store.SetMeta(ctx, tryAsideKey, string(asideData)); err != nil {
		return state.Lane{}, 0, err
	}
	if err := w.Store.SetMeta(ctx, tryKey, string(data)); err != nil {
		return state.Lane{}, 0, err
	}
	for _, a := range aside {
		if err := setAside(ctx, a, filepath.Dir(w.Store.Path())); err != nil {
			return state.Lane{}, 0, problem.Errorf("keeping %s safe: %w", ui.Clean(a.Path), err).WithFix("run aw try --back")
		}
	}
	for dir, head := range heads {
		if _, err := gitrun.In(dir).Run(ctx, "switch", "--detach", head); err != nil {
			return state.Lane{}, 0, problem.Errorf("checking out %s in %s: %w", head, ui.Clean(dir), err).WithFix("run aw try --back")
		}
	}
	return l, len(aside), nil
}

// Changeset pushes each of lane n's branches that has commits, and opens a merge request for each,
// linked to the others and stating the merge order (R69).
func (w *App) Changeset(ctx context.Context, n int, title string) ([]OpenedChange, error) {
	work, err := w.Lanes().ChangedBranches(ctx, n)
	if err != nil {
		return nil, err
	}
	byProject := map[string][]state.LaneRepo{}
	var changed []string
	for _, r := range work {
		if byProject[r.Project] == nil {
			changed = append(changed, r.Project)
		}
		byProject[r.Project] = append(byProject[r.Project], r)
	}
	if len(changed) == 0 {
		return nil, problem.New("this lane has no commits to open a merge request for", "commit your work first")
	}
	projects, err := changeOrder(w.Cfg, changed)
	if err != nil {
		return nil, err
	}
	project := func(p string) string {
		if p == "" {
			return "workspace"
		}
		return p
	}
	var order []state.LaneRepo
	for _, p := range projects {
		order = append(order, byProject[p]...)
	}
	// A project with one change is named by itself, and one with several by the branch too.
	label := func(r state.LaneRepo) string {
		if len(byProject[r.Project]) > 1 {
			return project(r.Project) + " (" + r.RemoteBranch() + ")"
		}
		return project(r.Project)
	}
	plan := make([]string, len(order))
	for i, r := range order {
		plan[i] = fmt.Sprintf("%d. %s", i+1, label(r))
	}
	body := func(links []string) string {
		text := "Part of a change set. Merge in this order:\n\n" + strings.Join(plan, "\n")
		if len(links) > 0 {
			text += "\n\nThe change set:\n\n- " + strings.Join(links, "\n- ")
		}
		return text
	}
	type target struct {
		client *forge.Client
		id     forge.Identity
		repo   state.LaneRepo
	}
	targets := make([]target, len(order))
	for i, r := range order {
		raw, err := gitrun.In(r.Path).Line(ctx, "config", "--get", "remote.origin.url")
		if err != nil {
			return nil, fmt.Errorf("%s has no origin remote: %w", project(r.Project), err)
		}
		host, path, ok := forge.ParseRemote(raw)
		client := forge.For(w.Cfg.Workspace.Forge, host, time.Now().Add(time.Minute))
		if !ok || client == nil {
			return nil, problem.Errorf("%s's remote is not on a forge aw knows", project(r.Project)).WithFix("set [workspace] forge, or open the merge request by hand")
		}
		targets[i] = target{client, forge.Identity{Host: host, Project: path, Target: branches.BaseName(r)}, r}
	}
	var opened []OpenedChange
	var links []string
	for i, t := range targets {
		if _, err := gitrun.In(t.repo.Path).Run(ctx, "push", "-u", "origin", "refs/heads/"+t.repo.Branch+":refs/heads/"+t.repo.RemoteBranch()); err != nil {
			return nil, problem.Errorf("pushing %s: %w", label(order[i]), err).WithFix("what is already open stays open; fix this and open the rest by hand")
		}
		name := title
		if len(byProject[t.repo.Project]) > 1 {
			name += " (" + t.repo.RemoteBranch() + ")"
		}
		url, err := t.client.Open(ctx, t.id, t.repo.RemoteBranch(), name, body(nil))
		if err != nil {
			return nil, err
		}
		opened = append(opened, OpenedChange{Project: project(t.repo.Project), Branch: t.repo.RemoteBranch(), URL: url, Order: i + 1})
		links = append(links, fmt.Sprintf("%s: %s", label(order[i]), url))
	}
	// Linked once every URL is known.
	for i, t := range targets {
		if err := t.client.Describe(ctx, t.id, opened[i].URL, t.repo.RemoteBranch(), body(links)); err != nil {
			return nil, err
		}
	}
	return opened, nil
}
