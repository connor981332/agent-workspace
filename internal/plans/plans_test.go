package plans

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseReadsTheStatusBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "speed.md")
	write(t, path, "# Speed\n\n## Status\n\n**State:** PLANNED\n**Next step:** measure\n**State:** DRAFT\n\n## Goal\n\n**State:** FULLY VERIFIED\n")
	s, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Slug != "speed" || s.Fields["State"] != "PLANNED" || s.Fields["Next step"] != "measure" {
		t.Errorf("Parse = %+v: the first field wins, and fields after the block are not read", s)
	}
	write(t, path, "# No status\n")
	if _, err := Parse(path); err == nil {
		t.Error("a plan with no Status section parsed")
	}
}

func TestTemplateIsAValidPlan(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "plans", "new.md"), Template("New", "2026-12-03"))
	write(t, filepath.Join(root, "plans", "README.md"), "| Plan | State |\n|---|---|\n| [New](new.md) | DRAFT |\n")
	problems, err := Check(root)
	if err != nil || len(problems) != 0 {
		t.Errorf("Check on a fresh template = %v, %v", problems, err)
	}
	list, _ := List(filepath.Join(root, "plans"))
	if len(list) != 1 || list[0].Slug != "new" {
		t.Errorf("List = %+v, want only new (README is not a plan)", list)
	}
}

func TestCheckFindsEachKindOfProblem(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "plans", "README.md"), "| [A](a.md) | PLANNED |\n| [B](b.md) | DRAFT |\n")
	write(t, filepath.Join(root, "plans", "a.md"), "## Status\n**State:** DONE\n")
	write(t, filepath.Join(root, "plans", "b.md"), Template("B", "today"))
	write(t, filepath.Join(root, "plans", "c.md"), "# C\n")
	write(t, filepath.Join(root, "plans", "d.md"), Template("D", "today"))
	write(t, filepath.Join(root, "docs", "x.md"), "[gone](missing.md) [ok](../plans/b.md#goal) [web](https://example.com) `[code](nowhere.md)`\n")
	write(t, filepath.Join(root, "node_modules", "y.md"), "[gone](missing.md)\n")
	problems, err := Check(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"plans/a.md: Status block is missing **Updated:**",
		`plans/a.md: State is "DONE"`,
		"plans/README.md: the row for a.md does not say DONE",
		"plans/c.md: no '## Status' section",
		"plans/README.md: no row for d.md",
		"docs/x.md: broken link missing.md",
	} {
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.HasPrefix(p, want) }) {
			t.Errorf("no problem starting %q in:\n%s", want, strings.Join(problems, "\n"))
		}
	}
	for _, p := range problems {
		if strings.Contains(p, "b.md") || strings.Contains(p, "node_modules") || strings.Contains(p, "nowhere") || strings.Contains(p, "example.com") {
			t.Errorf("unexpected problem %q", p)
		}
	}
}

func TestCheckOnlyTheGivenPaths(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a", "x.md"), "[gone](missing.md)\n")
	write(t, filepath.Join(root, "b", "y.md"), "[gone](missing.md)\n")
	problems, err := Check(root, "b")
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || !strings.HasPrefix(problems[0], "b/y.md") {
		t.Errorf("Check(root, b) = %v", problems)
	}
}
