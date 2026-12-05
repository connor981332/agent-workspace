package lanes

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/connor981332/agent-workspace/internal/evidence"
	"github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

func (m *Manager) archiveStateDir() string { return filepath.Dir(m.Store.Path()) }
func (m *Manager) archiveConfig(repos []state.LaneRepo) string {
	opts := map[string]evidence.Options{}
	for _, r := range repos {
		opts[r.Project] = m.evidenceOptions(r)
	}
	b, _ := json.Marshal(opts)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// fileCleanupLane is deliberately stricter than raw deletion: a known claimed generation,
// readable markers and repositories, and no live or uncertain holder. The final check runs in a
// write transaction, so cooperative holders cannot enter between validation and transfer. A
// preview passes held, which collects holders as reasons apply will refuse instead of failing:
// reading a held lane's leftovers is a diagnostic, and the placeholder is released separately.
func (m *Manager) fileCleanupLane(q state.Querier, n, generation int, held *[]string) (state.Lane, []state.LaneRepo, error) {
	l, err := state.LaneByNumber(q, n)
	if err != nil {
		return l, nil, err
	}
	if l.Generation != generation || l.State != state.LaneClaimed {
		return l, nil, problem.New("lane generation or state changed; no cleanup is safe", fmt.Sprintf("aw sweep %d --json shows what needs attention", n))
	}
	sessions, err := state.Sessions(q)
	if err != nil {
		return l, nil, err
	}
	for _, s := range sessions {
		if s.Holds(l) && held != nil {
			*held = append(*held, fmt.Sprintf("lane %02d is held by %s:%s; end that session, or release a stale hold with aw detach --session %s:%s --lane %d", n, s.Harness, s.HarnessSession, s.Harness, s.HarnessSession, n))
		} else if s.Holds(l) {
			return l, nil, problem.Errorf("lane %02d is held by %s:%s", n, s.Harness, s.HarnessSession).WithFix("end the live session; for a stale hold use aw detach --session " + s.Harness + ":" + s.HarnessSession + fmt.Sprintf(" --lane %d", n))
		}
	}
	root := m.Root(n)
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return l, nil, problem.New("the lane directory is unreadable or replaced", "aw doctor checks the lane marker and repositories")
	}
	aw, err := os.Lstat(filepath.Join(root, ".aw"))
	if err != nil || !aw.IsDir() || aw.Mode()&os.ModeSymlink != 0 {
		return l, nil, problem.New("the lane marker directory is unreadable or replaced", "aw doctor checks the lane marker")
	}
	b, err := os.ReadFile(filepath.Join(root, ".aw", "owner"))
	if err != nil || strings.TrimSpace(string(b)) != m.WS.Owner {
		return l, nil, problem.New("the lane marker does not name this workspace", "aw doctor checks the lane marker")
	}
	repos, err := state.LaneRepos(q, n)
	if err != nil || len(repos) == 0 {
		return l, nil, problem.New("the lane repositories cannot be read", "aw doctor checks the state")
	}
	for _, r := range repos {
		expected := root
		if r.Project != "" {
			p := m.Cfg.Projects[r.Project]
			if p == nil {
				return l, nil, fmt.Errorf("recorded project no longer exists")
			}
			if p.Directory != "." {
				expected = filepath.Join(m.WS.Owner, p.Directory, ".worktrees", Dir(n, m.Cfg.Lanes.Max))
			}
		}
		if filepath.Clean(r.Path) != filepath.Clean(expected) {
			return l, nil, fmt.Errorf("recorded repository is outside its lane")
		}
		info, err := os.Lstat(r.Path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return l, nil, fmt.Errorf("repository directory was replaced")
		}
	}
	return l, repos, nil
}

