// Package sandbox configures the sandboxes of the harnesses that have one, so that a lane's agents
// can write exactly the lane, the state directory and the repositories' Git directories (plan risk
// 7). The paths are this machine's, so the files are local to a checkout and never committed. aw
// does not turn a sandbox on: that stays the user's choice.
package sandbox

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connor981332/agent-workspace/internal/harness/descriptor"
	"github.com/connor981332/agent-workspace/internal/workspace"
	"github.com/pelletier/go-toml/v2"
)

// Paths of the two files, relative to a lane root or the owner checkout: the SandboxFile of Claude
// Code and of Codex, whose formats this package writes.
var (
	ClaudeFile = sandboxFile("claude")
	CodexFile  = sandboxFile("codex")
)

// CodexRulesFile is the Codex rule that makes it ask the human before aw approve runs a call aw's
// hook sent to the human (internal/harness/approval.go). It names this checkout's own aw, so it is
// local like the sandbox files. Codex loads it at startup, and only in a project it trusts.
const CodexRulesFile = ".codex/rules/aw.rules"

// Files are the files aw may leave in a lane root: the sandbox files and Codex's rule.
var Files = func() []string {
	var out []string
	for _, d := range descriptor.All() {
		if d.SandboxFile != "" {
			out = append(out, d.SandboxFile)
		}
	}
	return append(out, CodexRulesFile)
}()

func sandboxFile(harness string) string {
	d, _ := descriptor.Get(harness)
	return d.SandboxFile
}

const codexMarker = "# Managed by aw: this checkout's sandbox roots."

// Result says what happened to one file.
type Result struct {
	Path    string `json:"path"`
	Changed bool   `json:"changed"`
	Note    string `json:"note,omitempty"` // why aw left it alone
}

// Install writes both harnesses' writable paths in root, and Codex's rule for the workspace whose
// owner checkout is owner. Claude Code's file is merged, keeping everything else in it. Codex's are
// aw's own, and ones that a person wrote are left alone.
func Install(root, owner string, writable []string) ([]Result, error) {
	return InstallWithDirs(root, owner, writable, nil)
}

// InstallWithDirs is Install, and also lists dirs as Claude Code's additional directories, which
// it may read and write without asking. The owner checkout lists each project's .worktrees
// directory: Claude Code reads a worktree session's local settings from the main checkout, so this
// one entry covers every lane, including a worktree made after the session started (settings
// reload while a session runs). Unlike --add-dir, a directory listed in settings grants file access
// only and loads none of its configuration, so Claude Code does not ask to trust its repository
// (plans/dogfood-0.4.md, "The trust experiment").
func InstallWithDirs(root, owner string, writable, dirs []string) ([]Result, error) {
	writable = slices.Compact(slices.Sorted(slices.Values(writable)))
	c, err := installClaude(root, slices.Concat(writable, dirs))
	if err != nil {
		return nil, err
	}
	x, err := installCodex(root, writable)
	if err != nil {
		return nil, err
	}
	r, err := installCodexRules(root, owner)
	if err != nil {
		return nil, err
	}
	return []Result{c, x, r}, nil
}

const codexRulesMarker = "# Managed by aw: Codex asks you before aw runs a call its guard sent to you."

// CodexRulesText is the rule for the workspace whose owner checkout is owner: Codex asks before each
// run of its aw approve.
func CodexRulesText(owner string) []byte {
	return []byte(codexRulesMarker + " aw setup and lane creation rewrite it.\n\n" +
		"prefix_rule(\n" +
		"    pattern = [" + strconv.Quote(filepath.Join(owner, "bin", "aw")) + ", \"approve\"],\n" +
		"    decision = \"prompt\",\n" +
		"    justification = \"aw: this call needs your decision; the words after the code say why, and the command that runs if you approve\",\n" +
		")\n")
}

func installCodexRules(root, owner string) (Result, error) {
	res := Result{Path: CodexRulesFile}
	path := filepath.Join(root, filepath.FromSlash(CodexRulesFile))
	want := CodexRulesText(owner)
	old, err := os.ReadFile(path)
	switch {
	case err == nil && bytes.Equal(old, want):
		return res, nil
	case err == nil && !bytes.HasPrefix(old, []byte(codexRulesMarker)):
		res.Note = "someone else's file, so aw left it alone: Codex will not ask you about calls aw sends to you, and refuses them instead"
		return res, nil
	case err != nil && !os.IsNotExist(err):
		return res, err
	}
	res.Changed = true
	return res, workspace.WriteFile(path, want)
}

