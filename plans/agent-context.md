# Agent context plan

How an agent in an aw workspace learns to work there. The goal is the experience the Omarchy skill
gives on an Omarchy machine: the agent recognises when a task touches aw, loads what it needs, and
does the right thing the first time. Today aw puts everything into one `AGENTS.md` block that every
session reads in full, writes `CLAUDE.*` files to make Claude Code read it, and its onboarding
skills never look at what the team's own instructions say.

## Status

**State:** FULLY IMPLEMENTED

**Updated:** 2026-12-05

**Branches / MRs:** `plan/agent-context` (#181, this plan). Builds on #179 (merged) and #180
(`feat/retire-readiness-audit`, open), which reduce the onboarding skills to two and retire skills
aw stops shipping. One stacked branch per phase, each against `master`: `feat/agent-context-1`
(#182, Phase 1), `feat/agent-context-2` (#183, Phase 2), `feat/agent-context-3` (#184, Phase 3),
`feat/agent-context-4` (Phase 4).

**Done:** The checks in "To verify first" (results below). Phase 1: aw writes no `CLAUDE.*` file;
the personal layer reaches every harness at session start, with its precedence; `aw setup` removes
the block earlier releases wrote to `CLAUDE.local.md`, in the owner checkout and each lane;
`aw doctor` reports a file that hides `AGENTS.md` and a Claude Code older than v2.1.277; the audit
skill offers to move a team's `CLAUDE.md` into `AGENTS.md`; R52, R53, decisions, sessions and
harnesses docs, and the compose scenarios. Phase 2: the daily skill, named `aw` (owner, 2026-12-05),
a folder of `SKILL.md` and five guides (lanes, running, data, publishing, refusals) written to
`.claude/skills/aw/` and `.agents/skills/aw/`, each file managed and listed in `shipped.txt` as
`aw/<file>`; one line in the framework block that names it; R96 and the
`onboarding/daily-skill` scenario. Phase 3: the framework block is a short core (precedence, the
human's checkout and `bin/aw attach`, the pair session, what a refusal means) and a line naming
the skill and its path; the rest is in the skill; a "This workspace" section of facts composed
from `workspace.toml` (projects, team commands and what they hold, shared resources and how to
wait, each lane's data and how to restore it), at most 8 items a list; the session start context
names the skill, and a lane's says how to finish; the `compose/workspace-facts` scenario.
Phase 4: the six fixes to the onboarding skills; both skills review the instructions agents get,
the design skill in its new step 5 and the audit through it; the project check flags a project's own
`CLAUDE.md`; ejecting a skill records the version aw shipped (`ejected@<hash>`), and `aw doctor`
notes an ejected skill file when this aw ships a newer one, naming the `--take` command; the
`upgrade/ejected-skill-newer` scenario.

**In progress:** Nothing.

**Next step:** The owner reviews and merges #180 to #184 in order, and runs the pending manual
checks below ("Results" and 2.4). Then this plan moves to FULLY VERIFIED.

## Decisions taken

1. **aw never causes a `CLAUDE.md` or `CLAUDE.local.md` to exist,** directly or indirectly. Claude
   Code reads `AGENTS.md` natively from v2.1.277, but only when neither file exists in the working
   directory or above it (https://code.claude.com/docs/en/memory). It does not read
   `AGENTS.local.md` or `AGENTS.override.md`.
2. **The personal layer is injected at session start,** for Claude Code as for every other harness,
   with its precedence stated: the developer's personal instructions win over `AGENTS.md`, and stay
   below what the developer says in the conversation.
3. **`AGENTS.md` stays committed and shared,** holding aw's generated block and the team's
   instructions. A per-person copy made from a committed template was considered and rejected: a
   fresh clone or cloud session would get no instructions, the team would lose a layer it can
   review, every lane would need a copy, and every template change would need a merge per person.
4. **aw does not edit a team's `CLAUDE.md`.** It stops adding `@AGENTS.md` to it. `aw doctor`
   warns that the file hides `AGENTS.md`, and both onboarding skills offer to migrate it into
   `AGENTS.md`, for the human to approve.
5. **Skills can be ejected,** as #179 made work. `aw doctor` notes an ejected skill when aw ships
   a newer version of it, naming the `--take` command that hands it back.
6. **No personal seed file for now.** A committed `.aw/personal.example.md`, copied once into a
   developer's personal file and never synced, stays a possible later step.

## Why

1. **Everything is always on.** The framework block in `AGENTS.md` (`compose.framework`) carries
   every rule for every session, whether or not the task touches aw, and grows with each feature.
2. **Nothing loads on demand.** The only skills aw ships are for onboarding and audit. Daily work
   (lanes, running tests and servers, ports, data, publishing, finishing) has no skill that loads
   when a task needs it.
3. **aw writes `CLAUDE.*` files** to work around Claude Code ignoring `AGENTS.md` (`applyImport`
   and `applyPersonal` in `internal/compose/compose.go`). Native support makes that unnecessary,
   and the files themselves are what switch native support off.
4. **Nobody reviews what the team's instructions say.** `aw doctor` only checks that aw's block is
   current. Text around it can tell agents to make their own worktrees, start servers on fixed
   ports or run raw commands that the workspace now handles differently, and the agent meets a
   refusal it could have avoided.

## Principles

- **What must never be missed is always on.** A skill loads at the agent's discretion, so the
  rules that protect the human's checkout stay in the start context and in `AGENTS.md`, and the
  guards still enforce them.
- **Facts from configuration are generated, not written by hand.** What `workspace.toml` already
  says (projects, team commands, scarce resources, data) is composed by aw, as the list of projects
  a lane checks out on first use already is (`compose.lazyProjects`).
- **Agents propose, the human approves.** Changes to `AGENTS.md`, `.aw/instructions.md` and a
  project's files are offered, never imposed (R63).
- **The hot path stays fast.** Session start context is built in the hook; it must stay within the
  hook budgets in `docs/spec/speed.md`.

## To verify first

These change what the phases build, so they come before code. Each result goes in this plan.

1. **Project `CLAUDE.md` files.** Does a Claude Code session started at a lane root still read the
   workspace's `AGENTS.md` when a project below it has its own `CLAUDE.md`? Does one started inside
   that project's directory read neither? The answer decides whether the project check must flag
   project `CLAUDE.md` files.
2. **Skill triggering.** A draft `aw` skill description, tried on a handful of everyday prompts
   ("run the tests", "start the server", "open a PR", "I need a fresh database") in Claude Code and
   Codex, to see that it loads when it should and not otherwise.
3. **Multi-file skills.** Whether each harness reads topic guides beside `SKILL.md`, as the Omarchy
   skill uses them. opencode composes skills as single command files, which it does not load by
   itself.

### Results (2026-12-05, Claude Code 2.1.337, Codex CLI 0.174.0)

Each check ran with `claude -p` and `codex exec` in throwaway directories under
`~/.cache/aw-tmp`. Claude Code skips instruction files inside a session's scratchpad (its debug log
says so), so a check run from one reports nothing loaded. A `claude -p` nested in another session
also needs `CLAUDE_CODE_CHILD_SESSION` and `CLAUDE_CODE_STARTER_READS_FOLDER_SETTINGS` unset to
behave like a fresh session.

1. **Project `CLAUDE.md`: it matters.** Claude Code 2.1.337 is past v2.1.277. Its `AGENTS.md`
   support is the built-in `cc-plugin-agents-md` plugin.
   - With an `AGENTS.md` at the top and a `CLAUDE.md` in a project below it, a session started at
     the top reads `AGENTS.md`, and not the project's file. This holds whether or not the project
     is its own Git repository.
   - A session started inside the project reads only the project's `CLAUDE.md`, never the
     workspace's `AGENTS.md`.
   - With no `CLAUDE.md` in the project, a session started inside it reads the workspace's
     `AGENTS.md`.
   - An `@../AGENTS.md` line in the project's `CLAUDE.md` did not load it in `-p` mode.

   So a project's own `CLAUDE.md` hides aw's instructions from any session that starts in that
   project. The project check flags it (4.2). Lane sessions start at the lane root, where it does
   no harm.
2. **Skill triggering: it works, with the pointer.** A draft `aw` skill was tried on seven prompts
   in each harness: five everyday tasks ("run the tests", "start the server", "open a PR for this",
   "I need a fresh database", "add a /health route to the app server") and two that are not aw's
   ("what does server.js do?", "explain what a git rebase is").
   - With a line in `AGENTS.md`'s block that names the skill: Claude Code (`.claude/skills/aw/`)
     loaded it for 5 of 5 tasks, and Codex (`.agents/skills/aw/`) for 5 of 5. Neither loaded it
     for the two questions.
   - Without that line, Claude Code loaded it for only 2 of 5.

   So the always-on block names the skill from Phase 2 on, not only after 3.1.
3. **Topic guides: both harnesses read them.** With the skill pointing at `running.md` and
   `lanes.md` beside `SKILL.md`, each holding a check word, Claude Code read the guides with its
   Read tool, and Codex with shell commands. Both repeated the check words.
4. **OpenCode loads skill folders by itself** (checked while starting Phase 2, OpenCode 2.2.6). With
   the same scratch workspace and prompts, `opencode run` loaded the skill from `.claude/skills/aw/`
   and `.agents/skills/aw/` through its own skill tool for 5 of 5 tasks and 0 of 2 questions, and
   read both guides. So the daily skill needs no OpenCode command file, and every harness aw
   supports can load it (3.4).

**Pending manual check for the owner:** the same trigger prompts in an interactive Claude Code
session, and in Grok, which was not checked. Rerun 2 whenever the skill's description changes
(2.4).

## Phase 1: no `CLAUDE.*` files, personal layer at session start

1.1 Drop `Personal: "CLAUDE.local.md"` from Claude Code's descriptor, so `personalContext`
   (`internal/harness/hook.go`) delivers the personal layer to Claude Code too. Open the injected
   text with its precedence (decision 2).

1.2 Remove `applyImport` and `applyPersonal`'s file writing. On the next `aw setup`, aw removes its
   own block from an existing `CLAUDE.local.md`, and deletes the file when nothing else is in it,
   the same rule as retiring a skill. It leaves an `@AGENTS.md` line in a team's `CLAUDE.md` where
   it is: removing it while the file exists would stop Claude Code reading `AGENTS.md`.

1.3 `aw doctor`: a warning when a `CLAUDE.md` or `CLAUDE.local.md` at the workspace root hides
   `AGENTS.md` (a note, not a warning, when it imports `AGENTS.md`), with the fix `aw audit`
   migrates it. A note when Claude Code is older than v2.1.277, read locally with no network.

1.4 Spec: R52, R53, `docs/spec/decisions.md` ("aw creates no `CLAUDE.md`"), `sessions.md`.
   Scenarios: `compose/no-claude-md-unless-needed`, `compose/personal-content-untracked`, and a new
   one for removing aw's block from an old `CLAUDE.local.md`.

## Phase 2: the daily `aw` skill

2.1 A skill for working in an aw workspace, shipped through `ApplySkills` with the same lifecycle
   as the onboarding skills (managed, upgraded, ejectable, retired). Its description is written to
   trigger, as the Omarchy skill's is: it says it is required for changes in an aw workspace and
   lists what a developer actually asks about (lanes, tests, servers, ports, hostnames, databases,
   branches, PRs and MRs, worktrees, finishing, a refusal from aw). Its body is short, with topic
   guides if 3 above allows them: lanes and handoff, running and serving, data, publishing, what a
   refusal means.

2.2 The skill is static, the same in every workspace, so its hashes can live in `shipped.txt`.
   Workspace facts stay out of it (Phase 3.3).

2.3 Name: `aw` (owner, 2026-12-05), in a folder of its own, `.claude/skills/aw/`, as Omarchy's skill
   is. `aw-workspace` read too close to `aw-workspace-design` and `aw-workspace-audit`.

2.4 The trigger check from "To verify first" becomes a recorded manual check, rerun when the
   description changes. Rerun on 2026-12-05 with the shipped `SKILL.md` and guides, in Claude Code
   2.1.337 with the framework block's line naming the skill: it loaded for 5 of 5 tasks and 0 of 2
   questions, and read the guide for each task's topic (`running.md` for tests and servers,
   `data.md` for a fresh database, `publishing.md` for a PR, `lanes.md` for an edit). The scratch
   `AGENTS.md` held the draft's pointer line as well as the shipped one.

## Phase 3: a short always-on core, and generated facts

3.1 Only after Phase 2 ships: shrink the framework block to what must hold before the first edit
   (the checkout belongs to the human; `bin/aw attach` before changing anything; when aw refuses,
   its message says what to do) and a pointer to the skill. The rest moves into the skill.
   Shrinking first would leave agents with less guidance than today.

3.2 The session start context (`startContext`) carries the core with the session's state: in which
   lane, with which role and open notes, or in the owner checkout. Measured on 2026-12-05 from a
   lane with a personal file, 60 calls through the suite's hook helper: 15.4 ms median, against
   17.6 ms on the branch before Phase 1, so no slower. Both include the helper's own process.

3.3 aw composes workspace facts into its `AGENTS.md` block from `workspace.toml`: team commands
   and what each needs, scarce resources and how to wait for them, how data is reset. A size budget
   keeps the block short: each list names at most 8 items and says how many more `workspace.toml`
   has, and a test keeps the core within 1,600 bytes. A lane's data returns only to a named
   snapshot (`bin/aw restore`); providers reset it only when a lane is recycled, so the facts say
   that.

3.4 Harnesses without hooks or skills keep a block that is enough on its own. Decided with the
   owner on 2026-12-05: one short block for everyone, whose line naming the skill also gives its
   path (`.agents/skills/aw/SKILL.md`, with the guides beside it) for an agent whose harness loads
   no skills, and `bin/aw help`. OpenCode 2.2.6 loads the skill by itself (result 4 above), so
   this covers older OpenCode, harnesses a team declares, and other tools that read `AGENTS.md`.

## Phase 4: the onboarding skills

4.1 The six fixes agreed on 2026-12-05:
   1. Design step 3 keeps each decision and its question for the human, and points to
      `bin/aw config explain <key>` for how a key works.
   2. The devcontainer bullet becomes a short decision with a pointer.
   3. The audit drops "since aw 0.5.0…": upgrade advice belongs in the changelog and suggestions.
   4. The audit runs design's step 3 decisions, not only its project check, on a new or changed
      project.
   5. Repeated text (the rehearse rules, the three-way sort, the handoff) is written once where
      possible.
   6. Design step 7 does not assume a permission `aw onboard` granted, and both skills write
      `bin/aw` throughout.

4.2 Both skills review the instructions agents get, outside aw's block: `AGENTS.md`, a `CLAUDE.md`,
   and role instruction files. They look for
   - text that contradicts aw: worktrees or branches made by hand, servers on fixed ports, raw
     `docker compose up`, commits to the default branch, push or merge steps that clash with the
     publication safeguard, older worktree tooling;
   - text that repeats aw's block, which drifts;
   - stale facts: projects, paths and commands that no longer exist;
   - team knowledge aw cannot generate and agents lack, which goes in `.aw/instructions.md`.
   Each is offered to the human as a change. A `CLAUDE.md` is offered as a migration into
   `AGENTS.md` (decision 4). A project's own `CLAUDE.md`, if 1 above shows it matters, is a project
   check finding, offered as a project change. It does matter (result 1), and the change offered is
   an `AGENTS.md` in the project: checked on 2026-12-05, a session started inside a project with its
   own `AGENTS.md` reads that file and the workspace's together.

4.3 `aw doctor` notes an ejected skill that aw ships a newer version of (decision 5). To tell a newer
   version from the team's own edits, `--eject` now records the version aw shipped when the team
   took the file over, as `ejected@<hash>` in `.aw/managed`. A plain `ejected` record, from before,
   is noted only while the file still holds an older version aw shipped. Ejecting it again marks
   the new version as seen and ends the note.

## Out of scope

- The personal seed file (decision 6).
- Instructions inside project repositories, beyond offering changes through the project check.
