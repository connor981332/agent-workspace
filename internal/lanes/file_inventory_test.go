package lanes

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/connor981332/agent-workspace/internal/state"
)

func TestArchiveCopiesRawNamesModesAndSymlinksWithoutFollowing(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "src")
	dst := filepath.Join(base, "copy")
	if err := os.Mkdir(src, 0o750); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, name := range []string{"ordinary", "line\nbreak", string([]byte{0xff, 'x'}), "quote'\\name"} {
		err := os.WriteFile(filepath.Join(src, name), []byte("unique bytes\x00"), 0o640)
		if errors.Is(err, syscall.EILSEQ) {
			continue // APFS refuses names that are not UTF-8; where they exist, they are kept
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	outside := filepath.Join(base, "outside")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	nodes, err := inventory(context.Background(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyInventory(context.Background(), src, dst, nodes); err != nil {
		t.Fatal(err)
	}
	copy, err := inventory(context.Background(), dst, nil)
	if err != nil || !sameInventory(nodes, copy, false) {
		t.Fatalf("copy mismatch: %v", err)
	}
	// Persisting the inventory preserves even filenames JSON strings cannot represent.
	a := state.FileArchive{Version: 1, ID: "0123456789abcdef0123456789abcdef", Lane: 1, Generation: 1, Entries: []state.FileArchiveEntry{{Repo: base, Path: []byte("src"), Nodes: nodes}}}
	if err := state.WriteFileArchive(base, a); err != nil {
		t.Fatal(err)
	}
	round, err := state.ReadFileArchive(base, a.ID)
	if err != nil || !sameInventory(nodes, round.Entries[0].Nodes, true) {
		t.Fatalf("manifest lost names: %v", err)
	}
	if err := removeInventoried(context.Background(), src, nodes); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(outside)
	if err != nil || string(b) != "keep" {
		t.Fatal("followed symlink", err)
	}
	if err := removeInventoried(context.Background(), src, nodes); err != nil {
		t.Fatal("retry", err)
	}
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || string(b) != "unique bytes\x00" {
			t.Fatal("lost bytes", name, err)
		}
	}
}

func TestArchiveRemovalStopsOnChangedOrNewEntriesAndCanResume(t *testing.T) {
	for _, change := range []string{"new", "changed", "symlink-parent"} {
		t.Run(change, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "src")
			if err := os.Mkdir(src, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(src, "one"), []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			nodes, err := inventory(context.Background(), src, nil)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "new":
				err = os.WriteFile(filepath.Join(src, "new"), []byte("new"), 0o600)
			case "changed":
				err = os.WriteFile(filepath.Join(src, "one"), []byte("new"), 0o600)
			case "symlink-parent":
				moved := src + "-moved"
				err = os.Rename(src, moved)
				if err == nil {
					err = os.Symlink(moved, src)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := removeInventoried(context.Background(), src, nodes); err == nil {
				t.Fatal("changed tree was removed")
			}
			if _, err := os.Lstat(src); err != nil {
				t.Fatal("lost originals", err)
			}
		})
	}
	src := filepath.Join(t.TempDir(), "src")
	os.Mkdir(src, 0o700)
	os.WriteFile(filepath.Join(src, "one"), []byte("one"), 0o600)
	os.WriteFile(filepath.Join(src, "two"), []byte("two"), 0o600)
	nodes, err := inventory(context.Background(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(src, "one")); err != nil {
		t.Fatal(err)
	}
	if err := removeInventoried(context.Background(), src, nodes); err != nil {
		t.Fatal("partial retry", err)
	}
}

func TestArchiveCopyFailureLeavesOriginals(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(src, []byte("only copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	nodes, err := inventory(context.Background(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := copyInventory(ctx, src, src+"-copy", nodes); err == nil {
		t.Fatal("cancellation ignored")
	}
	if err := copyInventoryUsing(context.Background(), src, src+"-full", nodes, func(w io.Writer, r io.Reader) (int64, error) { return 0, syscall.ENOSPC }); !errors.Is(err, syscall.ENOSPC) {
		t.Fatal("disk-full injection", err)
	}
	// O_EXCL refuses an existing destination before it can overwrite the last good copy.
	if err := copyInventory(context.Background(), src, src, nodes); err == nil {
		t.Fatal("collision overwritten")
	}
	b, err := os.ReadFile(src)
	if err != nil || string(b) != "only copy" {
		t.Fatal("original lost", err)
	}
}