func installClaude(root string, writable []string) (Result, error) {
	res := Result{Path: ClaudeFile}
	path := filepath.Join(root, filepath.FromSlash(ClaudeFile))
	settings := map[string]any{}
	old, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(old, &settings); err != nil {
			res.Note = fmt.Sprintf("it is not valid JSON (%v), so aw left it alone", err)
			return res, nil
		}
	} else if !os.IsNotExist(err) {
		return res, err
	}
	sb, _ := settings["sandbox"].(map[string]any)
	if sb == nil {
		sb = map[string]any{}
	}
	fs, _ := sb["filesystem"].(map[string]any)
	if fs == nil {
		fs = map[string]any{}
	}
	have, _ := fs["allowWrite"].([]any)
	for _, w := range writable {
		if !slices.Contains(have, any(w)) {
			have = append(have, w)
		}
	}
	fs["allowWrite"] = have
	sb["filesystem"] = fs
	settings["sandbox"] = sb
	// A lane root reaches each project through a link to a worktree outside it, and Claude Code asks
	// about every path that resolves outside its working directory.
	perms, _ := settings["permissions"].(map[string]any)
	dirs, _ := perms["additionalDirectories"].([]any)
	before := len(dirs)
	for _, w := range writable {
		if filepath.Base(w) != ".git" && !slices.Contains(dirs, any(w)) {
			dirs = append(dirs, w)
		}
	}
	if len(dirs) > before {
		if perms == nil {
			perms = map[string]any{}
		}
		perms["additionalDirectories"] = dirs
		settings["permissions"] = perms
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(settings); err != nil {
		return res, err
	}
	if bytes.Equal(old, buf.Bytes()) {
		return res, nil
	}
	res.Changed = true
	return res, workspace.WriteFile(path, buf.Bytes())
}

func codexText(writable []string) []byte {
	quoted := make([]string, len(writable))
	for i, w := range writable {
		quoted[i] = strconv.Quote(w)
	}
	return []byte(codexMarker + " aw setup and lane creation rewrite it.\n\n[sandbox_workspace_write]\nwritable_roots = [" + strings.Join(quoted, ", ") + "]\n")
}

func installCodex(root string, writable []string) (Result, error) {
	res := Result{Path: CodexFile}
	path := filepath.Join(root, filepath.FromSlash(CodexFile))
	want := codexText(writable)
	old, err := os.ReadFile(path)
	switch {
	case err == nil && bytes.Equal(old, want):
		return res, nil
	case err == nil && !bytes.HasPrefix(old, []byte(codexMarker)):
		res.Note = "someone else's file, so aw left it alone: add these to sandbox_workspace_write.writable_roots: " + strings.Join(writable, ", ")
		return res, nil
	case err != nil && !os.IsNotExist(err):
		return res, err
	}
	res.Changed = true
	return res, workspace.WriteFile(path, want)
}

// Remove deletes what aw wrote in a lane root that is going away or being recycled. Claude Code's
// file there is aw's own, because a lane root's copy is untracked and aw made it.
func Remove(root string) {
	os.Remove(filepath.Join(root, filepath.FromSlash(ClaudeFile)))
	if old, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(CodexFile))); err == nil && bytes.HasPrefix(old, []byte(codexMarker)) {
		os.Remove(filepath.Join(root, filepath.FromSlash(CodexFile)))
	}
	if old, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(CodexRulesFile))); err == nil && bytes.HasPrefix(old, []byte(codexRulesMarker)) {
		os.Remove(filepath.Join(root, filepath.FromSlash(CodexRulesFile)))
	}
	for _, f := range slices.Backward(Files) { // deepest last in Files: .codex/rules before .codex
		for dir := filepath.Dir(filepath.FromSlash(f)); dir != "."; dir = filepath.Dir(dir) {
			os.Remove(filepath.Join(root, dir)) // only if empty
		}
	}
}

// Ours lists, for checking what ignored files a lane root holds, the sandbox files and any of their
// directories that hold nothing else: Git reports a wholly ignored directory as one entry.
func Ours(root string) []string {
	out := slices.Clone(Files)
	for _, f := range Files {
		for dir := filepath.Dir(f); dir != "."; dir = filepath.Dir(dir) {
			if !slices.Contains(out, dir+"/") && onlyOurs(root, dir) {
				out = append(out, dir+"/")
			}
		}
	}
	return out
}

