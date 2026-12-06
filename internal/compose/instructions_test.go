package compose

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An earlier release's personal file in a temporary checkout, as aw wrote it then.
func oldPersonal(t *testing.T, dir, extra string) string {
	t.Helper()
	text := render(ClaudeImport+"\n\nCall me Sam.") + "\n" + extra
	path := filepath.Join(dir, LegacyPersonalPath)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// Apply never creates either Claude Code file: each one stops Claude Code reading AGENTS.md.
func TestApplyCreatesNoClaudeFiles(t *testing.T) {
	owner := t.TempDir()
	if _, err := Apply(context.Background(), owner, "solo"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{ClaudePath, LegacyPersonalPath} {
		if _, err := os.Stat(filepath.Join(owner, f)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("aw setup created %s", f)
		}
	}
}

// A personal file that holds only aw's block goes, in the owner checkout and in a lane root.
func TestApplyRemovesOldPersonalFile(t *testing.T) {
	owner := t.TempDir()
	lane := filepath.Join(owner, ".worktrees", "01")
	if err := os.MkdirAll(lane, 0o755); err != nil {
		t.Fatal(err)
	}
	paths := []string{oldPersonal(t, owner, ""), oldPersonal(t, lane, "")}
	res, err := Apply(context.Background(), owner, "solo")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there", p)
		}
	}
	var reported []string
	for _, r := range res[1:] {
		reported = append(reported, r.Path)
	}
	if strings.Join(reported, " ") != "CLAUDE.local.md .worktrees/01/CLAUDE.local.md" {
		t.Errorf("reported %v", reported)
	}
}

// What a person added to the file stays, with an import in place of the block, because the file
// still hides AGENTS.md from Claude Code. A file with no block of aw's is not touched.
func TestApplyKeepsWhatElseIsInThePersonalFile(t *testing.T) {
	owner := t.TempDir()
	path := oldPersonal(t, owner, "my own note\n")
	if _, err := Apply(context.Background(), owner, "solo"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if got := string(data); got != "@AGENTS.md\n\nmy own note\n" {
		t.Errorf("CLAUDE.local.md is %q", got)
	}
	res, err := Apply(context.Background(), owner, "solo")
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 {
		t.Errorf("a second run changed %v", res[1:])
	}
}

func TestHidingFiles(t *testing.T) {
	dir := t.TempDir()
	if got := HidingFiles(dir); len(got) != 0 {
		t.Fatalf("an empty checkout hides nothing, got %v", got)
	}
	_ = os.WriteFile(filepath.Join(dir, ClaudePath), []byte("# Team notes\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, ".claude"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, ".claude", ClaudePath), []byte("@./AGENTS.md\n"), 0o644)
	got := HidingFiles(dir)
	want := []Hiding{{Path: "CLAUDE.md"}, {Path: ".claude/CLAUDE.md", Imports: true}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("HidingFiles = %v, want %v", got, want)
	}
}
