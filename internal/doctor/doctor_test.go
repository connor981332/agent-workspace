package doctor

import (
	"errors"
	"fmt"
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
	r := Run(dir, "0.0.0-test", false)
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
