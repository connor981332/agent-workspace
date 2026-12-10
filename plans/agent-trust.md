# Agent trust: sorting aw's rules into the new tiers

## Status

- **State:** PARTIALLY IMPLEMENTED
- **Updated:** 2026-12-10
- **Branches / MRs:** `docs/agent-principles` (#186, merged: the principles, `docs/spec/trust.md` and
  this plan); `fix/move-to-lane-ignored-worktrees` (#193, merged: a bug found on the way);
  `feat/agent-trust-1` (#194, merged: Phase 1); `feat/agent-trust-2` (#195, merged:
  Phase 2); `feat/agent-trust-3` (#196, merged: Phase 3); `feat/agent-trust-4` (#197, merged: Phase 4);
  `feat/agent-trust-5` (#198, merged: Phase 5); `feat/agent-trust-6` (#199, merged: Phase 6);
  `feat/agent-trust-7` (Phase 7). Nothing is merged or released without the owner's word.
- **Done:** principles revised; every default rule and owner-only command sorted; the owner's
  decisions recorded ("Decisions" below); Phases 1 to 6 implemented, and Phase 7's
  prompt, guide and installer, with what they found in "Phase 1: findings" to "Phase 7: findings"
- **In progress:** Phase 7's review
- **Next step:** the rest of Phase 7, once its pull request is merged: a release (0.9.0) with the
  owner's word, then the owner's own end-to-end check, giving the prompt to a new session in a
  directory of repositories. The website quoting the prompt is left for the site's own work. A pull request that touches the hook's packages needs a
  "Hot path" section in its description, or CI's lint job fails.

The principles are in agent-workspace's `AGENTS.md` (principles 2, 3, 4 and 8) and in
`docs/spec/trust.md`, which says what earns each tier. This plan applies them to every rule aw
has today. It covers aw's own defaults only: the opt-in safeguards, team guards and roles keep
the tier the team chose.

## What the survey found

The tier machinery is already there and mostly right. dogfood-0.3 (Phase 6) introduced the five
tiers, and most of what aw stops today already *asks* instead of refusing. The friction comes from
four places, and each is a default rather than the machinery:

1. **The owner checkout's default.** `owner_sessions = "normal"` plus the framework core in
   `AGENTS.md` ("Before changing anything, run `bin/aw attach`") puts every session the human
   starts in their own checkout on the redirect tier for its first write. That is the pairing
   story: the agent does what it is told, ends up in a lane, and the human's setup changes under
   them. Principle 7 ("when the human is present, their review is the safeguard") already says
   otherwise.
2. **The bootstrap gap.** The hook asks for owner-only commands, and once a workspace has hooks
   the CLI trusts that (`unguardedAgent`, `internal/cli/pair.go:47`). Before hooks exist, nothing
   could have asked, so the CLI refuses `init`, `setup`, `onboard` and `add` outright. That is
   exactly the moment onboarding needs them.
3. **Fail closed in lanes.** A path, directory or option aw cannot determine is a hard stop in a
   lane (`computedRule`, `pathsRule`, `gitRule`'s unknown options). The human could judge these at
   a glance.
4. **Harnesses that cannot ask.** Codex and OpenCode turn every ask into "ask the human to run it
   themselves", which is the relay principle 2 now calls a bug.

## Decisions

The owner settled the open questions on 2026-12-08:

1. **Lanes follow their work, not one branch.** An agent may split a task into several branches
   in one lane, the way a person splits a ticket into three. A lane owns every branch it creates,
   and aw tracks, hands off and proves merged all of them. Creating, switching and renaming
   branches in a lane is silent. Updating a branch the lane did not create (another lane's, the
   owner's) stays refused by the `reference-transaction` hook, because that is someone else's work.
2. **Agents can coordinate other agents.** A session in the owner checkout can act as a foreman:
   it starts lanes, follows their progress, winds finished ones down and hands work between them.
   It has more authority than a lane session, and lane sessions have less: they do their own work.
   `aw new`, `open`, `resume`, `park`, `unpark`, `finish`, proof-based `sweep --apply` and
   discarding a lane with no live session are silent for the owner checkout's session, and a
   warning for a lane session, which can ask the human in the conversation or go ahead when it
   judges that right. This must work from an agent's shell (Phase 4).
3. **The pair default applies to existing workspaces too.** `aw upgrade` moves
   `owner_sessions = "normal"` to the new default and says so in the changelog. Anyone who wants
   the old behavior sets `"lane"`.
4. **Onboarding works in place, and the workspace need not be a Git repository.** The proposal is
   made in the owner checkout and reviewed there, with or without Git; a branch is an option, not the
   result. aw tells the human when the workspace is not a repository, what that costs, and that it
   recommends one, without requiring it. (Decided during Phase 1: the original acceptance asked for a
   lane branch from a folder that has no repository to branch.)
5. **Harnesses that cannot ask use their own approval mechanism** (option 3 under "Harnesses that
   cannot ask"), and **an automatic approval the person turned on counts as theirs**: OpenCode's
   `--auto` and Codex's automatic reviewer answer the prompt in their place, without showing them
   (decided during Phase 5, 2026-12-10).

## Phase 1: findings

- **Claude Code applies hooks installed during a session** (checked with 2.1.337, `-p` and
  interactive; its settings documentation says so too). A child process wrote `.claude/settings.json`
  in a repository that had no `.claude/`. The hook ran for later calls in the same session: a call
  under 2 seconds after the write was missed in `-p`, and the first call, 3 seconds after, was caught
  interactively. `deny` refused and `ask` prompted in place. `SessionStart` does not run for that
  session, so it never gets aw's start context. Not checked: Codex, Grok and OpenCode.
- So the session that runs the first setup is recorded as a pair session before the hooks are
  written, and setup tells it to read `AGENTS.md`.
- **Trial with a real session.** Claude Code (Sonnet, `-p`), given a folder of two repositories and told
  to run `aw init` and `aw onboard`, reached a rehearsed configuration. The first try did not: it wrote
  an unknown key, and aw refused the edit that would have fixed it. The pair session's part of
  Phase 3's "invalid configuration" row was brought forward for that.
- Brought forward from Phase 4's table, because onboarding needs them: `aw rehearse`, and `aw setup`
  after setup (a note; `--containers` still asks).
- **Found and left for later:**
  - An agent has no reference of the configuration keys in a workspace: `docs/reference/config.md` is in
    this repository only, and `aw config explain` refuses a table that is not configured yet. The trial
    found the keys by validating drafts with wrong ones. Worth fixing before Phase 7.
  - `aw rehearse <lane>` fails with "these projects are not cloned" when the lane has not checked out
    every project. Rehearsing in the owner checkout is not affected.
  - `aw doctor` says `core.hooksPath was changed` in a workspace reached through a symlink: setup
    records the resolved path, and doctor compares the other. `aw setup`, the fix it names, does not
    clear it.

## Phase 2: findings

- **Pair by default is worked out, not recorded** (`sessions.Paired`): the session started in the owner
  checkout, and holds no lane. The old `owner_sessions = "pair"` applied to any session without a lane,
  so an `aw new` session whose lane was recycled would have become one. It no longer does.
- **The default gives everything a granted pair session has**, as the tables below say ("Pair" runs all
  of them). Until Phase 4 that includes discarding a lane a live session holds, which `trust.md`
  ("Coordinating agents") leaves with the human. Phase 4 has to make that a question for pair sessions
  too, before the release that carries Phases 1 to 4.
- **`"normal"` is read as `"pair"`** wherever it still stands, since a teammate's individual file is not
  `aw upgrade`'s to edit. `aw upgrade` removes it from `workspace.toml`. The configuration schema stays 1.
- **The notes come from a record of writes** (state schema 16, `state.RecordWrites`). A file changed by a
  program aw cannot read, such as a formatter or a script, is not in it. A write costs the hook about
  0.5 to 0.7 ms more; a read, nothing.
- **Left for Phase 4:** `refuseAgent` still refuses a pair session the human's commands where aw's hooks
  are not installed.
- **For the release notes** (the changelog is written in the release's pull request): the new default is a
  breaking change, and `owner_sessions = "lane"` is the way back.

## Phase 3: findings

- **A question must not hide a refusal.** The rules stopped at the first value they could not read, which
  was safe while that refused. Now the rest of the command is checked too: `rm $X <the owner's file>` and
  `git -ccore.hooksPath=$X` are still refused.
- **Questions cost attention**, most of all from lanes working alone, which used to rewrite a refused
  command by themselves. So the agent is told how to avoid the question. Claude Code 2.1.337 passes a
  hook's `additionalContext` to the agent along with an `ask` (checked with `-p`, where an `ask` is a
  refusal). Grok's contract has no such field. Worth watching once lanes are in daily use: if `$VAR` paths
  ask too often, reading more of them is the fix, not a lower tier.
- **Codex and OpenCode** get the rewrite as the fix, not "ask the human to run it themselves", so for
  these rows Phase 5 has no relay left to remove.
- **Team guards that deny** still refuse a write aw cannot read, since it could be to a guarded file and
  the tier is the team's.
- **The hook is close to its 8 ms p99 budget**, so CI's `bench (ubuntu-24.04)` job fails on slower machines
  without a regression: on #195 `hook` had a p50 of 7.58 ms against master's 7.47 ms, and `ref-hook` 7.38
  against 7.41. Compare the p50s before treating a failure as real. The benchmark does not cover a call
  that writes a file, which costs 0.5 to 0.7 ms more since Phase 2.
- **A broken configuration, from a lane:** the broken file is the owner checkout's, so a lane's fix to it is
  a question, approved in place. Its own copy is free to edit.

## Phase 4: findings

- **Which branches are a lane's** is recorded by the ref hook (state schema 17, `lane_branches`), before Git
  commits a new one. The hook never sees a rename's new name, so that comes from the branch's reflog; with
  the reftable backend a rename shows no branch update at all, and aw reads it when it next looks. A copy
  shows the hook nothing, so `git branch --copy` in a lane is redirected to `git switch -c`.
- **Older Git (2.34, 2.39) deletes a packed branch in two transactions**, and asks the hook about each. The
  lane no longer owns the branch after the first, so deleting a branch that is not there is allowed.
- **A refused forced rename** (`git branch -M own theirs`) makes Git stop halfway, with the lane's branch
  gone. It is redirected before Git runs, and the hook's own refusal names the command that restores it.
- **The pair default and discard:** a pair session is now asked before it discards a lane that a running
  session holds, as Phase 2 left for this phase. That is its only new question.
- **Rows the table did not settle**, kept as they were: `aw sweep --retry`, and `aw discard --force` outside a
  pair session. The table's reason for a silent discard is the archive, and `--force` loses uncommitted
  work, which no archive has.
- **`aw containers up` is always a note.** The hook cannot ask Docker who uses a container, and need not: the
  command leaves one in use alone and replaces only an idle one.
- **Without aw's hooks** nobody could be asked, so a pair session runs the human's commands there except
  `aw delegate`, `aw pair` and discarding a held lane.
- **Starting a session from an agent** always uses the multiplexer: the configured one, or the one the agent
  already runs inside. With neither it refuses. The plan's other option, a headless harness, is not built:
  nobody could see it or answer its questions. **This touches one-prompt onboarding:** a person with no
  multiplexer cannot have an agent start lanes for them, so Phase 7's guide should offer to set one.
- **The new session must not inherit the caller's identity.** A multiplexer's server may carry the harness's
  session variables, so they are unset for it. A brief over 6,000 bytes goes in a file in the lane's state
  directory, since tmux refuses a long command. Checked with real tmux and Claude Code 2.1.337 (`-p`), which
  had also passed on its messaging socket and token: those variables are listed by name in the harness's
  descriptor (`PerSession`), so a new Claude Code release may add one to it.
- **When the multiplexer fails**, the lane is let go and `aw open` is named; before, a session that never ran
  went on holding it. With both Herdr and Herdr Core installed, aw uses the one this terminal belongs to.
- **A new session can stop before its first hook call**, at Claude Code's question whether to trust the
  folder. aw then shows the lane as waiting on the human after a minute, rather than as running. **This too
  touches one-prompt onboarding:** the first lane in a folder nobody has trusted needs the person once.
- **Already wrong before this phase, and fixed:** a finished lane read "changed since its handoff" while
  `aw setup`'s files were uncommitted.

## Phase 5: findings

- **OpenCode can ask** (2.2.6, checked with the real TUI and a scripted model). A server plugin's
  `ctx.permission.assert` shows OpenCode's own "Permission required" prompt, and resolves on "Allow
  once" or throws on "Reject", which cancels the call. A `ctx.permission.hook("evaluate")` makes it a
  question even where the person's rules allow everything; a configured `deny` is final and refuses
  it. The prompt shows the request's `action`, so aw's message goes there. With no `save`, there is no
  "Always allow". In `opencode run` the request is rejected ("cannot ask the user"), which refuses.
  `--auto` approves from the TUI client, so the plugin cannot tell (decision 5).
- **Codex's hook cannot ask, but Codex can.** A PreToolUse `ask` is "parsed but not supported yet" and
  lets the call run. Rewriting the call works (`updatedInput`, from 0.131.0: openai/codex#20527), and
  a `prefix_rule(..., decision = "prompt")` makes Codex ask before the rewritten `aw approve`, under
  `-a on-request`. Under `-a never` and `--dangerously-bypass-approvals-and-sandbox`, Codex rejects
  it instead. Its automatic reviewer (`approvals_reviewer = "auto_review"`) answers in the person's
  place; it denied the test call, and could approve one. Checked with 0.174.0 and 0.175.0.
- **Codex's rules match the command's first word literally**: `["aw", "approve"]` does not match
  `bin/aw approve` or a full path. So the rule names each workspace's own `bin/aw` by absolute path,
  and is local to each checkout, like the sandbox files. Codex splits `bash -lc` scripts into words
  before matching only when they are plain words and single-quoted strings. A workspace path with a
  quote in it is not expected to match (not checked with real Codex); such a call is then refused,
  because `aw approve` sees that Codex did not ask.
- **Where the rule is not loaded** (an untrusted project, or a Codex started before `aw setup`), Codex
  runs `aw approve` without asking. So `aw approve` runs nothing unless Codex's `PermissionRequest`
  hook, which runs only when Codex is about to ask, has marked the call asked. It cannot tell the
  person's answer from the reviewer's, and does not need to (decision 5).
- **The bin/aw launcher turns any hook status but 0 and 2 into a refusal.** The ask status for
  OpenCode's plugin (3) is passed through for `aw hook opencode` only: Claude Code lets a call
  through on any status but 2. An older launcher refuses, which is safe.
- **Real run:** in a scratch workspace with `git-safety` on, real Codex was asked about a force push
  through `aw approve`; approving ran it (git's own error came back to the model, with its status),
  and rejecting ran nothing. Real OpenCode asked about the same call; "Allow once" ran it and
  "Reject" cancelled it.
- **Not covered:** Codex's `apply_patch` (a file edit) cannot be rewritten into a question, so a file
  edit for the human is still refused in Codex, as are calls in a declared harness.

## Phase 6: findings

- **Done as listed:** R11, `onboarding.md` and `ux.md`'s command table now say that an agent may run
  setup and onboarding; `trust.md`'s list of documents describing the earlier behavior is gone, and
  so is the spec index's pointer to it.
- **Two more relays, found on the way, removed:**
  - **The refusal for a session with no lane** (with `owner_sessions = "lane"`) told the agent to ask
    the human to run `aw pair --session <id>`. The sorting puts granting pairing in the guard tier,
    so the agent now runs it itself, and the hook asks the human
    (`owner/pair-asked-in-place`).
  - **The `aw` skill's refusals guide** told the agent to give the human "a command that only the
    human runs". Those are questions now, and the guide says so; only where the harness cannot ask
    does the agent pass the command on.
- **Left as it is:** the CLI's own refusal for an agent no hook has seen ("ask the human to run it in
  their own terminal", `internal/cli/pair.go`) and `aw config generated --apply`'s fix. Without
  hooks, nothing can ask, so those are not relays aw could remove.

## Phase 7: findings

- **Where the prompt and the guide live:** `docs/onboarding-prompt.md` holds the prompt, and the
  README quotes it (a coverage test checks the quote, and that `install.sh` names the same guide).
  The guide is `docs/agent-setup.md`, linked by its raw URL on master, which an agent can read as
  plain text. The site is left alone, as asked, so it does not quote the prompt yet.
- **The guide asks about a multiplexer after onboarding,** not before: the individual layer it is set
  in exists only once onboarding has written it. A pair session may edit that file without asking.
- **Fixed before the guide, as Phase 1 asked:**
  - `aw config reference [table]` prints the reference from the schema, outside a workspace too, and
    the guard lets it run while the configuration is broken, like `explain`. The messages that sent
    an agent to `docs/reference/config.md`, a file in aw's repository only, name it instead.
  - `aw rehearse <lane>` copies each project the lane has not checked out, at the commit a new lane
    would start it from, so a lane that used some projects can be rehearsed.
  - `aw doctor` compares the hooks path through symbolic links, so a workspace reached through one
    no longer reports `core.hooksPath was changed`.
- **Left for the owner:** the release, which needs their word, and the end-to-end check, which needs
  a person to answer the harness's prompts. It needs the release first: `install.sh` installs the
  newest release, and the guide is read from master.

## The sorting

These rows include the decisions above.

Columns: the rule and where it lives; its tier today; the proposed tier; why. Rows marked **=**
keep their tier.

### Files and paths

| Rule | Today | Proposed | Why |
|---|---|---|---|
| Lane writes outside itself, into the owner checkout (`boundary`) | Redirect | = | Someone else's checkout, and the fix (the lane's copy) is one path away. |
| Lane writes into another lane (`boundary`) | Redirect | = | Someone else's work in progress. |
| Lane session running from the owner checkout with a relative path or a search with no path (`decideFiles`) | Redirect | = | The agent meant its lane; the fix is an absolute path. |
| Lane reads the owner's copy (`ownerCopyNote`, `pathsRule` reads) | Warn | = | |
| Path in a project the lane has not checked out (`useRedirect`) | Redirect | = | One command (`aw use`) fixes it. Later: the hook can't check out in 8 ms, but `aw run` and `aw serve` could do it for the agent. |
| Unattached session writes in the owner checkout (`unattachedWrite`, `unattachedRule`) | Redirect (attach) | **Silent** by default (pair) | Principle 3: the human decides where agents work. Becomes Warn only when another session is also writing there. `owner_sessions = "lane"` keeps today's redirect. Applies to existing workspaces on upgrade (decision 3). |
| Unattached session writes in a lane it does not hold (`unattachedRefusal`) | Redirect | = | Someone else's work in progress. |
| Unattached session writes aw's state or shared Git metadata (`unattachedRefusal`) | Redirect | = | aw keeps these consistent; its commands are the fix. |
| Unattached command aw cannot classify (`unattachedRule`) | Guard | **Silent** under the pair default; = under `"lane"` | Same reason as the row above it. |
| Secret link write without the `secrets` safeguard (`secretLinkWrite`) | Guard | = | The owner's secrets, shared read-only into every lane. |

### What aw cannot read

| Rule | Today | Proposed | Why |
|---|---|---|---|
| Command name computed at run time (`computedRule`) | Hard stop | **Guard** | Uncertainty costs one tier; the human sees the command. Refused only where the harness cannot ask. |
| Path or option value aw cannot determine (`computedRule`, `pathsRule`) | Hard stop | **Guard** | As above. |
| `cd` to an undeterminable directory in a lane (`pathsRule`) | Hard stop | **Guard** | As above. |
| Script piped into an interpreter (`computedRule`) | Hard stop | **Guard** | As above. The message keeps its advice to save the script first. |
| Git option aw cannot determine (`gitRule`) | Hard stop | **Guard** | As above. |
| Unparseable shell command, rule in force (`decideShell`) | Hard stop | **Guard** | As above. |
| Unreadable hook payload | Hard stop | = | aw does not know what the call is, so there is nothing to show the human. |
| Invalid configuration: everything but the way back out (`decideBroken`) | Hard stop | **Guard**, and writes to `workspace.toml` and `.aw/` allowed | An agent that broke the configuration today cannot fix it, and the human relays. |

### Git (defaults, without `git-safety`)

| Rule | Today | Proposed | Why |
|---|---|---|---|
| `git -c core.hooksPath`, `core.fsmonitor`, `core.sshcommand`, aliases (lane) | Hard stop | = | Turning the guards off. |
| New, switched or renamed branch in a lane (`gitRule`, `laneBranchChange`, the ref hook) | Redirect | **Silent** | Decision 1: the lane owns every branch it creates. |
| Updating a branch the lane did not create (the ref hook) | Hard stop (in Git) | = | Another lane's or the owner's work. Checking one out is allowed, with a note that commits there change someone else's branch. |
| `git worktree` other than `list`, in a lane | Redirect | = | aw manages the lane's worktrees. |
| `git worktree` other than `list`, in the owner checkout | Redirect | **Silent** | The human's checkout. aw only has to notice worktrees it did not make, which `aw doctor` can do. |
| `git config` and `git remote` writes, in a lane | Guard | = | Shared with the owner checkout and every lane. |

### Processes, servers, multiplexers

| Rule | Today | Proposed | Why |
|---|---|---|---|
| Starting a configured server directly, in a lane (`serverRule`) | Redirect | = | Ports and seats are shared. `aw serve` is the one right way. |
| Starting a configured server directly, unattached (`serverRule`) | Redirect | **Silent** under the pair default | The owner's own seat, which the human uses this way. |
| Lane runs a command in a multiplexer pane outside the lane (`muxRule`) | Hard stop | = | The guards cannot see it: turning them off. |

### aw's own commands (`ownerOnlyRule` in the hook, `refuseAgent` in the CLI)

Today every command in this table is Guard in the hook. In the CLI it is refused outright where no
hooks are installed, and in harnesses that cannot ask. "Pair" means a pair session, which runs
all of them today and keeps doing so.

| Command | Today | Proposed | Why |
|---|---|---|---|
| `aw init` | Guard | **Silent** | Creates a workspace; refuses if there is one. Nothing to protect. |
| `aw setup` | Guard | **Silent** before this person's setup; **Warn** after | Idempotent and safe to rerun (R12). It installs the guards rather than removing them. Its container question becomes a flag. |
| `aw add project` / `aw add module` | Guard (owner checkout); allowed in a lane | **Silent** before setup; = after, outside a pair session | After setup it changes the team's configuration directly, which needs review (principle 9). A pair session or a lane's merge request is that review. |
| `aw onboard` | Guard | **Silent** | From an agent, it hands that agent the design skill; the proposal still goes through review. |
| `aw rehearse` | Guard (own lane allowed) | **Silent** | Throwaway lanes, torn down after. |
| `aw new`, `aw open`, `aw resume` | Guard | **Silent** for the owner checkout's session, **Warn** in a lane | Decision 2: the foreman starts work. Lane limits (R46) already cap the load. |
| `aw park`, `aw unpark` | Guard | **Silent** for the owner checkout's session, **Warn** in a lane | Reversible; changes nothing in the lane. |
| `aw discard`, the caller's own lane, or a lane with no live session | Guard | **Silent** for the owner checkout's session, **Warn** in a lane | The branches are archived first (R27) and `aw archives --restore` brings them back. |
| `aw discard`, a lane a live session holds | Guard | = | Someone else's work in progress. |
| `aw sweep --apply` (proof-based) | Guard | **Silent** for the owner checkout's session, **Warn** in a lane | Removes only work proven merged (principle 1). Nothing is lost. |
| `aw sweep --pushed --apply` | Guard | = | Removes clean lanes whose work is not merged yet, archived. |
| `aw sweep --refresh` | Guard | **Silent** | A fetch and a forge query, asked for by name; nothing changes. |
| `aw sweep --clean-ignored --apply` | Guard | = for another lane; **Warn** for the caller's own | Archives first, but ignored files are where local data and secrets live. |
| `aw archives --restore`, `--files --restore` | Guard | **Warn** | Adds branches or files back; removes nothing. |
| `aw move-to-lane` | Guard | **Silent** in a pair session (as today); = otherwise | Moves the owner's uncommitted work. With the pair default, the session moving it is the one working with the human. |
| `aw try` | Guard | = outside a pair session | Changes what the human's editor and server are looking at, under them. |
| `aw pull` | Guard | = outside a pair session | Updates the human's checkouts under them. |
| `aw pair` (granting) | Guard | = | Grants authority. Under the pair default it matters only with `owner_sessions = "lane"`. |
| `aw delegate` (granting) | Guard | = | Grants authority. An agent approving its own grant would be turning the guards off. |
| `aw upgrade` | Guard | = | Every running session switches version at its next call (settled question 1). |
| `aw containers up` | Guard | **Warn** when nothing uses the container; = otherwise | Starting is reversible; recreating under someone is not. |
| `aw containers` recreate / down, `aw infra down` | Guard | = | Shared; someone else's work in progress (R49, R73). |
| `aw supervise` | Guard | = | Installs a user service that outlives the workspace. |
| `aw eject` | Guard | = | Changes what aw manages, team-wide. |
| `aw config generated add --apply` | Hard stop under housekeeping | **Guard** | It changes `workspace.toml`, which a person reviews; asking is that review. |

### Harnesses that cannot ask

Codex and OpenCode turn every Guard into a refusal that sends the human to a terminal. Options:

1. Keep it, as `trust.md` does for now: one relay, named, until those harnesses can ask.
2. A guard-tier refusal records a pending approval, and the human approves it with one keystroke in
   an aw surface they already have open (the `aw` status view, a desktop notification).
3. Use the harness's own approval mechanism where there is one, such as Codex's approval policy for
   commands, so that aw's hook hands the call to it instead of refusing.

Recommendation: research 3 first. It is the only one with no relay at all. *Decided: option 3
(decision 5); see "Phase 5: findings".*

## Phases

Each phase is one session, run from this plan, and ends with its tests, the acceptance scenarios
it names, and this status block updated. The order puts onboarding's dependencies first.

1. **Bootstrap.** `refuseAgent` (`internal/cli/pair.go`) lets `init`, `setup`, `add` and `onboard`
   through when the workspace has no aw hooks or this person has not run setup. Every setup
   question gets a flag, and a non-interactive run that needs an answer stops and names it.
   `aw onboard` from an agent runs setup and hands the calling agent the workspace-design skill
   instead of starting a harness. Check first whether Claude Code applies hooks installed during a
   session; `trust.md` says what follows either way. Acceptance: an agent session, in a directory
   holding only Git repositories, gets from `aw init` to a rehearsed proposal, in place, without a
   person running anything (`onboarding/agent-onboards-a-folder`).
2. **The owner checkout.** `owner_sessions` defaults to `"pair"`; `"normal"` becomes `"lane"`, and
   `aw upgrade` moves existing workspaces to the new default (decision 3). The framework core in
   `internal/compose/compose.go` and the `aw` skill say when a lane helps, instead of "before
   changing anything, attach". Add the warn notes for another session writing in the checkout,
   and for a file also changed in a lane.
3. **Uncertainty costs one tier.** The "What aw cannot read" rows, and recovery from a broken
   configuration for sessions that are not pair sessions (Phase 1 did those).
4. **The foreman, and lanes that follow their work.** Decisions 1 and 2:
   - A lane records every branch it creates, per project. Handoff, `aw recap`, merge proof and
     `sweep` cover all of them; a lane is recyclable only when every one is proven merged. The ref
     hook allows the lane's own branches and refuses the rest. `aw push`, change sets and the
     state schema (with a migration) follow.
   - `aw new` from an agent must never replace the agent's process with a harness, as it does today
     without a multiplexer (`internal/cli/run.go`). With a multiplexer it opens a background tab;
     without one it refuses and names the multiplexer setting, or starts the harness headless where
     the harness has a non-interactive mode. It takes the task as a prompt (`aw new "<purpose>"
     --prompt "<instructions>"`), so the foreman can brief the session it starts.
   - The foreman's view: `aw --json` and `aw recap --json` already give status; add what a foreman
     needs to follow up without a person, such as which lanes are waiting on the human and which
     finished with a handoff.
   - The rest of the aw commands table.
5. **Harnesses that cannot ask.** Whichever option the research supports.
6. **Specs and docs.** Everything `trust.md` lists under "Where the other documents still describe
   the earlier behavior", then delete that section.
7. **One-prompt onboarding.** What the site hands a person, and what makes it work end to end:
   - A canonical onboarding prompt, kept in this repository and published on the site, and an
     agent-facing install guide at a stable URL that the prompt points to (install, `aw init`,
     `aw add`, `aw onboard`, what to do when each fails). The prompt stays short; the guide holds
     the detail and is versioned with aw.
   - `install.sh`, run by an agent, ends by naming the next command.
   - A release with Phases 1 to 4 in it: `install.sh` and the pin install a release, not this
     branch.
   - Acceptance: a new Claude Code session, given only the prompt, in a directory of repositories,
     ends with aw installed, the workspace created, a rehearsed configuration proposed for review,
     and a note telling the person to start lane work in a new session. The person approves
     prompts in the harness and reviews the proposal, and copies nothing anywhere.

## Still open

- How a foreman briefs, waits on and collects work from the sessions it starts, beyond Phase 4's
  status and `--prompt`. Phase 4 builds the minimum; a fuller design can follow real use.
