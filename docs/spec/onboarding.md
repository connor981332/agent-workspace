# Agentic onboarding

Writing `workspace.toml`, lifecycle hooks and provider settings by hand is the steepest part of
adopting either candidate. The framework ships agent skills that do most of that work, under one
rule: **agents propose, the tool verifies, a human approves.** The binary stays deterministic and is
the authority. Agents only author files that a person reviews.

Approval is not only the review of the finished merge request. aw adapts to the projects as they
are, so where a project already offers several setups (a devcontainer or the host, an in-memory
event bus or real Kafka, opt-in Compose profiles), the design skill asks the human to choose among
them, with the tradeoffs and a recommendation, before it writes any configuration, and records the
choice. A project change is offered as an option with its tradeoff, never assumed: the design
skill's project check sorts each finding into what aw should handle, a real lane problem in the
project, and what to accept with a reason, and only the second becomes a project change, if the
human chooses it.

## Skills as framework content

Skills are written once, in a harness-neutral form, and composed into each harness's skill or
command format the same way `AGENTS.md` is. They are mechanism, so the framework shipping them does
not conflict with shipping no product content (requirement R82). What they produce belongs to the
team.

They can be invoked from any supported harness, or through `aw onboard`.

There are two onboarding skills, workspace-design and workspace-audit, a daily skill, `aw`, for
working in a workspace (R96), `file-issue`, for reporting bugs and feature requests to aw itself,
and `session-review`, an audit of the session's own friction, run when the session ends.
The daily skill is a folder: a short `SKILL.md` and topic guides beside it, which an agent reads
when the task needs them. Claude Code and Codex get it in their
skill folders, and Grok and OpenCode read Claude Code's, so it has no command file. Each of its
files is managed on its own, under `<skill>/<file>` in `skills/shipped.txt`. `AGENTS.md`'s block
names it: without that line, Claude Code loaded it for fewer everyday tasks (plans/agent-context.md,
"To verify first"). A skill aw stops shipping is retired: the next
`aw setup` or `aw upgrade` deletes its files when they hold what aw wrote. A file someone edited
stays until they choose, as for any managed file: `--take` deletes it and `--eject` keeps it as the
team's. `skills/shipped.txt` lists every version aw ever shipped, so the retired skills need no list
of their own. readiness-audit was retired into the design skill's project check.

Run by an agent, `aw onboard` and `aw audit` start no other agent: they do the same setup and checks, and
print the task for the agent that ran them (trust.md, "Bootstrap").

`aw onboard` is the single entry point, for a person and for the agent they work with. Run by a
person, it runs `aw setup`, reports what `aw inspect` finds, and launches the default harness with
the right skill, as a pair session in the owner checkout: the
developer is there, and their review of the diff is the safeguard (AGENTS.md, principle 7). Its
changes stay in the owner checkout, and `aw move-to-lane` gives them a branch and a merge request
when the developer wants one. With `--lane` the agent works in a lane of its own instead. A failure
in the deterministic steps does not end the command: the agent starts with the failure as context,
in the owner checkout if no lane can be created, and decides whether to fix it, skip it or ask.
Nothing has to be committed: a lane's root receives what its commit lacks, as copies that do not
count as the lane's work until they are changed. With `--lane --without-other-hooks`, hooks that
are not aw's are left out of the onboarding lane, and the agent decides whether the workspace keeps
them, because another system's guard can refuse everything in a lane.

## Facts first: `aw inspect`

`aw inspect --json` gathers what can be found deterministically, quickly and the same way every time,
so the agent reasons from facts instead of spending time rediscovering the repositories:

- Projects, their stacks and package managers, and their lockfiles.
- Dev server commands and the ports they use, from package scripts, `Procfile`s, Compose files and
  framework configuration.
- Hardcoded `localhost:<port>` and `127.0.0.1:<port>` references.
- Environment variables each project reads.
- Database, cache, queue and object storage configuration, and whether names can vary by environment.
- Existing devcontainer and Compose definitions.
- Test, lint and build commands.
- Mobile targets (Gradle Android projects, Xcode projects).

## The workspace-design skill

Prompt, in spirit: *examine the projects in this workspace, decide where agents contend for
resources, and design the lanes, queues and hooks.*

For each project, the agent decides and explains:

- Whether lanes get a worktree or run the owner checkout with lane settings.
- Which servers exist, which are scarce, and how they group into resources with what capacity,
  preemption and time limits.
- Which data needs a provider, and which template or snapshot it starts from.
- Which lifecycle hooks are needed, and writes them.
- Which team commands exist, and what each needs.
- Which token resources exist (emulators, simulators, browsers).

It writes `workspace.toml`, the hook scripts and `docs/workspace-design.md`, which records each
decision and the reason, in the style of a decisions document.

### Reviewing the instructions agents get

Both skills review the instructions outside aw's generated block: `AGENTS.md`, a `CLAUDE.md` at the
workspace root, `.aw/instructions.md` and each role's instructions file. They look for text that
contradicts aw (worktrees or branches made by hand, servers on fixed ports, raw `docker compose up`,
commits to the default branch, push or merge steps that clash with the publication safeguard),
text that repeats aw's block or skill, stale facts, and team knowledge agents lack, which goes in
`.aw/instructions.md`. Each is offered to the human as a change. A `CLAUDE.md` at the root is
offered as a move into `AGENTS.md`: aw never edits it (R52).

