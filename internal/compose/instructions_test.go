package compose

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/connor981332/agent-workspace/internal/config"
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

// The shop example's facts, as aw composes them into the block.
func TestFactsFromConfiguration(t *testing.T) {
	c := &config.Config{
		Lanes: config.Lanes{Setup: "eager", Data: map[string]*config.Data{
			"db":    {Provider: "postgres", Databases: []string{"shop_development", "shop_test"}, Template: "shop_template"},
			"cache": {Provider: "redis"},
		}},
		Resources: map[string]*config.Resource{
			"rails":   {Kind: "process", Capacity: 1, Servers: []string{"monolith.rails", "monolith.webpack"}},
			"android": {Kind: "token", Tokens: []string{"emulator-5554", "emulator-5556"}},
		},
		Commands: map[string]*config.Command{"e2e": {Project: "web", Needs: []string{"web-stack"}}},
	}
	got := facts(c)
	for _, want := range []string{
		"### This workspace",
		"- Team commands, which run in the right project with the resources they need: `bin/aw e2e` runs in web, holding web-stack.",
		"`android` (2 seats); `rails` (1 seat, starts monolith.rails and monolith.webpack)",
		"`cache` (redis); `db` (postgres: shop_development, shop_test, cloned from shop_template)",
		"`bin/aw restore <name>`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("facts lack %q:\n%s", want, got)
		}
	}
	c.Lanes.Data["db"].Projects = []string{"monolith", "web"}
	if got, want := facts(c), "cloned from shop_template), for monolith or web. "; !strings.Contains(got, want) {
		t.Errorf("facts lack %q:\n%s", want, got)
	}
	c.Lanes.Setup = "lazy"
	if got, want := facts(c), "cloned from shop_template), set up on the first use of monolith or web. "; !strings.Contains(got, want) {
		t.Errorf("facts lack %q:\n%s", want, got)
	}
	if facts(&config.Config{Lanes: config.Lanes{Setup: "eager"}}) != "" {
		t.Errorf("a workspace with nothing to say gets a facts heading")
	}
}

// A long list is cut, and says where the rest is, so that the block stays short.
func TestFactsKeepToTheBudget(t *testing.T) {
	c := &config.Config{Lanes: config.Lanes{Setup: "eager"}, Commands: map[string]*config.Command{}}
	for i := range 20 {
		c.Commands[fmt.Sprintf("cmd-%02d", i)] = &config.Command{}
	}
	got := facts(c)
	if !strings.Contains(got, "`bin/aw cmd-07`; and 12 more in workspace.toml") || strings.Contains(got, "cmd-08") {
		t.Errorf("facts = %s", got)
	}
}

// The core stays short: it is in every session's context, whatever the task.
func TestCoreIsShort(t *testing.T) {
	core := framework + carefully + "\n" + publishing + "\n" + skillPointer
	if n := len(core); n > 1600 {
		t.Errorf("the always-on core is %d bytes; keep it within 1600 and move the rest into the aw skill", n)
	}
}
