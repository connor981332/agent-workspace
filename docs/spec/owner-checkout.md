# The owner checkout

The default checkout of the workspace repository, and of every project repository inside it,
belongs to the human. The human should be able to work there with plain Git, their editor and their
own dev server, as if no agents were present. They never have to run `aw` in it.

The owner checkout's path is recorded in state. Owner-only commands are those run from it by the
human, outside any agent session, or by a session holding a delegation. A command is in an agent
session when a harness's environment marker is set (`CLAUDE_CODE_SESSION_ID`, `CODEX_THREAD_ID`,
`GROK_SESSION_ID`), when `AW_SESSION` is set (`aw new`, `aw resume` and `aw pair` set it), or when a
known harness is among its ancestor processes. The ancestry is read only for owner-only commands, off
the hot path.

Where aw's hooks are installed, they decide, and the human answers at the prompt. Where they are not,
nobody was asked, so the command itself refuses an agent, with these exceptions: coordinating lanes
([trust.md](trust.md#coordinating-agents)), and a pair session, which runs the human's commands except
`aw delegate` and `aw pair`, since an agent never grants authority to itself.

## What protects it

| Could be disturbed | Protection |
|---|---|
| **Files** | Lane agents change files only in their lane. A file tool or shell command that would write, remove or change a file in the owner checkout or another lane is refused, and a written path aw cannot determine goes to the human. Reading is allowed anywhere: a read of the owner's copy of a file the lane also has comes with a note naming the lane's copy, so the agent knows which one it read. A read whose path aw cannot determine is allowed, unless the `secrets` safeguard is on. Values a command sets itself (a variable assigned earlier in it, a `for` loop over literal words or a glob, a function defined and called in it) are known. A Git revision range such as `$BASE..origin/main`, before any `--` in a subcommand that takes revisions (`log`, `diff`, `show`, `rev-list`, `merge-base` and the like), is not a path. A command that only reads and runs from the owner checkout must say so, with its own `cd` or absolute paths, since a session that kept its first directory would otherwise read the owner's files by accident. |
| **Branches and refs** | Worktrees share the repository's `.git`. Git already refuses to check out a branch that another worktree has checked out. `aw` adds a `reference-transaction` hook, installed through its hooks dispatcher, that refuses any ref update made from a lane outside that lane's own branches: deleting or moving the owner's branches, rewriting the stash, deleting tags. The hook runs inside Git, so it catches what the shell parser cannot see, and `--no-verify` does not skip it. In a lane, the guards also refuse `-c core.hooksPath=…` and `git worktree` commands, and ask about `git config` writes to shared configuration. Worktrees made by hand from the owner checkout are the human's: `aw doctor` names them, and aw leaves them alone. |
| **Index, dependencies, build output** | Each worktree has its own index and its own dependency and build directories. |
| **Dev servers and ports** | The owner uses seat 0 and the base ports. Lanes use offset ports. Agents cannot run `kill`, `pkill` or similar. Eviction only stops lane processes. The owner's servers count against capacity and always win the queue. |
| **Databases** | Providers never touch the owner's databases or a template. Lane creation refuses a branch whose configuration would reach the owner's databases. |
| **Secrets** | Lanes get read-only links to the owner's gitignored secret files. Guards ask the human before an agent writes through those links. With the opt-in `secrets` safeguard on, they also ask before an agent reads one, and refuse printing the environment. |
| **Shared containers** | Agents cannot recreate, restart or stop containers. Disruptive operations are refused while the owner is attached, or anything else is using the container ([architecture.md](architecture.md#runners)). |
| **Machine load** | Lane limits and resource capacity keep agents from starving the owner's work. |

On the host runner, agents run as the human's user account. These protections stop accidents by
cooperative agents. They do not stop an agent determined to get around them.

### What a lane may change

The `reference-transaction` hook decides at `prepared`, and only for a lane. **Allowed:** the
branches the lane owns, with any new one made from it ([lifecycle.md](lifecycle.md#a-lanes-branches)), refs private to a worktree (`HEAD`, `ORIG_HEAD`, `FETCH_HEAD`, `REBASE_HEAD`,
`AUTO_MERGE` and the like, and `refs/bisect/*`), `refs/remotes/*`, and updates that leave a ref's
resolved value unchanged, as `git pack-refs` and `git gc` do. **Refused:** other branches, tags,
`refs/notes/*`, `refs/aw/*` and `refs/stash`, which every worktree shares, so a lane commits to a
branch of its own instead. `aw`'s own updates from a lane carry a short-lived token recorded in state. A
push into the repository (`git push . a:b`) runs inside its Git directory and cannot be traced to a
checkout, so it is refused from anywhere; update such a branch from the owner checkout with `git
merge` or `git branch`.

### The Git hooks dispatcher

Teams often have their own Git hooks (`core.hooksPath`, for example `.githooks/`). `aw setup` points
every repository's `core.hooksPath` at a small dispatcher that runs `aw`'s own checks first and then
the team's hook of the same name. In the owner checkout the dispatcher runs the team's hook without
starting `aw`, so plain Git there keeps working even if `aw` cannot run. `aw doctor` reports a
repository whose hooks path has been changed.

## Sessions with no lane

By default a session started here is a pair session (next section). The rest of this section is about
`owner_sessions = "lane"`, where a session with no lane must attach before it writes.

A session's scope is set where it starts, and its working directory never changes it afterwards
([sessions.md](sessions.md)): a session that started in the owner checkout stays unattached when it
goes into a lane's directory, until it attaches. One that released its lane with `aw finish` or
`aw detach` is back here, and its refusals name `aw attach "<that lane's purpose>"`, which takes the
lane back.

A session in the owner checkout with no lane can diagnose without claiming one. Commands classified
as read-only by their subcommand and flags run, including read-only Git and a `curl` that only asks
for a URL. This includes `glab mr view <numeric-id> --output json`, standalone `dbq --help` and
`dbq --version` (where supported), and `git symbolic-ref [-q|--quiet] [--short] <ref>` with one
ref. Extra operands, unsupported flags and unresolved arguments fall outside these forms. Output
redirects and the other commands in a shell batch are checked separately. A command that visibly
changes the owner checkout is refused with the attach and pair instructions. A command aw cannot
classify, such as an interpreter, goes to the human. Where the harness cannot ask about it (trust.md,
"The human decides in place"), aw refuses it with the same instructions. The rule is about the
owner's workspace, so writes elsewhere on the machine are outside its scope.

## Pair sessions

An agent working in the human's own checkout, alongside them, is a **pair session**.

- **By default, every session started in the owner checkout is one** ([trust.md](trust.md)). It may take a
  lane with `aw attach`, and is a pair session again when it releases it. A session that started in a
  lane, or whose lane was discarded or recycled under it, is not.
- **With `owner_sessions = "lane"`, the human grants it.** `aw pair` launches the default harness in the owner checkout with the pair role.
  For a session already running in the owner checkout, the grant is `aw pair --session
  <harness>:<id>`. A harness alone knows its session's ID, so the refusal an unattached session
  receives spells out that command, and the agent runs it: granting pairing is in the guard tier, so
  the hook asks the human in place ([trust.md](trust.md)), and the human does not type it. The grant always succeeds: a session holding a lane
  releases it, with a warning when the lane has uncommitted work, which stays there. Such a
  session does not attach: `aw attach` names `aw move-to-lane` instead. Only the human can grant
  pairing: as with delegations, the hook asks them, refuses where the harness cannot ask, and refuses
  an agent that edits its record.
- **aw's own rules do not apply.** A pair session acts for the human: it may write anywhere in the
  owner checkout and in the lanes, change the workspace's own instructions, hooks and configuration,
  run the human's `aw` commands (`aw upgrade`, `aw discard`, `aw sweep --apply`, granting another
  pair session) and start servers directly. That lets the human hand an agent routine maintenance,
  such as upgrading aw or reviewing and cleaning up lanes, and is the base for a session that
  coordinates other lanes. No lane is claimed.
- **Resources.** A pair session acts for the owner: its `aw serve` uses seat 0 and preempts agents.
- **Still refused:** what the team chose: its guards, and the safeguards it turned on. Those are the
  team's rules, not aw's, and the harness's own permission prompts still apply.
- **Several pair sessions** are allowed. The hook records the files each session writes, by file tool or
  by a shell command that names them, and tells a pair session once about each other running session
  that changed files here in the last 30 minutes. At its first write to a file, it names the lanes in
  use that changed that file too. These are notes: the call goes through.
- Pair sessions appear in `aw`, `recap` and `resume`. `aw finish` writes a handoff but protects
  nothing, because the owner checkout is never cleaned up.

## Delegation

`aw delegate --scope maintenance --ttl 1h` lets sessions in the owner checkout do routine maintenance
for 5 minutes to 8 hours: `aw setup`, `park`, `unpark`, `sweep --apply`, `containers up`, and the
commands listed in `[delegation] maintenance`. It never covers starting agents, discarding work,
pairing, delegating, upgrading, or recreating or removing containers. Lanes never use it. Only the
human can grant it. A record that has expired, names another scope or claims more than 8 hours counts
as none. (Decided by the spec owner, 2026-11-09.)

`aw delegate --scope housekeeping --session <harness>:<id>` covers one existing owner session for
the cleanup the human asks it to do, and nothing else (decided by the owner, 2026-12-04):

- **Covered:** proof-based `aw sweep --apply` (not `--pushed`, not permanent archive pruning),
  `aw sweep --refresh`, `aw sweep --clean-ignored <lane> --apply --check <id>`,
  `aw archives --files --restore`, `park` and `unpark`. Diagnosis (`aw sweep`, `aw sweep
  --clean-ignored <lane>` previews, named `aw detach --session` of a dead hold) needs no grant.
- **Never covered:** raw deletion, product edits, discard, setup, upgrade, grants, and
  `aw config generated add --apply`: a one-off cleanup is not approval of a standing policy.
- **Lifetime:** while the session's verified process runs, or until `--ttl`, whichever ends first;
  without a verified process `--ttl` is required. `aw delegate --status` and `--revoke` work with
  broken configuration.
- **Still refused:** team guards and enabled safeguards apply to every destination, including each
  path an ignored-file archive restores to.

A refusal names what a write would change: the owner's files, a lane it does not hold, aw's state,
or shared Git metadata, never "the owner checkout" for another lane's file, and never `attach` for
a lane attach cannot take. It names the exact covering grant, and where the harness cannot ask in place
(trust.md, "The human decides in place") it gets the one command the human runs.

Reports stay offline (R2): `aw sweep` shows forge answers a mutating sweep recorded, with their age,
and names `aw sweep --refresh`, which fetches each lane's recorded base and asks the forge. Every
reason a lane is kept carries a structured action in `--json` (`blocker`, `target`, `command`,
`authority`, `protects`), and the human output ends with what needs the person.

## Roles

A lane can work under a team role (`aw new --role`, `aw attach --role`):

```toml
[roles.infra]
allow = ["containers"]              # publish, merge, containers, servers
deny = []
instructions = "docs/infra-role.md" # a session receives it when it starts
```

The built-in `implementer` denies `publish` and `merge`. No role can override path confinement,
secrets, destructive Git or owner-only commands. An agent may take on a role that only removes
abilities; a role with `allow` is the human's to assign. (Decided by the spec owner, 2026-11-09.)

## Moving work between the owner checkout and lanes

- **`aw move-to-lane "<purpose>"`.** Commits the owner checkout's uncommitted work to a new branch in
  each affected repository, restores the owner checkout to its branch, claims a lane on the new
  branch and moves the session there. Used when a pairing task should finish on its own.
- **`aw try <lane>`.** Checks out the lane's exact heads, detached, in the owner checkout so the human
  can run the work in their own environment. Refuses when the owner checkout has uncommitted changes.
  `aw try --back` returns each repository to the branch it was on.
