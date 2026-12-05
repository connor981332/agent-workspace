package lanes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/connor981332/agent-workspace/internal/state"
)

// inventory never follows a symlink, and calls protect before reading any file contents.
func inventory(ctx context.Context, root string, protect func(string) error) ([]state.FileNode, error) {
	var nodes []state.FileNode
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel == "." {
			rel = ""
		}
		if rel != "" && !state.SafeArchivePath(rel) {
			return fmt.Errorf("protected internal path %q", rel)
		}
		if protect != nil {
			if err := protect(rel); err != nil {
				return err
			}
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("cannot verify file identity for %q", p)
		}
		n := state.FileNode{Name: []byte(rel), Mode: uint32(info.Mode()), Size: info.Size(), Modified: info.ModTime().UnixNano(), Device: uint64(st.Dev), Inode: st.Ino}
		switch {
		case info.Mode().IsRegular():
			f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
			if err != nil {
				return err
			}
			opened, e := f.Stat()
			if e != nil || !os.SameFile(info, opened) {
				f.Close()
				return fmt.Errorf("file changed while opening %q", p)
			}
			h := sha256.New()
			_, err = io.Copy(h, f)
			after, e := f.Stat()
			closeErr := f.Close()
			if err != nil {
				return err
			}
			if e != nil {
				return e
			}
			if closeErr != nil {
				return closeErr
			}
			if after.Size() != info.Size() || after.ModTime() != info.ModTime() {
				return fmt.Errorf("file changed while reading %q", p)
			}
			n.Digest = hex.EncodeToString(h.Sum(nil))
		case info.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			n.Link = []byte(link)
		case info.IsDir():
			// ReadDir must succeed even for an empty directory.
		default:
			return fmt.Errorf("special file %q cannot be archived safely", p)
		}
		nodes = append(nodes, n)
		return nil
	})
	return nodes, err
}

func sameInventory(a, b []state.FileNode, identity bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if string(x.Name) != string(y.Name) || x.Mode != y.Mode || x.Digest != y.Digest || string(x.Link) != string(y.Link) {
			return false
		}
		if os.FileMode(x.Mode).IsRegular() && x.Size != y.Size {
			return false
		}
		if identity && (x.Device != y.Device || x.Inode != y.Inode || x.Modified != y.Modified || x.Size != y.Size) {
			return false
		}
	}
	return true
}

// copyInventory writes a new tree, syncing every file and then every directory. Originals are
// untouched on errors, cancellation or ENOSPC; only verified archives may enter removal.
func copyInventory(ctx context.Context, from, to string, nodes []state.FileNode) error {
	return copyInventoryUsing(ctx, from, to, nodes, io.Copy)
}

func copyInventoryUsing(ctx context.Context, from, to string, nodes []state.FileNode, copyBytes func(io.Writer, io.Reader) (int64, error)) error {
	for _, n := range nodes {
		if err := ctx.Err(); err != nil {
			return err
		}
		src, dst := filepath.Join(from, string(n.Name)), filepath.Join(to, string(n.Name))
		mode := os.FileMode(n.Mode)
		switch {
		case mode.IsDir():
			if err := os.Mkdir(dst, 0o700); err != nil {
				return err
			}
		case mode&os.ModeSymlink != 0:
			if err := os.Symlink(string(n.Link), dst); err != nil {
				return err
			}
		case mode.IsRegular():
			in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
			if err != nil {
				return err
			}
			out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				in.Close()
				return err
			}
			_, err = copyBytes(out, in)
			in.Close()
			if err == nil {
				err = out.Chmod(preservedMode(mode))
			}
			if err == nil {
				err = out.Sync()
			}
			closeErr := out.Close()
			if err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported inventory mode")
		}
	}
	for i := len(nodes) - 1; i >= 0; i-- {
		n := nodes[i]
		if os.FileMode(n.Mode).IsDir() {
			p := filepath.Join(to, string(n.Name))
			if err := os.Chmod(p, preservedMode(os.FileMode(n.Mode))); err != nil {
				return err
			}
			if err := state.SyncDir(p); err != nil {
				return err
			}
		}
	}
	return state.SyncDir(filepath.Dir(to))
}

// removeInventoried never calls RemoveAll on original material. It checks each remaining entry,
// refuses newly appeared names, and removes leaves only after checking identity and bytes. A
// retry may find missing leaves, but must still have the complete verified archive.
func removeInventoried(ctx context.Context, root string, want []state.FileNode) error {
	current, err := inventory(ctx, root, nil)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	byName := map[string]state.FileNode{}
	for _, n := range want {
		byName[string(n.Name)] = n
	}
	for _, n := range current {
		old, ok := byName[string(n.Name)]
		if !ok {
			return fmt.Errorf("new entry %q appeared; originals retained", n.Name)
		}
		dir := os.FileMode(n.Mode).IsDir()
		if dir {
			if old.Device != n.Device || old.Inode != n.Inode || old.Mode != n.Mode {
				return fmt.Errorf("directory changed; originals retained")
			}
		} else if !sameInventory([]state.FileNode{old}, []state.FileNode{n}, true) {
			return fmt.Errorf("entry %q changed; originals retained", n.Name)
		}
	}
	slices.Reverse(current)
	for _, n := range current {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := filepath.Join(root, string(n.Name))
		if !os.FileMode(n.Mode).IsDir() {
			now, err := inventory(ctx, p, nil)
			if err != nil {
				return err
			}
			old := n
			old.Name = nil
			if !sameInventory([]state.FileNode{old}, now, true) {
				return fmt.Errorf("entry changed just before removal")
			}
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return state.SyncDir(filepath.Dir(root))
}

func preservedMode(m os.FileMode) os.FileMode {
	return m.Perm() | m&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky)
}

func syncInventory(root string, nodes []state.FileNode) error {
	for _, n := range nodes {
		if os.FileMode(n.Mode).IsRegular() {
			f, err := os.OpenFile(filepath.Join(root, string(n.Name)), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
			if err != nil {
				return err
			}
			err = f.Sync()
			closeErr := f.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		}
	}
	for i := len(nodes) - 1; i >= 0; i-- {
		n := nodes[i]
		if os.FileMode(n.Mode).IsDir() {
			if err := state.SyncDir(filepath.Join(root, string(n.Name))); err != nil {
				return err
			}
		}
	}
	return state.SyncDir(filepath.Dir(root))
}