### Checking the projects

The design skill also checks each project's own code. Prompt, in spirit: *what goes wrong in this
project when several copies run side by side, one per lane?*

Findings, each with its fix:

- Ports that cannot be set from the environment.
- Database names that do not vary per lane.
- Fixed Redis databases, queue names, bucket names or file storage paths.
- Browser cookies scoped to `localhost`, which collide across lanes on different ports. The fix is
  the lane hostname (`AW_HOSTNAME`).
- Idempotency keys for external providers that can repeat across restored snapshots.
- Secrets read in ways that break through links, or printed in logs.
- Absolute paths that differ between host and container.
- A `CLAUDE.md` in the project, which a Claude Code session started inside the project reads
  instead of the workspace's `AGENTS.md` (plans/agent-context.md, "To verify first"). The project
  change is an `AGENTS.md` in the project, which Claude Code reads together with the workspace's.

Each finding goes into one of three groups: a gap in aw, reported as a request for aw; a real lane
problem in the project, offered as an option with its tradeoff; or accepted, in the project's
`accepted_findings` with the reason. The project changes the human chooses are proposed as a change
set: the same branch in each affected project, linked merge requests and a merge order. They can be
handed to the implementer role.

Every finding that a program can check becomes part of `aw doctor --projects`, and the most
important ones become lane guards, so a fixed problem stays fixed and old branches that predate the
fix are refused.

## Verification: `aw rehearse`

Proposals are checked before anyone reviews them:

1. `aw config validate` and `aw doctor`.
2. `aw rehearse` creates two lanes at the same time, runs their setup, starts their servers, then
   checks that the lanes do not collide: different ports and hostnames, different database names,
   different Redis databases and buckets, no write into the owner checkout, no shared temporary
   files. It runs each project's smoke command if one is declared, and says how long each
   repository's own post-checkout hook took, since every lane runs it.
3. It recycles one lane as the warm pool would (resetting its branches, `aw sweep --apply`, a new
   claim that sets it up again). A lane sweep would keep, such as one whose setup leaves a file
   nothing declares `generated`, is reported: real lanes like it would never be recycled. The
   report names the `aw config generated add` command that declares it, for review.
4. It tears both lanes down and confirms nothing is left: no worktrees, branches, databases,
   processes or containers.

With a lane, or from inside one, `aw rehearse` tests that lane's proposal without touching the owner:
it builds a throwaway copy of the workspace under `.worktrees/rehearsal-*`, from the lane's heads and
uncommitted changes, with its own namespace, a port offset and its own containers, and removes it
afterwards. aw can only move what it names, so it refuses to start when a Compose file or script fixes a
host port, a shared network or a real Compose project; those read `AW_PORT_<n>`, `AW_INFRA_NETWORK` and
`AW_INFRA_PROJECT`, which a rehearsal sets, with the real value as the default. The agent onboarding a workspace may run it for its own lane, and so needs no human for
the loop: `aw onboard` adds an allow rule for exactly `bin/aw rehearse` to the lane's own gitignored
`.claude/settings.local.json`, because a harness's permission check cannot see aw's isolation.

The skill iterates until rehearsal passes, then stops and reports.

## Review and commit

A person reviews the output, because lifecycle hooks run with the user's privileges (requirement
R63). In a pair session that is the developer reviewing the diff in the owner checkout; a branch and
a merge request at the team level follow when they move the work to a lane, or when the agent
worked in one (`--lane`). A workspace that is not a Git repository has no diff to review, so the agent
goes through the files with the developer.

## Auditing the workspace

`aw audit` revisits a configuration that already exists (requirement R95). The workspace-audit skill
compares it with the repositories as they are now, such as a newly added project, a new server or a
new dependency on a database, and with what the running aw can do that the aw it was written for
could not. This is the documented path for adding repositories later (requirement R13).
`aw onboard --review` starts the same audit.

It is a conversation, not a report. The agent opens with a short brief, ranked by what each change
would gain, discusses it with the developer, and changes nothing until they agree. Then it applies
only what was agreed, in a lane, and the result goes through review like the design.

The deterministic part comes from aw, so the agent judges rather than searches:

- `[workspace] audited_with` records the aw version that last designed or audited the
  configuration. Both skills set it.
- `aw changelog` lists what changed in aw since then, and its `--json` names the configuration keys
  each item mentions.
- `aw doctor` lists suggestions: patterns that a newer aw offers an alternative to, each citing the
  version that introduced it. They are advisory and never fail the doctor.
- `[audit] declined` records the suggestions the team declined, with the reason. One comes back
  only when a newer aw changes the rule behind it, and the agent does not reopen a decision recorded
  in `docs/workspace-design.md` unless a changelog item changed what it rested on.

`aw inspect --json` carries all of these, and `aw upgrade` mentions `aw audit` when the versions it
skipped touch keys the workspace sets, or aw has suggestions.

This audits the workspace's configuration and the instructions agents get. A project that is new,
or whose servers, storage or setup changed, gets the design skill's decisions and its project check,
as if it were being designed. The audit refers to the design skill for what both do (the project
check and its three groups, the review of instructions, rehearsing, the handoff), so that each is
written once.