func (m *Manager) checkCleanupRepos(ctx context.Context, repos []state.LaneRepo) error {
	for _, r := range repos {
		owner := filepath.Join(m.WS.Owner, m.relOf(r))
		locked, err := worktreeLocked(ctx, owner, r.Path)
		if err != nil || locked {
			return problem.New("a repository is locked or its lock cannot be read", "aw doctor identifies the lock; inspect it before retrying")
		}
		branch, err := run.In(r.Path).Line(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
		if err != nil || branch != r.Branch || r.Branch == "" {
			return problem.New("a worktree is not on its recorded lane branch", "aw doctor checks the repository")
		}
		status, err := run.In(r.Path).Run(ctx, "status", "--porcelain=v1", "-uall")
		if err != nil {
			return err
		}
		if workspace.WithoutMaterialized(r.Path, status) != "" {
			return problem.Errorf("%s has tracked or untracked changes", repoLabel(r)).WithFix("commit or review those changes before archiving ignored blockers")
		}
	}
	return nil
}

// PreviewIgnored records exact selected ignored blockers and their recursive inventories. It
// grants no authority; apply must still pass the hook and every generation/holder/content check.
func (m *Manager) PreviewIgnored(ctx context.Context, l state.Lane, project string, paths []string) (state.FileArchive, error) {
	a := state.FileArchive{Version: 1, Workspace: m.WS.Owner, Lane: l.Number, Generation: l.Generation, Created: state.Now()}
	unlock, err := m.useLock(ctx, l.Number)
	if err != nil {
		return a, err
	}
	defer unlock()
	_, repos, err := m.fileCleanupLane(m.Store.DB(), l.Number, l.Generation, &a.Blocked)
	if err != nil {
		return a, err
	}
	if err := m.checkCleanupRepos(ctx, repos); err != nil {
		a.Blocked = append(a.Blocked, err.Error())
	}
	for _, p := range paths {
		if !state.SafeArchivePath(strings.TrimSuffix(p, "/")) || strings.ContainsAny(p, "*?[]") {
			return a, problem.New("path selections must be literal relative paths without wildcards or escapes", "use --project NAME --path cypress/screenshots")
		}
	}
	foundProject := project == ""
	matched := map[string]bool{}
	for _, r := range repos {
		if project != "" && r.Project != project {
			continue
		}
		foundProject = true
		opts := m.evidenceOptions(r)
		blockers, err := evidence.IgnoredBlockers(ctx, r.Path, opts)
		if err != nil {
			return a, err
		}
		selected := blockers
		if len(paths) > 0 {
			selected = nil
			for _, want := range paths {
				want = strings.TrimSuffix(want, "/")
				for _, b := range blockers {
					root := strings.TrimSuffix(b, "/")
					if want == root || strings.HasSuffix(b, "/") && strings.HasPrefix(want, root+"/") {
						selected = append(selected, want)
						break
					}
				}
			}
		}
		slices.Sort(selected)
		selected = slices.Compact(selected)
		var roots []string
		for _, p := range selected {
			p = strings.TrimSuffix(p, "/")
			matched[p] = true
			if len(roots) > 0 && strings.HasPrefix(p, roots[len(roots)-1]+"/") {
				continue
			}
			roots = append(roots, p)
		}
		for _, p := range roots {
			p = strings.TrimSuffix(p, "/")
			matched[p] = true
			if !state.SafeArchivePath(p) {
				return a, fmt.Errorf("ignored path %q is protected", p)
			}
			if err := safeParents(r.Path, p); err != nil {
				return a, err
			}
			protect := func(rel string) error {
				full := filepath.ToSlash(filepath.Join(p, rel))
				if evidence.Declared(full, opts.Generated, opts.Ours) {
					return fmt.Errorf("%q contains declared generated, secret, local-file or aw-created material", full)
				}
				return nil
			}
			nodes, err := inventory(ctx, filepath.Join(r.Path, p), protect)
			if err != nil {
				return a, err
			}
			parents, err := parentInventory(r.Path, p)
			if err != nil {
				return a, err
			}
			entry := state.FileArchiveEntry{Parents: parents, Project: r.Project, Repo: r.Path, Path: []byte(p), Display: strconv.Quote(p), Nodes: nodes, Stage: "preview"}
			for _, n := range nodes {
				if os.FileMode(n.Mode).IsRegular() {
					entry.Files++
					entry.Bytes += n.Size
				}
			}
			a.Entries = append(a.Entries, entry)
		}
	}
	if !foundProject {
		return a, fmt.Errorf("project %q has no recorded worktree in this lane", project)
	}
	for _, p := range paths {
		if !matched[strings.TrimSuffix(p, "/")] {
			return a, problem.Errorf("%q is not an undeclared ignored blocker", p).WithFix(fmt.Sprintf("aw sweep --clean-ignored %d previews the available paths", l.Number))
		}
	}
	if len(a.Entries) == 0 {
		return a, problem.New("there are no selected undeclared ignored blockers", "aw sweep shows the other reasons this lane is kept")
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return a, err
	}
	a.ID = hex.EncodeToString(b)
	a.Heads = map[string]string{}
	for _, r := range repos {
		head, e := run.In(r.Path).Line(ctx, "rev-parse", "--verify", "HEAD")
		if e != nil {
			return a, e
		}
		a.Heads[r.Project] = head
	}
	a.Repos = repos
	a.Config = m.archiveConfig(repos)
	a.Apply = fmt.Sprintf("aw sweep --clean-ignored %d --apply --check %s", l.Number, a.ID)
	a.Restore = "aw archives --files --restore " + a.ID
	if err := state.CreateFileArchive(m.archiveStateDir(), a); err != nil {
		return a, err
	}
	return a, nil
}

func safeParents(repo, p string) error {
	if !state.SafeArchivePath(p) {
		return fmt.Errorf("invalid cleanup path")
	}
	current := repo
	parts := strings.Split(filepath.Dir(p), string(filepath.Separator))
	if filepath.Dir(p) == "." {
		parts = nil
	}
	for _, s := range append([]string{""}, parts...) {
		current = filepath.Join(current, s)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("cleanup parent is not a real directory: %q", current)
		}
	}
	return nil
}

