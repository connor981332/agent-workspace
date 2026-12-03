package doctor

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

func TestFirstPartAndFixPart(t *testing.T) {
	for name, c := range map[string]struct {
		err       error
		what, fix string
	}{
		"legacy":          {errors.New("the state is locked → wait for the other aw"), "the state is locked", "wait for the other aw"},
		"no fix":          {errors.New("the state is locked"), "the state is locked", "fallback"},
		"problem":         {problem.New("a → b in a cycle", "remove one"), "a → b in a cycle", "remove one"},
		"wrapped problem": {fmt.Errorf("reading: %w", problem.New("locked", "wait")), "reading: locked", "wait"},
		"problem, no fix": {problem.New("locked", ""), "locked", "fallback"},
	} {
		if got := firstPart(c.err); got != c.what {
			t.Errorf("%s: firstPart = %q, want %q", name, got, c.what)
		}
		if got := fixPart(c.err, "fallback"); got != c.fix {
			t.Errorf("%s: fixPart = %q, want %q", name, got, c.fix)
		}
	}
}

func TestRunOutsideAWorkspace(t *testing.T) {
	dir := t.TempDir()
	r := Run(context.Background(), dir, "0.0.0-test", false)
	if r.OK {
		t.Fatal("a directory with no workspace passed")
	}
	want := (&workspace.NotFoundError{Dir: dir}).Error()
	for _, c := range r.Checks {
		if c.Name != "workspace" {
			continue
		}
		if c.Status != Fail || c.Message+problem.Arrow+c.Fix != want {
			t.Errorf("workspace check = %+v, want the not-found error split at its fix", c)
		}
		return
	}
	t.Fatalf("no workspace check in %+v", r.Checks)
}

// collect runs a check and returns what it added.
func collect(check func(add func(Check))) []Check {
	var got []Check
	check(func(c Check) { got = append(got, c) })
	return got
}

func gitInit(t *testing.T, dir string, args ...[]string) {
	t.Helper()
	for _, a := range append([][]string{{"init", "-q"}}, args...) {
		if out, err := exec.Command("git", append([]string{"-C", dir}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", a, err, out)
		}
	}
}

// TestCheckHooksPath pins the three answers: aw's dispatcher is installed, it is not yet, or
// something changed core.hooksPath after aw set it, which turns the ref protection off.
func TestCheckHooksPath(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		config [][]string
		want   string
	}{
		{"not installed", nil, Info},
		{"installed", [][]string{{"config", "core.hooksPath", "AW_HOOKS"}, {"config", "aw.teamHooksPath", ".githooks"}}, OK},
		{"changed", [][]string{{"config", "core.hooksPath", "elsewhere"}, {"config", "aw.teamHooksPath", ".githooks"}}, Warn},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner := t.TempDir()
			hooks := filepath.Join(owner, ".git", "aw", "hooks")
			for i, a := range tc.config {
				if len(a) == 3 && a[2] == "AW_HOOKS" {
					tc.config[i] = []string{a[0], a[1], hooks}
				}
			}
			gitInit(t, owner, tc.config...)
			got := collect(func(add func(Check)) { checkHooksPath(ctx, owner, nil, add) })
			if len(got) != 1 || got[0].Name != "git hooks" || got[0].Status != tc.want {
				t.Fatalf("checks = %+v, want one git hooks check with status %v", got, tc.want)
			}
		})
	}
}

// TestAddMachineReadsGit checks that the Git on this machine is found and its version read: the
// tests need a Git aw supports, so it must not fail.
func TestAddMachineReadsGit(t *testing.T) {
	got := collect(func(add func(Check)) { addMachine(context.Background(), add) })
	for _, c := range got {
		if c.Name == "git" {
			if c.Status == Fail || c.Message == "" {
				t.Fatalf("git check = %+v", c)
			}
			return
		}
	}
	t.Fatalf("no git check in %+v", got)
}
