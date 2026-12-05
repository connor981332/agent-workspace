# aw 0.8.0 release notes (draft)

From `git log --first-parent v0.7.0..master`. Not tagged or released; the owner decides that.

## New commands

- **Housekeeping from an owner session** (#171–#175, plans/owner-housekeeping.md; #164, #166).
  - `aw delegate --scope housekeeping --session <harness>:<id>` grants one existing owner session
    the cleanup the human asks for. It lasts as long as that session's verified process, or until
    `--ttl`, at most 8 hours, when there is no such process. It covers proof-based
    `aw sweep --apply`, `aw sweep --refresh`, ignored-file cleanup and restore, `park` and
    `unpark`. It never covers raw deletion, product edits, `--pushed`, discard, setup, upgrade,
    generated declarations or grants. `aw delegate --status` and `--revoke` work with broken
    configuration. When the hook asks for approval, the exact command is recorded as an offer, so
    it is not asked again.
  - `aw sweep --clean-ignored <lane>` previews the undeclared ignored files that keep a lane, and
    what an apply would wait for. `--apply --check <id>` archives them byte for byte, outside
    recyclable lanes and without expiry, before removing them. `--project` and `--path` narrow it.
    Team guards are checked on every destination.
  - `aw archives --files` lists those archives. `--restore <id> [--to <directory>]` puts the files
    back; an identical file already there counts as restored, and a different one is refused
    before anything is copied.
  - `aw config generated add (<project> | --workspace) <path>…` drafts the minimal,
    comment-preserving `workspace.toml` change that declares build output generated. `--apply`
    writes it, for the human, a pair session, or a lane's own copy.
  - `aw sweep --refresh [lane]` fetches each lane's recorded base and asks the forge, then records
    the answer for later reports.
- **`aw detach --session <harness>:<id> [--lane N]`** (#169; #167, #165) releases another
  session's hold, such as a legacy launch placeholder. It does not need the `AW_SESSION` trick and
  works with broken configuration. A provably live process refuses, naming the lane and work it
  protects.
- **`aw adopt <remote-branch> [project…]`** (c6250d8; #147) continues an existing remote branch
  or open merge request in a lane. It fetches the branch, points the lane's branch at it, sets the
  upstream and records the push name.
- **`aw backup [<label>]`** (fd64877) saves the lane branch's tip in every repository under
  `refs/aw/backup/<lane>/<label>`. `--list` lists the backups; `--restore` moves the branch back
  to one after saving where it was. Backups are never pushed.
- **`aw push --force-with-lease`** (fcbe8e3) replaces a rewritten lane branch on the remote only
  while the remote is still at the last-fetched tip.
- **`aw discard --force`** (619d864) removes a lane that has uncommitted changes. Every branch is
  still archived first; only the uncommitted changes are lost.

## Fixes

- **Mux session adoption** (#169). A harness launched through a multiplexer is adopted atomically
  at its first hook, keeps its launch alias across `/clear`, and moves its process identity when
  its session ID changes. Sweep shows a live resumed process, not an exited one.
- **Refusals say what they protect** (#175). An owner session's refused write names what it would
  change: the owner's files, a lane it does not hold, aw's state or shared Git metadata. The
  refusal gives a command that works and the exact grant that would cover it, and no longer
  suggests `attach` for another lane's files. Codex and OpenCode get the one command the human
  runs.
- **Owner secrets** (#175). A session that has not attached to a lane can no longer write the
  owner's configured secret files when the secrets safeguard is off.
- **Sweep reports stay offline** (#175, R2). A plain `aw sweep` no longer asks the forge. It shows
  saved forge answers with their age, and names `aw sweep --refresh` where the old advice was
  `aw pull`, which changed the owner's checkout. Every reason a lane is kept now carries a
  structured next action in `--json` (blocker, target, command, authority, protects), and the
  human output ends with "Needs you".
- **Ignored blockers** (#173, #174). Sweep names the ignored paths that keep a lane, for example
  "2 ignored paths (directories)", and both ways past them. Sweep and file cleanup now take a
  per-lane lock, so a concurrent claim or a new holder can no longer race them.
- **Exclude-file race** (#157). Lane claims could erase each other's `info/exclude` entries. All
  writers now append in a single write, and checkouts that are themselves worktrees work.
- **Lazy setup hints** (a2ed8c3). A session is told once per project that the project is not set
  up yet, and a repository hook that fails there says so.
- **`aw use` for later projects** (34b32a2, e74088a). An older lane is pointed at `aw use` for a
  project the workspace gained later. A blocked or taken branch reads as "nothing was checked
  out", not "no lane was created".
- **Revision ranges** (f0fe966). `git log A..B` is no longer refused as a path under the secrets
  safeguard.
- **Hint marks** (9dd9429) are looked up by key range and dropped after a week.

## Internal restructuring (no behaviour change)

- **Architecture refactor** (#158–#163, #168; plans/architecture.md). Six phases:
  - one message and fix type (`internal/problem`);
  - an application layer (`internal/app`) between the CLI and the domain;
  - harness descriptors, a runner interface and one subprocess helper;
  - a home for sessions (`internal/sessions`);
  - all output through `ui.Out`, with named JSON results;
  - specifications and `archtest` checked against the code.
- **Deduplication** (#157). Shared quoting, path matching and pluralizing helpers replace drifted
  copies. Git hook dispatchers and tmux commands now leave unneeded quotes out; they behave the
  same.
- **Plans** (#158, #171) record the architecture and owner-housekeeping designs.