func (m *Manager) validateFileArchive(ctx context.Context, a state.FileArchive, git bool) error {
	if a.Workspace != m.WS.Owner {
		return fmt.Errorf("file archive belongs to another workspace")
	}
	if _, err := state.FileArchiveTargets(a, ""); err != nil {
		return err
	}
	_, repos, err := m.fileCleanupLane(m.Store.DB(), a.Lane, a.Generation, nil)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(repos, a.Repos) || m.archiveConfig(repos) != a.Config {
		return problem.New("repositories or declarations changed since preview", "preview the cleanup again")
	}
	if git {
		if err := m.checkCleanupRepos(ctx, repos); err != nil {
			return err
		}
		return checkArchiveHeads(ctx, a)
	}
	return nil
}

// ApplyIgnored keeps a verified, durable archive before any cross-filesystem removal. Same-device
// renames transfer the only copy atomically. Every transition is retryable with the same check ID.
func (m *Manager) ApplyIgnored(ctx context.Context, id string, n int) (a state.FileArchive, err error) {
	a, err = state.ReadFileArchive(m.archiveStateDir(), id)
	if err != nil {
		return a, err
	}
	if n != a.Lane {
		return a, fmt.Errorf("manifest names another lane")
	}
	if a.Complete {
		return a, nil // already applied; its lane may since have been recycled
	}
	unlock, err := m.useLock(ctx, n)
	if err != nil {
		return a, err
	}
	defer unlock()
	if err = m.validateFileArchive(ctx, a, true); err != nil {
		return a, err
	}
	if a.Complete {
		return a, nil
	}
	dir, _ := state.FileArchiveDir(m.archiveStateDir(), id)
	payload := filepath.Join(dir, "data")
	if err = os.MkdirAll(payload, 0o700); err != nil {
		return a, err
	}
	if info, e := os.Lstat(payload); e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return a, fmt.Errorf("archive payload directory was replaced")
	}
	if err = m.Store.Write(ctx, func(tx *sql.Tx) error { var e error; a.Journal, e = state.BeginFileArchiveJournal(tx, a); return e }); err != nil {
		return a, err
	}
	if err = state.WriteFileArchive(m.archiveStateDir(), a); err != nil {
		return a, err
	}
	defer func() {
		status := state.JournalDone
		if err != nil {
			status = state.JournalFailed
			a.Error = err.Error()
		} else {
			a.Error = ""
			a.Complete = true
		}
		if e := state.WriteFileArchive(m.archiveStateDir(), a); e != nil {
			err = errors.Join(err, e)
			status = state.JournalFailed
		}
		if e := m.Store.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
			if status == state.JournalDone {
				if e := state.SupersedeFileArchiveJournals(tx, a.Lane, a.ID); e != nil {
					return e
				}
			}
			return state.EndJournal(tx, a.Journal, status, a.Error)
		}); e != nil {
			err = errors.Join(err, e)
		}
	}()
	for i := range a.Entries {
		e := &a.Entries[i]
		src := filepath.Join(e.Repo, string(e.Path))
		dst := filepath.Join(payload, strconv.Itoa(i))
		m.say("archiving %s: %d files, %d bytes", e.Display, e.Files, e.Bytes)
		if err = checkParents(e.Repo, string(e.Path), e.Parents); err != nil {
			return a, err
		}
		// A crash after rename is recognizable without guessing: the source is absent and the complete
		// archive matches every inventoried byte and mode.
		archived, ae := inventory(ctx, dst, nil)
		if ae == nil {
			if !sameInventory(e.Nodes, archived, false) {
				if _, se := os.Lstat(src); !os.IsNotExist(se) || e.Stage != "preview" {
					return a, fmt.Errorf("archive verification failed; both locations retained")
				}
				adoptInventory(e, archived) // an atomic rename moved the only copy; keep what it holds
			}
			if err = syncInventory(dst, archived); err != nil {
				return a, err
			}
			if e.Stage == "preview" || e.Stage == "copying" {
				if _, se := os.Lstat(src); os.IsNotExist(se) {
					e.Stage = "archived"
				} else if e.Stage == "copying" {
					e.Stage = "verified"
				} else {
					return a, fmt.Errorf("both source and unexpected archive exist; nothing removed")
				}
			}
		} else if !os.IsNotExist(ae) {
			return a, ae
		}
		if e.Stage == "archived" {
			if ae != nil {
				return a, fmt.Errorf("completed archive payload is missing; inspect aw archives --files")
			}
			continue
		}
		if ae != nil {
			now, er := inventory(ctx, src, nil)
			if er != nil {
				return a, er
			}
			if !sameInventory(e.Nodes, now, true) {
				return a, problem.New("selected paths changed since preview", "preview the cleanup again; the originals were retained")
			}
			// The lane lock serializes aw's own filesystem mutations. Git state is rechecked just
			// before the transaction, since holding it cannot stop Git; the transaction closes the
			// final new-holder race, and stays short for the hooks that would wait on it.
			if err = m.recheckBeforeTransfer(ctx, a); err != nil {
				return a, err
			}
			moved := false
			err = m.Store.Write(ctx, func(tx *sql.Tx) error {
				if _, _, er := m.fileCleanupLane(tx, a.Lane, a.Generation, nil); er != nil {
					return er
				}
				if er := checkParents(e.Repo, string(e.Path), e.Parents); er != nil {
					return er
				}
				again, er := inventory(ctx, src, nil)
				if er != nil {
					return er
				}
				if !sameInventory(e.Nodes, again, true) {
					return fmt.Errorf("selected path changed before transfer")
				}
				if er = m.moveArchive(src, dst); errors.Is(er, syscall.EXDEV) {
					return nil
				} else if er != nil {
					return er
				}
				moved = true
				if er = state.SyncDir(filepath.Dir(src)); er != nil {
					return er
				}
				return state.SyncDir(payload)
			})
			if err != nil {
				return a, err
			}
			if moved {
				verified, er := inventory(ctx, dst, nil)
				if er != nil {
					return a, er
				}
				if !sameInventory(e.Nodes, verified, false) {
					// A writer slipped in between the last check and the atomic rename. The rename
					// moved the only copy intact, so record what was actually archived.
					m.say("%s changed during transfer; archived as found", e.Display)
					adoptInventory(e, verified)
				}
				if err = syncInventory(dst, verified); err != nil {
					return a, err
				}
				e.Stage = "archived"
				if err = state.WriteFileArchive(m.archiveStateDir(), a); err != nil {
					return a, err
				}
				continue
			}
			e.Stage = "copying"
			if err = state.WriteFileArchive(m.archiveStateDir(), a); err != nil {
				return a, err
			}
			part := dst + ".partial"
			if err = os.RemoveAll(part); err != nil {
				return a, err
			}
			if err = m.copyArchive(ctx, src, part, e.Nodes); err != nil {
				return a, err
			}
			copied, er := inventory(ctx, part, nil)
			if er != nil {
				return a, er
			}
			if !sameInventory(e.Nodes, copied, false) {
				return a, fmt.Errorf("copy verification failed; originals retained")
			}
			if err = os.Rename(part, dst); err != nil {
				return a, err
			}
			if err = state.SyncDir(payload); err != nil {
				return a, err
			}
			e.Stage = "verified"
			if err = state.WriteFileArchive(m.archiveStateDir(), a); err != nil {
				return a, err
			}
		}
		if e.Stage != "verified" && e.Stage != "removing" {
			return a, fmt.Errorf("invalid cleanup stage; copies retained")
		}
		e.Stage = "removing"
		if err = state.WriteFileArchive(m.archiveStateDir(), a); err != nil {
			return a, err
		}
		if err = m.recheckBeforeTransfer(ctx, a); err != nil {
			return a, err
		}
		err = m.Store.Write(ctx, func(tx *sql.Tx) error {
			if _, _, er := m.fileCleanupLane(tx, a.Lane, a.Generation, nil); er != nil {
				return er
			}
			if er := checkParents(e.Repo, string(e.Path), e.Parents); er != nil {
				return er
			}
			return removeInventoried(ctx, src, e.Nodes)
		})
		if err != nil {
			return a, err
		}
		e.Stage = "archived"
		if err = state.WriteFileArchive(m.archiveStateDir(), a); err != nil {
			return a, err
		}
	}
	return a, nil
}

