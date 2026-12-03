package descriptor

import (
	"strings"
	"testing"
)

// TestEveryHarnessIsComplete checks what every package that reads the table relies on: a name and a
// session variable for each harness, a way for aw's guard to reach it, and well-formed paths.
func TestEveryHarnessIsComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range All() {
		if d.Name == "" || strings.ContainsAny(d.Name, " /:") {
			t.Errorf("%+v: a harness needs a plain command name", d)
		}
		if seen[d.Name] {
			t.Errorf("%s is listed twice", d.Name)
		}
		seen[d.Name] = true
		if d.SessionEnv == "" {
			t.Errorf("%s: no SessionEnv, so aw attach cannot tell which session asks", d.Name)
		}
		if len(d.Dirs) == 0 {
			t.Errorf("%s: no Dirs, so a lane root would lack its hooks", d.Name)
		}
		for _, s := range d.Settings {
			if strings.HasPrefix(s, "/") {
				t.Errorf("%s: setting path %q must be relative", d.Name, s)
			}
		}
		if d.Skill != "" && strings.Count(d.Skill, "%s") != 1 {
			t.Errorf("%s: Skill %q needs exactly one %%s for the skill's name", d.Name, d.Skill)
		}
	}
	// Grok reads Claude Code's hook file; every other harness needs a file or a plugin of its own.
	for _, d := range All() {
		if d.HookConfig == "" && d.Plugin == "" && d.Name != "grok" {
			t.Errorf("%s: neither HookConfig nor Plugin, so aw's guard never sees its tool calls", d.Name)
		}
	}
}

func TestGetAndNames(t *testing.T) {
	names := Names()
	if len(names) != len(All()) {
		t.Fatalf("Names() = %v", names)
	}
	for _, n := range names {
		if d, ok := Get(n); !ok || d.Name != n {
			t.Errorf("Get(%q) = %+v, %v", n, d, ok)
		}
	}
	if _, ok := Get("shell"); ok {
		t.Error("the person's own shell is not a harness")
	}
	if p := mustGet(t, "claude").SkillPath("plan"); p != ".claude/skills/aw-plan/SKILL.md" {
		t.Errorf("SkillPath = %q", p)
	}
	if p := mustGet(t, "grok").SkillPath("plan"); p != "" {
		t.Errorf("grok SkillPath = %q, want none", p)
	}
}

func mustGet(t *testing.T, name string) Descriptor {
	t.Helper()
	d, ok := Get(name)
	if !ok {
		t.Fatalf("no %s", name)
	}
	return d
}
