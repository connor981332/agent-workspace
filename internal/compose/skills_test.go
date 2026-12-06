package compose

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TestShippedSkills keeps skills/shipped.txt complete: a changed skill must list its new hash, so
// that the release after it can tell the shipped version from a hand edit.
func TestShippedSkills(t *testing.T) {
	for _, name := range units() {
		data, err := skillFiles.ReadFile("skills/" + name + ".md")
		if err != nil {
			t.Fatal(err)
		}
		if h := hashOf(data); !shipped(name, h) {
			t.Errorf("internal/compose/skills/shipped.txt does not list %s's current hash → add the line \"%s  %s\"", name, h, name)
		}
	}
}

// A skill file that holds a version aw shipped is replaced, even when .aw/managed lost its hash,
// and a file that is up to date gets its missing hash back. A real edit is still left alone.
func TestApplySkillsTrustsShippedVersions(t *testing.T) {
	owner := t.TempDir()
	old := ".claude/skills/aw-workspace-audit/SKILL.md"
	upToDate := ".agents/skills/aw-workspace-design/SKILL.md"
	edited := ".opencode/commands/aw-workspace-audit.md"
	// The list holds only the hashes of old versions, so stand in for one.
	oldContent := []byte("an older workspace-audit\n")
	saved := shippedSkills
	shippedSkills += hashOf(oldContent) + "  workspace-audit\n"
	t.Cleanup(func() { shippedSkills = saved })
	if err := os.MkdirAll(filepath.Join(owner, ".aw"), 0o755); err != nil {
		t.Fatal(err)
	}
	current, _ := skillFiles.ReadFile("skills/workspace-design.md")
	for path, body := range map[string][]byte{old: oldContent, upToDate: current, edited: []byte("my own notes\n")} {
		p := filepath.Join(owner, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	changed, editedList, err := ApplySkills(owner)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(changed, old) {
		t.Errorf("the shipped old version was not replaced: changed %v", changed)
	}
	if !slices.Equal(editedList, []string{edited}) {
		t.Errorf("edited = %v, want only %s", editedList, edited)
	}
	if recordedHash(owner, upToDate) != hashOf(current) {
		t.Errorf("the up-to-date file's hash was not recorded")
	}
}

// An ejected skill is the team's: it is neither replaced nor listed as edited, whether it was edited
// or not, until a --take hands it back.
func TestApplySkillsLeavesEjectedSkills(t *testing.T) {
	owner := t.TempDir()
	if err := os.MkdirAll(filepath.Join(owner, ".aw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ApplySkills(owner); err != nil {
		t.Fatal(err)
	}
	editedSkill := ".claude/skills/aw-workspace-audit/SKILL.md"
	untouched := ".agents/skills/aw-workspace-design/SKILL.md"
	mine := []byte("the team's own audit\n")
	if err := os.WriteFile(filepath.Join(owner, filepath.FromSlash(editedSkill)), mine, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{editedSkill, untouched} {
		if err := EjectSkill(owner, f); err != nil {
			t.Fatal(err)
		}
	}
	changed, edited, err := ApplySkills(owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 0 || len(edited) != 0 {
		t.Errorf("changed %v, edited %v: want neither for ejected skills", changed, edited)
	}
	for _, f := range []string{editedSkill, untouched} {
		if !isEjected(recordedHash(owner, f)) {
			t.Errorf("%s is recorded as %q, want it still ejected", f, recordedHash(owner, f))
		}
	}
	if have, _ := os.ReadFile(filepath.Join(owner, filepath.FromSlash(editedSkill))); string(have) != string(mine) {
		t.Errorf("the ejected skill was overwritten")
	}

	changed, _, err = ApplySkills(owner, editedSkill)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := skillFiles.ReadFile("skills/workspace-audit.md")
	if !slices.Equal(changed, []string{editedSkill}) || recordedHash(owner, editedSkill) != hashOf(want) {
		t.Errorf("--take did not hand the ejected skill back: changed %v", changed)
	}
}

// writeSkill puts body at path under owner, creating its folders.
func writeSkill(t *testing.T, owner, path string, body []byte) {
	t.Helper()
	p := filepath.Join(owner, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

// readiness-audit was shipped and has been retired: shipped.txt still lists it, and Skills does not.
func TestRetiredSkillsComeFromShippedList(t *testing.T) {
	if !slices.Equal(retired(), []string{"readiness-audit"}) {
		t.Errorf("retired() = %v, want [readiness-audit]", retired())
	}
	if !RetiredSkill(".claude/skills/aw-readiness-audit/SKILL.md") || RetiredSkill(".claude/skills/aw-workspace-design/SKILL.md") {
		t.Errorf("RetiredSkill tells a retired skill's file from a current one's wrongly")
	}
	if !slices.Contains(SkillPaths(), ".opencode/commands/aw-readiness-audit.md") {
		t.Errorf("SkillPaths leaves out a retired skill's file, so --take and --eject would refuse it")
	}
}

// A retired skill's file is deleted, with its folder and record, when it holds what aw wrote, even
// with its record lost. An ejected or hand-edited one stays, the edited one listed, until --take.
func TestApplySkillsRetiresSkills(t *testing.T) {
	owner := t.TempDir()
	if err := os.MkdirAll(filepath.Join(owner, ".aw"), 0o755); err != nil {
		t.Fatal(err)
	}
	shippedContent := []byte("a readiness-audit aw shipped\n")
	saved := shippedSkills
	shippedSkills += hashOf(shippedContent) + "  readiness-audit\n"
	t.Cleanup(func() { shippedSkills = saved })

	recordedFile := ".claude/skills/aw-readiness-audit/SKILL.md" // aw wrote it, and recorded it
	lostRecord := ".agents/skills/aw-readiness-audit/SKILL.md"   // aw wrote it; its record was lost
	editedFile := ".opencode/commands/aw-readiness-audit.md"
	writeSkill(t, owner, recordedFile, []byte("recorded\n"))
	if err := recordHash(owner, recordedFile, hashOf([]byte("recorded\n"))); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, owner, lostRecord, shippedContent)
	writeSkill(t, owner, editedFile, []byte("the team's own notes\n"))
	if err := recordHash(owner, editedFile, hashOf(shippedContent)); err != nil {
		t.Fatal(err)
	}

	changed, edited, err := ApplySkills(owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{recordedFile, lostRecord} {
		if _, err := os.Stat(filepath.Join(owner, f)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was not removed", f)
		}
		if !slices.Contains(changed, f) || recordedHash(owner, f) != "" {
			t.Errorf("%s: not listed as changed, or still recorded as %q", f, recordedHash(owner, f))
		}
	}
	if _, err := os.Stat(filepath.Join(owner, ".claude/skills/aw-readiness-audit")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the retired skill's empty folder was left behind")
	}
	if !slices.Equal(edited, []string{editedFile}) {
		t.Errorf("edited = %v, want only %s", edited, editedFile)
	}

	// An ejected one stays, silently.
	if err := EjectSkill(owner, editedFile); err != nil {
		t.Fatal(err)
	}
	if _, edited, err = ApplySkills(owner); err != nil || len(edited) != 0 {
		t.Errorf("an ejected retired skill was listed: %v, %v", edited, err)
	}
	// --take deletes it.
	if _, _, err := ApplySkills(owner, editedFile); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(owner, editedFile)); !errors.Is(err, os.ErrNotExist) || recordedHash(owner, editedFile) != "" {
		t.Errorf("--take did not delete the retired skill and its record")
	}
}

// The daily skill is a folder: Claude Code and Codex get its SKILL.md and guides in their skill
// folders, and Grok and OpenCode read Claude Code's, so no harness gets a command file for it.
func TestDailySkillIsAFolder(t *testing.T) {
	owner := t.TempDir()
	if err := os.MkdirAll(filepath.Join(owner, ".aw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ApplySkills(owner); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{".claude/skills/aw/SKILL.md", ".claude/skills/aw/lanes.md", ".agents/skills/aw/SKILL.md", ".agents/skills/aw/refusals.md"} {
		if _, err := os.Stat(filepath.Join(owner, f)); err != nil {
			t.Errorf("%s was not written: %v", f, err)
		}
	}
	for _, f := range []string{".opencode/commands/aw.md", ".opencode/commands/aw-aw.md", ".claude/skills/aw-aw"} {
		if _, err := os.Stat(filepath.Join(owner, f)); err == nil {
			t.Errorf("%s was written", f)
		}
	}
	if !slices.Contains(SkillPaths(), ".agents/skills/aw/running.md") {
		t.Errorf("SkillPaths leaves out a guide, so --take and --eject would refuse it")
	}
}

// A guide aw no longer ships is retired like a skill, and the skill's folder stays while files
// remain in it.
func TestRetiredGuideLeavesTheSkillFolder(t *testing.T) {
	owner := t.TempDir()
	if err := os.MkdirAll(filepath.Join(owner, ".aw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ApplySkills(owner); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(owner, ".claude/skills/aw/old.md")
	if err := os.WriteFile(old, []byte("old guide\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := recordHash(owner, ".claude/skills/aw/old.md", hashOf([]byte("old guide\n"))); err != nil {
		t.Fatal(err)
	}
	saved := shippedSkills
	shippedSkills += hashOf([]byte("old guide\n")) + "  aw/old\n"
	t.Cleanup(func() { shippedSkills = saved })
	removed, _, err := ApplySkills(owner)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(removed, ".claude/skills/aw/old.md") {
		t.Errorf("removed %v", removed)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the retired guide is still there")
	}
	if _, err := os.Stat(filepath.Join(owner, ".claude/skills/aw/SKILL.md")); err != nil {
		t.Errorf("the skill's folder went with the retired guide: %v", err)
	}
}

// doctor learns of an ejected skill file only when aw ships a version the team has not seen.
func TestNewerThanEjected(t *testing.T) {
	owner := t.TempDir()
	if err := os.MkdirAll(filepath.Join(owner, ".aw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ApplySkills(owner); err != nil {
		t.Fatal(err)
	}
	target := ".claude/skills/aw-workspace-audit/SKILL.md"
	path := filepath.Join(owner, filepath.FromSlash(target))
	if err := os.WriteFile(path, []byte("ours\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EjectSkill(owner, target); err != nil {
		t.Fatal(err)
	}
	if got := NewerThanEjected(owner); len(got) != 0 {
		t.Errorf("just ejected, yet listed: %v", got)
	}
	// A later release ships another version: the record names the one the team saw.
	if err := recordHash(owner, target, ejected+"@"+hashOf([]byte("an older audit\n"))); err != nil {
		t.Fatal(err)
	}
	if got := NewerThanEjected(owner); !slices.Equal(got, []string{target}) {
		t.Errorf("NewerThanEjected = %v, want [%s]", got, target)
	}
	// A record from before versions were kept says nothing about an edited file.
	if err := recordHash(owner, target, ejected); err != nil {
		t.Fatal(err)
	}
	if got := NewerThanEjected(owner); len(got) != 0 {
		t.Errorf("an edited file with no version recorded was listed: %v", got)
	}
	// ...but a file that still holds an older version aw shipped is behind.
	saved := shippedSkills
	shippedSkills += hashOf([]byte("ours\n")) + "  workspace-audit\n"
	t.Cleanup(func() { shippedSkills = saved })
	if got := NewerThanEjected(owner); !slices.Equal(got, []string{target}) {
		t.Errorf("NewerThanEjected = %v, want [%s]", got, target)
	}
}
