package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Exclude keeps patterns out of Git in every worktree of the repository at dir, through the
// exclude file they share (<common dir>/info/exclude), which no commit carries. A directory without
// Git is left alone.
//
// It only appends, in one write: lane claims share the file, and rewriting a snapshot that another
// claim has since added to would erase that claim's entries (and make aw's local files look like
// the lane's own work).
func Exclude(dir string, patterns ...string) error {
	if len(patterns) == 0 || !IsGitRepo(dir) {
		return nil
	}
	common, err := GitCommonDir(dir)
	if err != nil {
		return err
	}
	path := filepath.Join(common, "info", "exclude")
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	have := map[string]bool{}
	for _, l := range strings.Split(string(old), "\n") {
		have[strings.TrimSpace(l)] = true
	}
	var add bytes.Buffer
	if len(old) > 0 && !bytes.HasSuffix(old, []byte("\n")) {
		add.WriteByte('\n')
	}
	n := add.Len()
	for _, p := range patterns {
		if !have[p] {
			have[p] = true
			add.WriteString(p + "\n")
		}
	}
	if add.Len() == n {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.Write(add.Bytes())
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// WriteFile writes data to path, making its directory first. Callers compare with what is there and
// skip an unchanged file, so that a rerun changes nothing and says so.
func WriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
