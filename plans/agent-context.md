# Agent context plan

How an agent in an aw workspace learns to work there. The goal is the experience the Omarchy skill
gives on an Omarchy machine: the agent recognises when a task touches aw, loads what it needs, and
does the right thing the first time. Today aw puts everything into one `AGENTS.md` block that every
session reads in full, writes `CLAUDE.*` files to make Claude Code read it, and its onboarding
skills never look at what the team's own instructions say.

## Status

**State:** DRAFT

**Updated:** 2026-12-05

**Branches / MRs:** `plan/agent-context` (this plan). Builds on #179 (merged) and #180
(`feat/retire-readiness-audit`, open), which reduce the onboarding skills to two and retire skills
aw stops shipping.

**Done:** Nothing yet. The decisions below were taken with the owner on 2026-12-05.

**In progress:** Nothing.

**Next step:** The owner reviews this plan. Then the checks in "To verify first", then Phase 1.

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

2.3 Name: open. `aw-workspace` reads too close to `aw-workspace-design` and `aw-workspace-audit`.

2.4 The trigger check from "To verify first" becomes a recorded manual check, rerun when the
   description changes.

## Phase 3: a short always-on core, and generated facts

3.1 Only after Phase 2 ships: shrink the framework block to what must hold before the first edit
   (the checkout belongs to the human; `bin/aw attach` before changing anything; when aw refuses,
   its message says what to do) and a pointer to the skill. The rest moves into the skill.
   Shrinking first would leave agents with less guidance than today.

3.2 The session start context (`startContext`) carries the core with the session's state: in which
   lane, with which role and open notes, or in the owner checkout.

3.3 aw composes workspace facts into its `AGENTS.md` block from `workspace.toml`: team commands
   and what each needs, scarce resources and how to wait for them, how data is reset. A size budget
   keeps the block short.

3.4 Harnesses without hooks or skills (opencode loads no skill by itself) keep a block that is
   enough on its own. Decide whether that means a longer block for everyone or a pointer to
   `bin/aw help`.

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
   check finding, offered as a project change.

4.3 `aw doctor` notes an ejected skill that aw ships a newer version of (decision 5).

## Out of scope

- The personal seed file (decision 6).
- Instructions inside project repositories, beyond offering changes through the project check.