func (m *Manager) recheckBeforeTransfer(ctx context.Context, a state.FileArchive) error {
	if err := checkArchiveHeads(ctx, a); err != nil {
		return err
	}
	return m.checkCleanupRepos(ctx, a.Repos)
}

func checkArchiveHeads(ctx context.Context, a state.FileArchive) error {
	for _, r := range a.Repos {
		head, err := run.In(r.Path).Line(ctx, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return err
		}
		if head != a.Heads[r.Project] {
			return problem.New("repository head changed since preview", "preview the cleanup again")
		}
	}
	return nil
}
func parentInventory(repo, p string) ([]state.FileNode, error) {
	if err := safeParents(repo, p); err != nil {
		return nil, err
	}
	var out []state.FileNode
	rel := ""
	parts := strings.Split(filepath.Dir(p), string(filepath.Separator))
	if filepath.Dir(p) == "." {
		parts = nil
	}
	for _, part := range append([]string{""}, parts...) {
		rel = filepath.Join(rel, part)
		if rel == "." {
			rel = ""
		}
		info, err := os.Lstat(filepath.Join(repo, rel))
		if err != nil {
			return nil, err
		}
		st := info.Sys().(*syscall.Stat_t)
		out = append(out, state.FileNode{Name: []byte(rel), Mode: uint32(info.Mode()), Device: uint64(st.Dev), Inode: st.Ino})
	}
	return out, nil
}
func checkParents(repo, p string, want []state.FileNode) error {
	now, err := parentInventory(repo, p)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(now, want) {
		return problem.New("a cleanup parent directory changed since preview", "preview the cleanup again")
	}
	return nil
}

func adoptInventory(e *state.FileArchiveEntry, nodes []state.FileNode) {
	e.Nodes, e.Files, e.Bytes = nodes, 0, 0
	for _, n := range nodes {
		if os.FileMode(n.Mode).IsRegular() {
			e.Files++
			e.Bytes += n.Size
		}
	}
}

func (m *Manager) moveArchive(from, to string) error {
	if m.archiveRename != nil {
		return m.archiveRename(from, to)
	}
	return os.Rename(from, to)
}
func (m *Manager) copyArchive(ctx context.Context, from, to string, nodes []state.FileNode) error {
	if m.archiveCopy != nil {
		return m.archiveCopy(ctx, from, to, nodes)
	}
	return copyInventory(ctx, from, to, nodes)
}
