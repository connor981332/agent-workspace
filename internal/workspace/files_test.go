package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// A checkout that is itself a worktree has a .git file, not a directory: its exclusions belong in
// the common directory's exclude file, which every worktree reads.
func TestExcludeInWorktree(t *testing.T) {
	root := t.TempDir()
	common := filepath.Join(root, "main", ".git")
	gitdir := filepath.Join(common, "worktrees", "wt")
	write(t, filepath.Join(gitdir, "commondir"), "../..\n")
	wt := filepath.Join(root, "wt")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+gitdir+"\n")

	if err := Exclude(wt, "/a", "/b"); err != nil {
		t.Fatal(err)
	}
	if err := Exclude(wt, "/b", "/c"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(common, "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "/a\n/b\n/c\n" {
		t.Errorf("exclude file is %q", got)
	}
}

func TestExcludeKeepsWhatIsThere(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".git", "info", "exclude")
	write(t, path, "# someone's\n/x") // no final newline
	if err := Exclude(dir, "/x", "/y", "/y"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "# someone's\n/x\n/y\n" {
		t.Errorf("exclude file is %q", got)
	}
}

func TestExcludeWithoutGit(t *testing.T) {
	dir := t.TempDir()
	if err := Exclude(dir, "/x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Errorf("made a .git in a directory without Git: %v", err)
	}
}

// Claims run at once and share the file: none may erase another's entries.
func TestExcludeConcurrent(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, p := range []string{"/1", "/2", "/3", "/4", "/5", "/6", "/7", "/8"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := Exclude(dir, p); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, _ := os.ReadFile(filepath.Join(dir, ".git", "info", "exclude"))
	for _, p := range []string{"/1", "/2", "/3", "/4", "/5", "/6", "/7", "/8"} {
		if !containsLine(string(got), p) {
			t.Errorf("%s is missing from %q", p, got)
		}
	}
}

func containsLine(text, line string) bool {
	return slices.Contains(strings.Split(text, "\n"), line)
}

func TestMatchPath(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"**/secrets/*", "a/b/secrets/x", true},
		{"**/secrets/*", "secrets/x", true},
		{"src/*.go", "src/a.go", true},
		{"src/*.go", "src/x/a.go", false},
		{"src/**", "src", true},
		{"a/**/b", "a/x/y/b", true},
	}
	for _, c := range cases {
		if got := MatchPath(c.pattern, c.path); got != c.want {
			t.Errorf("MatchPath(%q, %q) = %v", c.pattern, c.path, got)
		}
	}
}
