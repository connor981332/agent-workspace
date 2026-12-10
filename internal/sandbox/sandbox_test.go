package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestAllowRehearse(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, filepath.FromSlash(ClaudeFile))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"permissions":{"allow":["Bash(ls)"]},"sandbox":{"on":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if err := AllowRehearse(root, true); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Bash(bin/aw rehearse)", "Bash(ls)", `"sandbox"`} {
		if !strings.Contains(read(), want) {
			t.Errorf("missing %s in %s", want, read())
		}
	}
	once := read()
	if err := AllowRehearse(root, true); err != nil || read() != once {
		t.Errorf("not idempotent: %v\n%s", err, read())
	}
	if err := AllowRehearse(root, false); err != nil {
		t.Fatal(err)
	}
	if got := read(); strings.Contains(got, "rehearse") || !strings.Contains(got, "Bash(ls)") {
		t.Errorf("after removing: %s", got)
	}
}

func TestInstallAddsTheLanesWorktrees(t *testing.T) {
	root := t.TempDir()
	worktree, gitDir := "/w/api/.worktrees/02", "/w/api/.git"
	if _, err := Install(root, "/owner", []string{gitDir, worktree}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(ClaudeFile)))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	dirs := text[strings.Index(text, "additionalDirectories"):strings.Index(text, `"sandbox"`)]
	if !strings.Contains(dirs, worktree) || strings.Contains(dirs, gitDir) {
		t.Errorf("additionalDirectories are wrong:\n%s", text)
	}
}

func TestExcludePreservesConcurrentAppends(t *testing.T) {
	for round := 0; round < 8; round++ {
		root := t.TempDir()
		path := filepath.Join(root, ".git", "info", "exclude")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("# user rules\n/keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		errs := make(chan error, 64)
		var wg sync.WaitGroup
		for i := 0; i < 32; i++ {
			pattern := fmt.Sprintf("/materialized-%d\n", i)
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
				if err == nil {
					_, err = f.WriteString(pattern)
					closeErr := f.Close()
					if err == nil {
						err = closeErr
					}
				}
				errs <- err
			}()
			go func() { defer wg.Done(); <-start; errs <- Exclude(root) }()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(data), "\n")
		wantPatterns := []string{"/keep", "/" + ClaudeFile, "/" + CodexFile}
		for i := 0; i < 32; i++ {
			wantPatterns = append(wantPatterns, fmt.Sprintf("/materialized-%d", i))
		}
		for _, want := range wantPatterns {
			found := false
			for _, line := range lines {
				found = found || line == want
			}
			if !found {
				t.Fatalf("round %d: concurrent exclude update lost %s", round, want)
			}
		}
	}
}

func TestCodexRuleNamesTheWorkspacesAW(t *testing.T) {
	root := t.TempDir()
	res, err := Install(root, "/home/me/ws", []string{"/home/me/ws/.git"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 || res[2].Path != CodexRulesFile || !res[2].Changed {
		t.Fatalf("results: %+v", res)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(CodexRulesFile)))
	if err != nil || !strings.Contains(string(data), `pattern = ["/home/me/ws/bin/aw", "approve"]`) || !strings.Contains(string(data), `decision = "prompt"`) {
		t.Fatalf("%v\n%s", err, data)
	}
	if res, _ := Install(root, "/home/me/ws", []string{"/home/me/ws/.git"}); res[2].Changed {
		t.Error("an unchanged rule was rewritten")
	}

	// Ours lists the whole .codex directory only while it holds nothing else.
	if ours := Ours(root); !slices.Contains(ours, ".codex/") || !slices.Contains(ours, ".codex/rules/") {
		t.Errorf("ours: %v", ours)
	}
	if err := os.WriteFile(filepath.Join(root, ".codex", "notes.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ours := Ours(root); slices.Contains(ours, ".codex/") || !slices.Contains(ours, ".codex/rules/") {
		t.Errorf("ours with a file of the person's: %v", ours)
	}
	os.Remove(filepath.Join(root, ".codex", "notes.md"))
	Remove(root)
	if _, err := os.Stat(filepath.Join(root, ".codex")); !os.IsNotExist(err) {
		t.Errorf("Remove left .codex: %v", err)
	}

	// A rule file a person wrote is theirs.
	path := filepath.Join(root, filepath.FromSlash(CodexRulesFile))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("prefix_rule(pattern = [\"ls\"])\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = Install(root, "/home/me/ws", nil)
	if err != nil || res[2].Changed || res[2].Note == "" {
		t.Fatalf("someone else's rule: %+v %v", res, err)
	}
	Remove(root)
	if _, err := os.Stat(path); err != nil {
		t.Errorf("Remove took someone else's rule: %v", err)
	}
}
