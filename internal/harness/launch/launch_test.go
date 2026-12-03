package launch

import (
	"slices"
	"testing"

	"github.com/connor981332/agent-workspace/internal/harness/descriptor"
)

// TestEveryHarnessCanBeResumed checks that each harness in the descriptor table has its resume
// arguments here, so that aw resume never meets a supported harness it cannot reopen.
func TestEveryHarnessCanBeResumed(t *testing.T) {
	for _, name := range descriptor.Names() {
		args, ok := ResumeArgs(name, "abc")
		if !ok || !slices.Contains(args, "abc") {
			t.Errorf("ResumeArgs(%q) = %v, %v: add the harness's resume arguments", name, args, ok)
		}
	}
	if _, ok := ResumeArgs("shell", "abc"); ok {
		t.Error("a person's shell has no session to resume")
	}
}

func TestPromptArgs(t *testing.T) {
	for _, tc := range []struct {
		harness string
		want    []string
	}{
		{"claude", []string{"hello"}},
		{"codex", []string{"hello"}},
		{"opencode", []string{"--prompt", "hello"}},
	} {
		if got := PromptArgs(tc.harness, "hello"); !slices.Equal(got, tc.want) {
			t.Errorf("PromptArgs(%q) = %v, want %v", tc.harness, got, tc.want)
		}
	}
}

func TestSandboxArgs(t *testing.T) {
	if got := SandboxArgs("claude", []string{"/x"}); got != nil {
		t.Errorf("claude reads its sandbox file itself, got %v", got)
	}
	if got := SandboxArgs("codex", nil); got != nil {
		t.Errorf("no roots, no arguments: got %v", got)
	}
	want := []string{"-c", `sandbox_workspace_write.writable_roots=["/a b","/c"]`}
	if got := SandboxArgs("codex", []string{"/a b", "/c"}); !slices.Equal(got, want) {
		t.Errorf("SandboxArgs(codex) = %q, want %q", got, want)
	}
}
