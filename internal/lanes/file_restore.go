package lanes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/state"
)

func (m *Manager) FileArchives() ([]state.FileArchive, error) {
	base := filepath.Join(m.archiveStateDir(), "file-archives")
	dirs, err := os.ReadDir(base)
	if os.IsNotExist(err) {
		return []state.FileArchive{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []state.FileArchive
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		a, err := state.ReadFileArchive(m.archiveStateDir(), d.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// RestoreFiles copies from the retained archive. Every collision is checked before any copy; the
// archive is never consumed, so a failed or partial restore cannot destroy the only good copy.
// Each entry is copied beside its destination under a private name, verified, then renamed into
// place, so a retry finds either nothing, its own partial copy (replaced), or the finished entry.
// Entries whose originals were never removed (preview or copying) have nothing to restore.
func (m *Manager) RestoreFiles(ctx context.Context, id, to string) (state.FileArchive, error) {
	a, err := state.ReadFileArchive(m.archiveStateDir(), id)
	if err != nil {
		return a, err
	}
	if a.Workspace != m.WS.Owner {
		return a, fmt.Errorf("archive belongs to another workspace")
	}
	if to == "" {
		unlock, err := m.useLock(ctx, a.Lane)
		if err != nil {
			return a, err
		}
		defer unlock()
		if err = m.validateFileArchive(ctx, a, true); err != nil {
			return a, problem.Errorf("original lane is not safely restorable: %w", err).WithFix("recover the retained bytes with aw archives --files --restore " + id + " --to <directory>")
		}
	} else if to, err = filepath.Abs(to); err != nil {
		return a, err
	}
	if _, err := state.FileArchiveTargets(a, to); err != nil {
		return a, err
	}
	dir, _ := state.FileArchiveDir(m.archiveStateDir(), id)
	type job struct {
		entry     int
		root, dst string
		modes     map[string]os.FileMode
	}
	var jobs []job
	ready := 0
	for i, e := range a.Entries {
		if !payloadReady(e.Stage) {
			continue // its originals were never removed
		}
		ready++
		nodes, err := inventory(ctx, filepath.Join(dir, "data", strconv.Itoa(i)), nil)
		if err != nil {
			return a, err
		}
		if !sameInventory(e.Nodes, nodes, false) {
			return a, fmt.Errorf("archive bytes or modes changed; archive retained")
		}
		j := job{entry: i, root: e.Repo, dst: filepath.Join(e.Repo, string(e.Path)), modes: map[string]os.FileMode{}}
		if to != "" {
			project := e.Project
			if project == "" {
				project = "workspace"
			}
			j.root, j.dst = to, filepath.Join(to, project, string(e.Path))
		} else {
			for _, p := range e.Parents {
				j.modes[filepath.Join(e.Repo, string(p.Name))] = preservedMode(os.FileMode(p.Mode))
			}
		}
		if err := restoreParents(j.root, filepath.Dir(j.dst), nil); err != nil {
			return a, err
		}
		if done, err := restoredAlready(ctx, j.dst, e.Nodes); err != nil {
			return a, err
		} else if done {
			continue
		}
		jobs = append(jobs, j)
	}
	if ready == 0 {
		return a, problem.New("nothing was archived: the cleanup never removed these originals", "aw archives --files shows its state; "+a.Apply+" finishes it")
	}
	for _, j := range jobs {
		e := a.Entries[j.entry]
		if err := restoreParents(j.root, filepath.Dir(j.dst), j.modes); err != nil {
			return a, err
		}
		part := filepath.Join(filepath.Dir(j.dst), fmt.Sprintf(".aw-restore-%s-%d", id, j.entry))
		if err := os.RemoveAll(part); err != nil { // only ever an earlier attempt's own copy
			return a, err
		}
		m.say("restoring %s (%d files)", e.Display, e.Files)
		if err := copyInventory(ctx, filepath.Join(dir, "data", strconv.Itoa(j.entry)), part, e.Nodes); err != nil {
			return a, errors.Join(err, os.RemoveAll(part))
		}
		if copied, err := inventory(ctx, part, nil); err != nil || !sameInventory(e.Nodes, copied, false) {
			return a, errors.Join(fmt.Errorf("restored copy did not verify; archive retained"), err, os.RemoveAll(part))
		}
		place := func(q state.Querier) error {
			if to == "" {
				if _, _, err := m.fileCleanupLane(q, a.Lane, a.Generation, nil); err != nil {
					return err
				}
			}
			if _, err := os.Lstat(j.dst); !os.IsNotExist(err) {
				return problem.Errorf("restore destination %q appeared during restore", j.dst).WithFix("the archive is retained; choose an empty destination with --to")
			}
			if err := os.Rename(part, j.dst); err != nil {
				return err
			}
			return state.SyncDir(filepath.Dir(j.dst))
		}
		if to == "" {
			err = m.Store.Write(ctx, func(tx *sql.Tx) error { return place(tx) })
		} else {
			err = place(nil)
		}
		if err != nil {
			return a, errors.Join(err, os.RemoveAll(part))
		}
	}
	return a, nil
}

func payloadReady(stage string) bool {
	return stage == "verified" || stage == "removing" || stage == "archived"
}

// restoredAlready reports whether dst already holds exactly the archived entry, from an earlier
// restore; anything else at dst is a collision that is refused before any copy.
func restoredAlready(ctx context.Context, dst string, want []state.FileNode) (bool, error) {
	if _, err := os.Lstat(dst); os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, problem.Errorf("restore destination %q cannot be checked", dst).WithFix("choose an empty destination with --to; the archive is retained")
	}
	if now, err := inventory(ctx, dst, nil); err == nil && sameInventory(want, now, false) {
		return true, nil
	}
	return false, problem.Errorf("restore destination %q already exists", dst).WithFix("choose an empty destination with --to; the archive is retained")
}

func restoreParents(root, dir string, create map[string]os.FileMode) error {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("restore destination escapes its root")
	}
	var chain []string
	for p := dir; ; p = filepath.Dir(p) {
		chain = append(chain, p)
		if p == root {
			break
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		p := chain[i]
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			if create != nil {
				mode, ok := create[p]
				if !ok {
					mode = 0o700
				}
				if err := os.Mkdir(p, 0o700); err != nil {
					return err
				}
				if err := os.Chmod(p, mode); err != nil {
					return err
				}
			}
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("restore parent %q is not a real directory", p)
		}
	}
	return nil
}
