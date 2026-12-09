// Package descriptor is what aw knows about each agent harness, as data: the one list of
// harnesses, and for each, where it keeps its files and how it names its session. Everything that
// treats harnesses differently reads it, so that adding a harness means adding an entry here and its
// launch arguments in harness/launch (plans/architecture.md, phase 3).
//
// It imports only the standard library, so that the hook path and the leaves can read it.
package descriptor

import (
	"fmt"
)

// Descriptor is one harness.
type Descriptor struct {
	// Name is the harness's command, and its name in aw hook, AW_SESSION and [user] harness.
	Name string
	// SessionEnv is the variable through which the harness tells its tool commands their session ID.
	SessionEnv string
	// Markers are other variables whose presence marks a process as running under the harness.
	Markers []string
	// PerSession are further variables the harness sets for its tool commands that belong to that one
	// session, such as its messaging socket. A session started from there must not get them. They are
	// named one by one, since the user's own settings share their prefix.
	PerSession []string
	// HookConfig is the JSON file, relative to the workspace, that aw merges its hook commands into,
	// or "" when the harness runs another's (Grok runs Claude Code's) or loads a plugin instead.
	HookConfig string
	// MatchAll is whether each hook group needs matcher "*" on PreToolUse to see every tool.
	MatchAll bool
	// Plugin is where the harness loads aw's guard from as a plugin, or "".
	Plugin string
	// SandboxFile is where aw writes the harness's writable sandbox roots, relative to a checkout,
	// or "" when the harness has no sandbox aw configures.
	SandboxFile string
	// Dirs are the harness's own directories in a workspace repository. A lane root gets them,
	// because they hold the hooks that confine the lane's agent.
	Dirs []string
	// Settings are paths, relative to any directory, that hold the harness's own settings: a
	// directory ends in "/". A localhost URL in them is a setting, not a port an application uses.
	Settings []string
	// Skill is where aw writes a single-file skill for the harness, with %s for the skill's name, or "".
	Skill string
	// SkillDir is the folder the harness finds skill folders in, each a SKILL.md with the guides
	// beside it, or "" when it reads another harness's: Grok and OpenCode read Claude Code's.
	SkillDir string
	// Instructions is the harness's own instructions file, which it reads instead of AGENTS.md when
	// the file exists, or "". aw never creates it: every harness gets the personal layer at session
	// start (R53).
	Instructions string
}

// all is every harness aw supports, in the order aw suggests them.
var all = []Descriptor{
	{
		Name:       "claude",
		SessionEnv: "CLAUDE_CODE_SESSION_ID",
		Markers:    []string{"CLAUDECODE"},
		PerSession: []string{
			"AI_AGENT", "CLAUDE_CODE_BRIDGE_SESSION_ID", "CLAUDE_CODE_CHILD_NOTES_DIR", "CLAUDE_CODE_CHILD_SESSION",
			"CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_EXECPATH", "CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN",
			"CLAUDE_CODE_SESSION_ATTENDED", "CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS", "CLAUDE_EFFORT", "CLAUDE_PID",
		},
		HookConfig:   ".claude/settings.json",
		MatchAll:     true,
		SandboxFile:  ".claude/settings.local.json",
		Dirs:         []string{".claude"},
		Settings:     []string{".claude/"},
		Skill:        ".claude/skills/aw-%s/SKILL.md",
		SkillDir:     ".claude/skills",
		Instructions: "CLAUDE.md",
	},
	{
		Name:        "codex",
		SessionEnv:  "CODEX_THREAD_ID",
		HookConfig:  ".codex/hooks.json",
		SandboxFile: ".codex/config.toml",
		Dirs:        []string{".codex", ".agents"},
		Settings:    []string{".codex/", ".agents/"},
		Skill:       ".agents/skills/aw-%s/SKILL.md",
		SkillDir:    ".agents/skills",
	},
	{
		Name:       "grok",
		SessionEnv: "GROK_SESSION_ID",
		Dirs:       []string{".grok"},
		Settings:   []string{".grok/"},
	},
	{
		Name:       "opencode",
		SessionEnv: "OPENCODE_SESSION_ID",
		Plugin:     ".opencode/plugins/aw.js",
		Dirs:       []string{".opencode"},
		Settings:   []string{".opencode/", "opencode.json", "opencode.jsonc"},
		Skill:      ".opencode/commands/aw-%s.md",
	},
}

// All is every harness aw supports, in the order aw suggests them.
func All() []Descriptor { return append([]Descriptor(nil), all...) }

// Names are the harnesses' names, in the order aw suggests them.
func Names() []string {
	out := make([]string, len(all))
	for i, d := range all {
		out[i] = d.Name
	}
	return out
}

// Get is the named harness, and whether aw supports it.
func Get(name string) (Descriptor, bool) {
	for _, d := range all {
		if d.Name == name {
			return d, true
		}
	}
	return Descriptor{}, false
}

// SkillPath is where aw writes the named skill for the harness, or "" when it has no skills.
func (d Descriptor) SkillPath(skill string) string {
	if d.Skill == "" {
		return ""
	}
	return fmt.Sprintf(d.Skill, skill)
}
