package lanes

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

func archiveFixture(t *testing.T) (*Manager, state.Lane) {
	t.Helper()
	root := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid")
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	git(root, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".worktrees/\n.aw/owner\ncypress/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(root, "add", ".")
	git(root, "commit", "-qm", "initial")
	head := git(root, "rev-parse", "HEAD")
	laneRoot := filepath.Join(root, ".worktrees", "01")
	git(root, "worktree", "add", "-q", "-b", "aw/test", laneRoot, "main")
	if err := os.MkdirAll(filepath.Join(laneRoot, ".aw"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(laneRoot, ".aw", "owner"), []byte(root), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := state.Open(filepath.Join(root, ".git", "aw"), state.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	l := state.Lane{Number: 1, Name: "test", State: state.LaneClaimed, Generation: 1, Created: state.Now(), Updated: state.Now()}
	err = s.Write(context.Background(), func(tx *sql.Tx) error {
		if err := state.InsertLane(tx, l); err != nil {
			return err
		}
		return state.SetLaneRepos(tx, 1, []state.LaneRepo{{Lane: 1, Project: "solo", Path: laneRoot, Branch: "aw/test", BaseRef: "refs/heads/main", BaseSHA: head}})
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Projects: map[string]*config.Project{"solo": {Directory: "."}}}
	cfg.Lanes.Max = 9
	m := &Manager{WS: &workspace.Workspace{Owner: root}, Cfg: cfg, Store: s}
	if err := os.MkdirAll(filepath.Join(laneRoot, "cypress", "screenshots"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(laneRoot, "cypress", "screenshots", "only"), []byte("only bytes"), 0o640); err != nil {
		t.Fatal(err)
	}
	return m, l
}

func TestFileArchiveCrossDeviceFailureAndRetry(t *testing.T) {
	for _, failure := range []string{"disk-full", "interrupted", "after-rename"} {
		t.Run(failure, func(t *testing.T) {
			m, l := archiveFixture(t)
			a, err := m.PreviewIgnored(context.Background(), l, "solo", []string{"cypress/screenshots"})
			if err != nil {
				t.Fatal(err)
			}
			m.archiveRename = func(from, to string) error { return syscall.EXDEV }
			m.archiveCopy = func(ctx context.Context, from, to string, n []state.FileNode) error {
				if failure == "disk-full" {
					return copyInventoryUsing(ctx, from, to, n, func(w io.Writer, r io.Reader) (int64, error) { return 0, syscall.ENOSPC })
				}
				if failure == "interrupted" {
					return context.Canceled
				}
				if err := copyInventory(ctx, from, to, n); err != nil {
					return err
				}
				// Simulate a crash between publishing the verified payload and its metadata transition.
				if err := os.Rename(to, strings.TrimSuffix(to, ".partial")); err != nil {
					return err
				}
				return context.Canceled
			}
			if _, err := m.ApplyIgnored(context.Background(), a.ID, 1); err == nil {
				t.Fatal("injected failure ignored")
			}
			src := filepath.Join(m.Root(1), "cypress", "screenshots", "only")
			if b, err := os.ReadFile(src); err != nil || string(b) != "only bytes" {
				t.Fatal("original lost", err)
			}
			open, err := state.OpenJournal(m.Store.DB())
			if err != nil || len(open) != 1 || open[0].Kind != "clean-ignored" {
				t.Fatalf("missing recovery journal %+v %v", open, err)
			}
			m.archiveCopy = nil
			done, err := m.ApplyIgnored(context.Background(), a.ID, 1)
			if err != nil || !done.Complete {
				t.Fatalf("retry failed: %+v %v", done, err)
			}
			if _, err := os.Lstat(src); !os.IsNotExist(err) {
				t.Fatal("source not removed", err)
			}
			target := filepath.Join(t.TempDir(), "recovered")
			if _, err := m.RestoreFiles(context.Background(), a.ID, target); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(target, "solo", "cypress", "screenshots", "only"))
			if err != nil || string(b) != "only bytes" {
				t.Fatal("archive bytes lost", err)
			}
		})
	}
}

func TestFileArchiveRejectsNewHolderGenerationAndChangedTree(t *testing.T) {
	for _, change := range []string{"holder", "generation", "branch", "changed", "parent", "declared-child"} {
		t.Run(change, func(t *testing.T) {
			m, l := archiveFixture(t)
			a, err := m.PreviewIgnored(context.Background(), l, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "holder":
				err = m.Store.Write(context.Background(), func(tx *sql.Tx) error {
					_, err := state.SaveSession(tx, state.Session{Harness: "claude", HarnessSession: "new", Lane: 1, LaneGeneration: 1, State: state.SessionActive, Started: state.Now()})
					return err
				})
			case "generation":
				l.Generation++
				err = m.Store.Write(context.Background(), func(tx *sql.Tx) error { return state.UpdateLane(tx, l) })
			case "branch":
				cmd := exec.Command("git", "switch", "-c", "another")
				cmd.Dir = m.Root(1)
				err = cmd.Run()
			case "changed":
				err = os.WriteFile(filepath.Join(m.Root(1), "cypress", "new"), []byte("new"), 0o600)
			case "parent":
				src := filepath.Join(m.Root(1), "cypress")
				err = os.Rename(src, src+"-old")
				if err == nil {
					err = os.Symlink(src+"-old", src)
				}
			case "declared-child":
				m.Cfg.Projects["solo"].Secrets = []string{"cypress/screenshots/only"}
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := m.ApplyIgnored(context.Background(), a.ID, 1); err == nil {
				t.Fatal("changed lane was cleaned")
			}
			if _, err := os.Lstat(filepath.Join(m.Root(1), "cypress")); err != nil {
				t.Fatal("lost source", err)
			}
		})
	}
	m, l := archiveFixture(t)
	m.Cfg.Projects["solo"].Secrets = []string{"cypress/screenshots/only"}
	if _, err := m.PreviewIgnored(context.Background(), l, "", []string{"cypress"}); err == nil {
		t.Fatal("declared child was selected")
	}
}

func TestFileArchiveRetryRecognizesAtomicTransfer(t *testing.T) {
	m, l := archiveFixture(t)
	a, err := m.PreviewIgnored(context.Background(), l, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	m.archiveRename = func(from, to string) error {
		if err := os.Rename(from, to); err != nil {
			return err
		}
		return errors.New("crash after atomic transfer")
	}
	if _, err := m.ApplyIgnored(context.Background(), a.ID, 1); err == nil {
		t.Fatal("crash ignored")
	}
	m.archiveRename = nil
	done, err := m.ApplyIgnored(context.Background(), a.ID, 1)
	if err != nil || !done.Complete {
		t.Fatal("atomic transfer was not recovered", err)
	}
}

// A preview is a diagnostic: a held lane's leftovers can be listed (with why apply will wait), but
// apply still refuses until the hold is released.
func TestFileArchivePreviewOfHeldLaneReportsTheHold(t *testing.T) {
	m, l := archiveFixture(t)
	err := m.Store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := state.SaveSession(tx, state.Session{Harness: "shell", HarnessSession: "new-1", Lane: 1, LaneGeneration: 1, State: state.SessionActive, Started: state.Now()})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := m.PreviewIgnored(context.Background(), l, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Blocked) != 1 || !strings.Contains(a.Blocked[0], "aw detach --session shell:new-1 --lane 1") {
		t.Fatalf("hold not reported with its exit: %q", a.Blocked)
	}
	if _, err := m.ApplyIgnored(context.Background(), a.ID, 1); err == nil {
		t.Fatal("held lane was cleaned")
	}
	if _, err := os.Lstat(filepath.Join(m.Root(1), "cypress", "screenshots", "only")); err != nil {
		t.Fatal("lost source", err)
	}
}

// Cleanup holds the lane's mutation lock throughout, so a concurrent sweep (or lazy checkout, or
// discard) waits; a holder or generation change that lands during the slow copy stops removal.
func TestFileArchiveConcurrentSweepHolderAndClaim(t *testing.T) {
	t.Run("sweep-waits", func(t *testing.T) {
		m, l := archiveFixture(t)
		a, err := m.PreviewIgnored(context.Background(), l, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		acquired := make(chan struct{})
		applied := make(chan struct{})
		m.archiveRename = func(from, to string) error { return syscall.EXDEV }
		m.archiveCopy = func(ctx context.Context, from, to string, n []state.FileNode) error {
			go func() {
				unlock, err := m.useLock(context.Background(), 1)
				if err == nil {
					defer unlock()
				}
				close(acquired)
			}()
			select {
			case <-acquired:
				t.Error("a concurrent lane mutation entered during cleanup")
			case <-time.After(200 * time.Millisecond):
			}
			return copyInventory(ctx, from, to, n)
		}
		go func() {
			defer close(applied)
			if done, err := m.ApplyIgnored(context.Background(), a.ID, 1); err != nil || !done.Complete {
				t.Errorf("apply: %+v %v", done, err)
			}
		}()
		<-applied
		select {
		case <-acquired:
		case <-time.After(5 * time.Second):
			t.Fatal("the waiting mutation never ran")
		}
	})
	for _, change := range []string{"new-holder", "claimed-again"} {
		t.Run(change, func(t *testing.T) {
			m, l := archiveFixture(t)
			a, err := m.PreviewIgnored(context.Background(), l, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			m.archiveRename = func(from, to string) error { return syscall.EXDEV }
			m.archiveCopy = func(ctx context.Context, from, to string, n []state.FileNode) error {
				// Lands from another process while the copy is outside the state transaction.
				err := m.Store.Write(context.Background(), func(tx *sql.Tx) error {
					if change == "new-holder" {
						_, err := state.SaveSession(tx, state.Session{Harness: "claude", HarnessSession: "late", Lane: 1, LaneGeneration: 1, State: state.SessionActive, Started: state.Now()})
						return err
					}
					next := l
					next.Generation++
					return state.UpdateLane(tx, next)
				})
				if err != nil {
					return err
				}
				return copyInventory(ctx, from, to, n)
			}
			if _, err := m.ApplyIgnored(context.Background(), a.ID, 1); err == nil {
				t.Fatal("cleanup continued after the lane changed hands")
			}
			if b, err := os.ReadFile(filepath.Join(m.Root(1), "cypress", "screenshots", "only")); err != nil || string(b) != "only bytes" {
				t.Fatal("original lost", err)
			}
		})
	}
}

// Restore refuses any collision before copying anything, treats an identical earlier restore as
// done, and replaces only its own interrupted partial copy.
func TestFileRestoreCollisionsAndRetry(t *testing.T) {
	m, l := archiveFixture(t)
	if err := os.MkdirAll(filepath.Join(m.Root(1), "cypress", "videos"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.Root(1), "cypress", "videos", "v"), []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := m.PreviewIgnored(context.Background(), l, "", []string{"cypress/screenshots", "cypress/videos"})
	if err != nil || len(a.Entries) != 2 {
		t.Fatalf("preview: %+v %v", a.Entries, err)
	}
	if _, err := m.ApplyIgnored(context.Background(), a.ID, 1); err != nil {
		t.Fatal(err)
	}
	to := t.TempDir()
	videos := filepath.Join(to, "solo", "cypress", "videos")
	if err := os.MkdirAll(videos, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(videos, "mine"), []byte("someone else's"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RestoreFiles(context.Background(), a.ID, to); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("collision not refused: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(to, "solo", "cypress", "screenshots")); !os.IsNotExist(err) {
		t.Fatal("an entry was restored before the collision was refused")
	}
	if err := os.RemoveAll(videos); err != nil {
		t.Fatal(err)
	}
	// An interrupted earlier attempt left its private partial copy.
	junk := filepath.Join(to, "solo", "cypress", ".aw-restore-"+a.ID+"-1")
	if err := os.MkdirAll(junk, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RestoreFiles(context.Background(), a.ID, to); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(junk); !os.IsNotExist(err) {
		t.Fatal("partial copy left behind")
	}
	if _, err := m.RestoreFiles(context.Background(), a.ID, to); err != nil {
		t.Fatal("an identical earlier restore is not done:", err)
	}
	b, err := os.ReadFile(filepath.Join(videos, "v"))
	if err != nil || string(b) != "video" {
		t.Fatal("bytes not restored", err)
	}
	// Back into the original lane, while it is still the same generation and unheld.
	if _, err := m.RestoreFiles(context.Background(), a.ID, ""); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(m.Root(1), "cypress", "screenshots", "only")); err != nil || string(b) != "only bytes" {
		t.Fatal("lane restore lost bytes", err)
	}
}

// A write that lands between the last check and the atomic rename is moved with everything else:
// the archive records what it actually holds, rather than stranding the only copy.
func TestFileArchiveAdoptsWhatAnAtomicTransferMoved(t *testing.T) {
	m, l := archiveFixture(t)
	a, err := m.PreviewIgnored(context.Background(), l, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	m.archiveRename = func(from, to string) error {
		if err := os.WriteFile(filepath.Join(from, "screenshots", "late"), []byte("late bytes"), 0o600); err != nil {
			return err
		}
		return os.Rename(from, to)
	}
	done, err := m.ApplyIgnored(context.Background(), a.ID, 1)
	if err != nil || !done.Complete || done.Entries[0].Files != 2 {
		t.Fatalf("late write stranded the archive: %+v %v", done.Entries, err)
	}
	to := t.TempDir()
	if _, err := m.RestoreFiles(context.Background(), a.ID, to); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(to, "solo", "cypress", "screenshots", "late")); err != nil || string(b) != "late bytes" {
		t.Fatal("late bytes lost", err)
	}
}