// onlyOurs reports whether the directory dir (slash-separated, under root) holds nothing but files
// in Files, and directories that do the same.
func onlyOurs(root, dir string) bool {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
	if err != nil || len(entries) == 0 {
		return false
	}
	for _, e := range entries {
		rel := dir + "/" + e.Name()
		if e.IsDir() && !onlyOurs(root, rel) || !e.IsDir() && !slices.Contains(Files, rel) {
			return false
		}
	}
	return true
}

// AddClaudeDirs lists dirs as additional directories in Claude Code's settings in root, if that file
// exists: aw setup creates it, and a claim only fills in what an older aw left out, never creating
// a file in the owner checkout on its own.
func AddClaudeDirs(root string, dirs []string) error {
	if len(MissingDirs(root, dirs)) == 0 {
		return nil
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(ClaudeFile))); err != nil {
		return nil
	}
	_, err := installClaude(root, dirs)
	return err
}

// MissingDirs reports the directories Claude Code's settings in root do not list as additional
// directories, for aw doctor.
func MissingDirs(root string, dirs []string) []string {
	data, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(ClaudeFile)))
	var settings struct {
		Permissions struct {
			AdditionalDirectories []string `json:"additionalDirectories"`
		} `json:"permissions"`
	}
	json.Unmarshal(data, &settings) //nolint:errcheck // an unreadable file lists nothing
	var out []string
	for _, d := range dirs {
		if !slices.Contains(settings.Permissions.AdditionalDirectories, d) {
			out = append(out, d)
		}
	}
	return out
}

// CodexListsWritableDir checks the local declaration used by doctor. The effective
// permissions depend on Codex's trust, selected profile and any outer sandbox.
func CodexListsWritableDir(root, dir string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(root, CodexFile))
	if err != nil {
		return false, err
	}
	var cfg struct {
		WorkspaceWrite struct {
			Roots []string `toml:"writable_roots"`
		} `toml:"sandbox_workspace_write"`
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return false, err
	}
	for _, writable := range cfg.WorkspaceWrite.Roots {
		if !filepath.IsAbs(writable) {
			continue
		}
		rel, err := filepath.Rel(writable, dir)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true, nil
		}
	}
	return false, nil
}

// Exclude keeps the files out of Git in every worktree of the repository at dir, through the
// exclude file they share, which no commit carries.
func Exclude(dir string) error {
	patterns := make([]string, len(Files))
	for i, f := range Files {
		patterns[i] = "/" + f
	}
	return workspace.Exclude(dir, patterns...)
}

// RehearseCommand is the one command aw onboard lets its lane's agent run without a prompt.
const RehearseCommand = "bin/aw rehearse"

const rehearseRule = "Bash(" + RehearseCommand + ")"

// AllowRehearse adds or removes the rule in a lane's own Claude Code settings. A harness's permission
// check cannot see that a rehearsal is isolated, and the onboarding loop depends on running it. The
// file is aw's, untracked and local to the lane, so the grant ends with the lane.
func AllowRehearse(root string, allow bool) error {
	path := filepath.Join(root, filepath.FromSlash(ClaudeFile))
	old, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) && !allow {
			return nil
		}
		if !os.IsNotExist(err) {
			return err
		}
	}
	settings := map[string]any{}
	if len(old) > 0 {
		if err := json.Unmarshal(old, &settings); err != nil {
			return nil // not valid JSON: Install has already said it left this file alone
		}
	}
	perms, _ := settings["permissions"].(map[string]any)
	rules, _ := perms["allow"].([]any)
	has := slices.Contains(rules, any(rehearseRule))
	if has == allow {
		return nil
	}
	if allow {
		if perms == nil {
			perms = map[string]any{}
		}
		rules = append(rules, rehearseRule)
	} else {
		rules = slices.DeleteFunc(slices.Clone(rules), func(r any) bool { return r == any(rehearseRule) })
	}
	if len(rules) == 0 {
		delete(perms, "allow")
	} else {
		perms["allow"] = rules
	}
	if len(perms) == 0 {
		delete(settings, "permissions")
	} else {
		settings["permissions"] = perms
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(settings); err != nil {
		return err
	}
	return workspace.WriteFile(path, buf.Bytes())
}
