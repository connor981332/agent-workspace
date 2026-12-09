package lanes

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/connor981332/agent-workspace/internal/evidence"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// rootWork lists the files that exist only in a lane root no Git repository covers: those the lane
// added, and aw's copies of the workspace's files that the lane changed. In a workspace kept as
// plain files nothing else has them, so a lane with any is not clean. A file the owner checkout has
// too, with the same content, is not the lane's alone. It is nil when the root is a worktree, whose
// own status says what changed.
func (m *Manager) rootWork(n int, repos []state.LaneRepo) ([]string, error) {
	root := m.Root(n)
	if slices.ContainsFunc(repos, func(r state.LaneRepo) bool { return m.relOf(r) == "." }) {
		return nil, nil
	}
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return nil, nil
	}
	o := m.evidenceOptions(state.LaneRepo{Path: root})
	// Ours are exact paths here: a pattern without a slash would match a name at any depth.
	ours := make([]string, len(o.Ours))
	for i, p := range o.Ours {
		ours[i] = "/" + strings.Trim(p, "/")
	}
	copies := workspace.Materialized(root)
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if evidence.Declared(rel, ours, o.Generated) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			mine, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if theirs, err := os.Readlink(filepath.Join(m.WS.Owner, filepath.FromSlash(rel))); err != nil || theirs != mine {
				out = append(out, rel)
			}
			return nil
		}
		hash := workspace.HashFile(p)
		if hash == "" || hash != copies[rel] && hash != workspace.HashFile(filepath.Join(m.WS.Owner, filepath.FromSlash(rel))) {
			out = append(out, rel)
		}
		return nil
	})
	return out, err
}

// dropRootCopies removes, from a plain lane root going back to the pool, the workspace's files that
// are as aw copied them or as the owner checkout has them, so that the next lane gets current ones.
func (m *Manager) dropRootCopies(ctx context.Context, n int) {
	root := m.Root(n)
	if workspace.IsGitRepo(root) {
		return
	}
	for rel := range workspace.Materialized(root) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if h := workspace.HashFile(p); h != "" && h == workspace.HashFile(filepath.Join(m.WS.Owner, filepath.FromSlash(rel))) {
			os.Remove(p)
		}
	}
	removeMaterialized(ctx, root)
}

// rootWorkText says which files those are, briefly.
func rootWorkText(files []string) string {
	shown := files[:min(len(files), 3)]
	text := strings.Join(shown, ", ")
	if n := len(files) - len(shown); n > 0 {
		text += fmt.Sprintf(" and %d more", n)
	}
	return fmt.Sprintf("%d changed or added beside the projects (%s), which no Git repository has", len(files), text)
}

// clearPlainRoot makes way for a worktree where a pooled lane's root is a plain directory: the
// workspace became a Git repository after the lane was made. Git run there would act on the owner
// checkout instead. Files only the lane has are moved out of the way, never deleted.
func (m *Manager) clearPlainRoot(ctx context.Context, n int) error {
	root := m.Root(n)
	work, err := m.rootWork(n, nil)
	if err != nil {
		return err
	}
	if len(work) == 0 {
		return os.RemoveAll(root)
	}
	aside := filepath.Join(filepath.Dir(m.Store.Path()), "lane-roots", fmt.Sprintf("%s-%s", filepath.Base(root), time.Now().UTC().Format("20060102-150405")))
	if err := os.MkdirAll(filepath.Dir(aside), 0o700); err != nil {
		return err
	}
	m.say("keeping the files an earlier lane left beside the projects in %s", aside)
	return os.Rename(root, aside)
}
