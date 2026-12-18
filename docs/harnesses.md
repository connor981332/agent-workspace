# Supported harnesses

`aw` guards a harness through the harness's own hook system. `aw setup` writes the configuration, and
a guard that cannot run refuses the call rather than allowing it.

| Harness | Guarded through | Personal instructions | Notes |
|---|---|---|---|
| Claude Code | `.claude/settings.json` hooks | session-start context | Reads `AGENTS.md` itself from v2.1.277, but only while no `CLAUDE.md` or `CLAUDE.local.md` exists there or above; `aw doctor` warns about one. |
| Codex | `.codex/hooks.json` | session-start context | Asks once to trust a project's hooks. A shell command that needs you comes to you in Codex's approval prompt as `aw approve <code>`, followed by why and the command; approve it and that command runs. A file edit that needs you is refused, and so is anything on a Codex older than 0.131.0. |
| Grok | Claude Code's hook file | session-start context | Asks once to trust the folder (`/hooks-trust`). Notifications from the queue are not shown yet. |
| OpenCode | A plugin, `.opencode/plugins/aw.js` | not yet | A call that needs you comes to you in OpenCode's permission prompt. `aw new` and `aw pair` are not tied to the session they launch. Notifications from the queue are not shown yet. |

A harness without hooks still gets the composed `AGENTS.md`, but nothing guards its calls.

## Adding another harness

A team can add a hooked harness without a new release of `aw`, with a mapping from its payload fields and tool names in `[harnesses.<name>]` of `workspace.toml`, and point its hooks at `bin/aw hook <name> <event>`. A tool the mapping does not list is refused. The [configuration reference](reference/config.md) lists the keys.

When a harness changes its hook format, its adapter refuses calls until a release of `aw` supports the
new format, and the error says so.

## Harness sandboxes

Codex and Claude Code have their own sandboxes. `aw` never turns one on, because that is your choice.
It writes what a sandbox needs if you use one, local to each checkout and kept out of Git:

- `.codex/config.toml`: `sandbox_workspace_write.writable_roots`.
- `.codex/rules/aw.rules`: the rule that makes Codex ask you before `aw approve` runs a command aw
  sent to you. Codex loads it at startup, and only in a project it trusts; without it, those
  commands are refused.
- `.claude/settings.local.json`: `sandbox.filesystem.allowWrite`.

Both list the repositories' Git directories and, in a lane, that lane's worktrees. When the workspace
keeps its state in `.aw/state`, the settings list that directory explicitly. If your team supplies
its own `.codex/config.toml`, `aw` leaves it alone and says what to add.

Start a new lane from the owner terminal with `bin/aw new "purpose" --harness codex`. To return to
an existing lane after its session and any lane shell have exited, use
`bin/aw open <lane> --harness codex` from the owner terminal. These launches pass the lane's writable
roots to Codex at startup. If you start Codex yourself inside `aw new --shell`, Codex relies on its
own configuration. Trust the lane checkout so Codex can load its local settings, and start a fresh
session after changing permission settings.

`aw doctor` inspects the owner's local configuration. Effective permissions depend on the running
harness and the environment that launched it. A managed permission profile or outer sandbox can
keep the resolved project worktree or shared state read-only even when the generated config lists
it. Use the host's approval for the specific operation where available, or start a fresh session
from a terminal with the required access. If the default Go build cache is read-only, set `GOCACHE`
to an absolute path in a writable cache directory for your lane.
