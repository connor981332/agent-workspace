# Architecture

## Overview

Agent Workspace is one Go binary, `aw`, plus a small committed shell launcher, `bin/aw`, in each
workspace. There is no required daemon. Every invocation reads shared state from a local SQLite
database, does its work, and exits. State changes happen inside transactions, so concurrent
invocations from many agents stay consistent.

```
 harness hook / human / agent
            │
            ▼
   bin/aw  (POSIX sh launcher: resolve owner checkout → read pin → exec cached, verified binary)
            │
 ┌──────────▼───────────────────────────────────────────────────────────────────────────┐
 │ aw                                                                                   │
 │                                                                                      │
 │  cli ────────────── arguments, output through ui.Out (human, --json), exit codes     │
 │  app ────────────── flows across components: new, attach, finish, sweep, setup       │
 │  config ─────────── load + merge three layers, locks, provenance, compiled cache     │
 │  state ──────────── SQLite store, schema versions, migrations, journal               │
 │  lanes ──────────── lane records, worktrees per project, warm pool, claim, sweep     │
 │  evidence ───────── merge proof: ancestry, patch, content, forge exact head          │
 │  broker ─────────── resources, seats, queue, leases, preemption, eviction, recovery  │
 │  procs ──────────── starting, tracking and stopping servers (process groups)         │
 │  providers ──────── per-lane data: built-in postgres, redis; external via protocol   │
 │  lifecycle ──────── lane hooks: prepare, install, setup, reset, teardown; journaled  │
 │  runners ────────── host, devcontainer (identity, claim step, mount and port checks) │
 │  policy ─────────── tool-call decisions: shell syntax tree, path boundary, roles,    │
 │                     owner-only, team guards, secrets, delegation; fails closed       │
 │  harness ────────── payload in, decision and context out, for every harness;         │
 │                     one descriptor table; declarative adapters from config           │
 │  compose ────────── AGENTS.md block, skills, MCP config, harness hook config         │
 │  forge ──────────── gh / glab, read-only: change requests and their heads            │
 │  sessions ───────── who is asking, and whether a session is still running            │
 │  doctor/inspect ─── diagnostics, project facts for onboarding, rehearsal             │
 │  upgrade ────────── version pins, changelog, managed-file regeneration, migration    │
 │  problem · ui ───── every refusal names its fix; output, prompts, safe text          │
 └──────────────────────────────────────────────────────────────────────────────────────┘
            │ extension protocol (JSON over stdin/stdout)
            ▼
   team hooks · lifecycle steps · custom providers · token acquire/release scripts
```

Modules are not code in the binary. They are versioned bundles of files and configuration that
`aw` installs into the workspace (see [Modules](#modules)).

## Why no daemon

Every feature that seems to need a daemon can be done by reconciling lazily when `aw` runs:

- **Lease recovery.** A lease records its holder's PID and process start time. Any state-changing
  command checks holders and frees dead ones, which takes microseconds per lease.
- **Idle expiry and maximum hold.** Checked when the queue is next consulted.
- **Notifications to agents.** Delivered as added context on the agent's next tool call, by the hook
  that already runs.

A required daemon would add an install step and a failure mode that every guard would have to fail
closed on. An **optional** supervisor, `aw supervise`, runs as a user service (systemd user unit or
launchd agent) for people who want expiry, eviction and desktop notifications to happen on time
rather than at the next command. The supervisor uses the same state and code paths; it has no
authority the CLI lacks.

## On-disk layout

```
~/Code/shop-workspace/                    owner checkout of the workspace repo
├── workspace.toml                        team configuration (committed)
├── .aw/version                           pinned framework version (committed, one line)
├── .aw/lock                              sha256 per platform for that version (committed)
├── .aw/managed                           hashes of managed files, for edit detection (committed)
├── bin/aw                                launcher (committed, managed)
├── AGENTS.md  ...                        instructions with generated blocks (committed)
├── modules/…                             installed module files (committed, managed)
├── web/                                  project repo (gitignored in the workspace repo)
│   └── .worktrees/03/                    lane 03's worktree of web
├── api/
│   └── .worktrees/03/
└── .worktrees/03/                        lane 03's root: a worktree of the workspace repo
    ├── web -> ../../web/.worktrees/03    relative links to the project worktrees
    ├── api -> ../../api/.worktrees/03
    └── .aw/owner                         gitignored: absolute path of the owner checkout

<workspace git dir>/aw/                   shared by every worktree of the workspace repo
├── state.db                              SQLite, WAL mode
├── state.db.bak-<schema>                 backup before each migration
├── config.cache                          compiled merged configuration
└── logs/<lane>/…                         setup and server logs

~/.config/agent-workspace/<namespace>.toml        individual layer
~/.local/share/agent-workspace/<namespace>/       personal plans, notes, skills (default location)
${XDG_CACHE_HOME:-~/.cache}/agent-workspace/bin/<version>/aw    verified binaries
```

Lane directories are numbered (`03`) and stable. A lane's **name** (`checkout-tax`) belongs to the
work currently in it and changes when the lane is recycled. Stable paths keep dependency caches,
container mounts and published ports valid across reuse.

Project worktrees live inside each project repository (`<project>/.worktrees/<lane>`) so that a
project's devcontainer, which bind-mounts the project directory, sees every lane without extra mounts. The lane root links to them so a harness launched in the lane root sees
the whole lane. The policy engine resolves these links before any path decision.
A harness reaches the worktrees through those links without asking: the owner checkout's untracked
`.claude/settings.local.json`, which Claude Code reads in every worktree of the workspace repository,
lists each project's `.worktrees` directory under `permissions.additionalDirectories`. aw never
passes `--add-dir`, which would also load each project's skills and commands and so make Claude Code
ask to trust each project's repository.

A single-repository workspace (project `directory = "."`) has no links: the lane root is the
project's worktree.

## Configuration

`workspace.toml` is the team layer. Modules contribute fragments that merge into it. The individual
file is merged last. The merged result, with provenance for every key, is compiled to
`config.cache`, keyed by the paths, sizes, mtimes and hashes of its sources. Hooks read the cache;
only a changed source triggers a rebuild.

A sketch of the schema. Exact keys are settled during implementation and recorded in a reference
document.

```toml
[workspace]
name = "Shop"
namespace = "shop"          # names state, Git metadata, environment prefixes
schema = 1
forge = "github"

[lanes]
max = 10
pool = 3                    # warm lanes kept for reuse
retention = "14d"
hostname = "lane-{lane}.localhost"

[lanes.data.db]
provider = "postgres"
url = "postgres://postgres@localhost:5432"
template = "shop_template"
databases = ["shop_development", "shop_test"]

[lanes.data.cache]
provider = "redis"
url = "redis://localhost:6379"

[projects.web]
repo = "git@github.com:shop/web.git"
lanes = "worktree"          # or "shared": lanes run the owner checkout with lane settings
runner = "devcontainer"     # or "host"
install = "npm ci"
install_stamp = ["package-lock.json"]
guards = [{ file = "config/database.yml", contains = "AW_LANE" }]

[projects.web.servers.next]
command = "exec npm run dev -- --port {port}"
port = 3000
ready = "/"

[projects.web.lifecycle]
prepare = "scripts/lane-env"
setup = { run = "npm run db:prepare", timeout = "10m" }

[resources.web-stack]
kind = "process"
capacity = 3
servers = ["web.next", "api.server"]

[commands.e2e]
project = "web"
run = "npx playwright test"
needs = ["web-stack"]

[locks]
keys = ["guards.*", "resources.*.owner_preempts"]
```

## State store

SQLite in WAL mode, through a pure-Go driver so the binary stays static. Tables hold lanes, project
worktrees, sessions, attachments, resources, seats, leases, queue entries, provider data records,
snapshots, delegations, the lifecycle journal and the cleanup journal.

- Readers never block writers. Every state change is one transaction.
- `PRAGMA user_version` holds the state schema version. See [distribution.md](distribution.md).
- Records that cannot be read protect what they describe: an unreadable lane record means the lane
  is kept, an unreadable lease means the seat is treated as held.
- Git remains the source of truth for code. The store records what Git cannot: which session is
  where, who holds what, what setup has done.

## Policy engine

Every tool call from a hooked harness passes through one decision path:

1. The harness adapter normalizes the payload into a tool call: harness, harness session ID, working
   directory, tool kind (read, write, shell, other), paths, and the command text for shell calls.
2. The session is resolved to its attachment (a lane, a pair session in the owner checkout, or none),
   with a generation check so a stale session cannot act on a lane that has moved on.
3. Shell commands are parsed into a syntax tree with `mvdan.cc/sh`. Every simple command, redirect and
   literal path is extracted. Substitutions whose value cannot be known make any path decision that
   depends on them a question for the human ([trust.md](trust.md), "Uncertainty costs one tier").
   When approval inspection supplies no environment, environment-dependent expansions remain
   unknown. The parser uses values it can derive from the command and does not read the host
   environment or execute expansions.
4. Rules run in order: path boundary (after resolving links), role permissions, owner-only commands,
   destructive Git, container management, process killing, direct server starts, secret access,
   publication policy, team guards, delegation.
5. The result is allow, deny with a message that names the fix, or ask, which each adapter puts to
   the human through its harness's own prompt, and which is a deny where it cannot. The adapter also
   attaches any pending notifications for the session.
6. Any error at any step is a deny.

Ref protection does not rely on the policy engine alone: `aw` installs a Git `reference-transaction`
hook that refuses ref updates from a lane outside that lane's branches (see
[owner-checkout.md](owner-checkout.md)).

## Harness adapters

An adapter knows a harness's hook payload, how to return a decision and context, how to install
hook configuration, how to launch the harness in a directory, and how to resume a session by ID.
Payload formats are not stable interfaces, so each adapter is covered by recorded payload fixtures,
and an unrecognized payload is denied. In the code, the adapters live in `internal/harness`, and what
aw knows about each harness as data (its session variable, hook file, sandbox, directories and skills)
is one entry in the table in `internal/harness/descriptor`.

Built-in adapters, written in Go, cover Claude Code, Codex, Grok and OpenCode. OpenCode has no hook
command; its adapter installs a small managed plugin whose `ctx.tool.hook("execute.before", …)`
handler runs `bin/aw hook opencode` and throws on a deny, which cancels the tool call (measured with
OpenCode 2.2.6; its documentation does not state this, so the recording script re-tests it). It also
throws if the guard cannot run. Where OpenCode offers plugins its permission prompt
(`ctx.permission.assert`), the plugin says so in its payload, and a question comes back as status 3,
which the plugin turns into that prompt; its `evaluate` hook keeps it a question even where the
person's rules allow everything.

Codex's hook cannot ask: a PreToolUse `ask` is not supported, and Codex runs the call. A hook can
rewrite a call, though (from Codex 0.131.0, which aw reads from the session file the payload names),
and Codex asks before a command one of its rules marks `prompt`. So a shell command for the human is
stored in the state and rewritten to `<owner>/bin/aw approve <code> '<why>' '<command>'`;
`.codex/rules/aw.rules`, written by `aw setup` and lane creation, makes Codex ask about it, showing
the reason and the command. Codex's PermissionRequest hook, which runs only when Codex is about to
ask, marks the stored call asked, and `aw approve` runs it with `bash -lc` once the human approves,
once, for the same session. Where the rule is not loaded, Codex runs `aw approve` without asking, and
it refuses. The code is random and the state holds only its hash. OpenCode's `execute` tool runs a program whose effects `aw` cannot
read, so it is refused. A **declarative adapter**, a mapping
from a harness's payload fields and tool names to the common form, compiled into the configuration
cache, lets a team or module add another hooked harness without a new release. Harnesses whose
payloads need real parsing, such as Codex's patches, keep a built-in adapter.

A harness with no hooks gets the composed instructions and `bin/aw` as its single entry point, and
the documentation says it is not confined.

### Terminal multiplexers

`aw new`, `aw resume` and `aw pair` can open a session in a terminal multiplexer instead of the
current terminal. The individual layer chooses one with `multiplexer`: `herdr` and `tmux` are built
in, `none` is the default, and any other is a command template such as
`{ command = "zellij run --name {name} -- {cmd}" }`. For herdr, aw uses the `herdr` command's
`tab create` and `pane run` when it is installed, and otherwise Herdr Core's `hc` (or `herdr-core`),
as Herdr 0.1.16 installs it: `hc run` opens the session in a new tab in the current terminal's Herdr
space, so it needs aw to run inside a Herdr terminal. Session liveness never depends on the
multiplexer: it follows the harness process, whatever its parent is. Agents that can start panes
through a multiplexer's API (herdr has a socket API and CLIs) are guarded like any other command, and
a lane agent cannot use one to run commands outside its lane.

The harness parity suite runs the same scenario table through every adapter and requires identical
decisions.

## Extension protocol

Team hooks, lifecycle steps, custom providers and token scripts are executables in any language.
Simple lifecycle steps are plain commands with the environment contract in
[lifecycle.md](lifecycle.md#environment-contract). Anything that returns structured data speaks the
extension protocol:

- `aw` runs the executable with a verb as its first argument (for a provider: `env`, `create`,
  `reset`, `snapshot`, `restore`, `snapshots`, `drop`, `describe`).
- A JSON request is written to standard input. It always includes `protocol` (an integer version),
  the lane, its paths and the configuration block for that extension.
- The executable writes one JSON object to standard output: `{"ok": true, ...}` or
  `{"ok": false, "error": "...", "fix": "..."}`. Standard error goes to the lane's log.
- A provider's `drop` names one object, which may be a lane's or a snapshot's: when a snapshot fails,
  aw drops, by the names in their `objects`, the copies other providers had already made for it. An
  external provider whose own `snapshot` fails returns no names, so it must remove its partial copies
  itself.
- A non-zero exit, unparseable output or a timeout is a failure. The protocol version lets old
  extensions keep working when the protocol grows.

Built-in providers implement the same interface in Go, so a team can replace one with its own.

## Runners

- **Host:** commands run directly in the lane's project worktree, with the lane's environment.
- **Devcontainer:** commands run with `docker exec` in the project's one devcontainer, in the lane's
  worktree path, which is identical inside and outside the container. The container is the one VS
  Code uses: the Compose project name is pinned to the name VS Code derives, the container is started
  only through `devcontainer up`, and a claim step handles containers left over from a moved checkout. The runner compares a running container's mounts and published ports with what the
  configuration requires and refuses a mismatch with the fix.

A project's devcontainer must name `dockerComposeFile` and `service`. With no aw fragment or
`local_compose` slot already listed, aw uses **Mode A**, a generated configuration at
`.devcontainer/aw/devcontainer.json`. The whole generated directory is excluded through the clone's
`.git/info/exclude`. aw regenerates this choice before reuse/start and passes it to the CLI with
`--config`, after running its own claim step. The project configuration is left byte-for-byte intact.
In VS Code, choose the configuration whose name ends in `(aw)`; Rebuild reuses that choice
([verified with Dev Containers 0.473.0](../dev/spikes.md#devcontainer-cli-behavior-for-f5)).

The generated choice keeps the project's initializeCommand (string, array or object), workspace
folder, user and unrelated settings. Compose files remain at their original absolute locations;
local feature references are rebased. aw adds its generated Compose fragment last, preserving the
project's Compose name. Forwarded ports already published by aw are removed, and their automatic
forwarding is ignored; other forwarded ports and port labels stay. Compose file references may be
literal or use `${localWorkspaceFolder}`. An existing unrelated file or symlink at the generated
paths is refused with a recovery, so automatic generation cannot overwrite a project configuration.

**Existing committed wiring** remains supported as a third mode. It lists aw's fragment and runs
its claim step in the project's committed `devcontainer.json`:

```jsonc
{
  "dockerComposeFile": ["compose.yaml", "aw.compose.yaml"],
  "service": "app",
  "initializeCommand": "../bin/aw containers claim web" // `bin/aw` for a single-repository workspace
}
```

`aw.compose.yaml` is written by `aw`, in the clone's `.devcontainer`, and kept out of Git through the
clone's `.git/info/exclude`, because it names this checkout's path. It holds the same-path bind mount,
every seat's port on loopback, and the Compose name: the one the project's own configuration resolves
to (`COMPOSE_PROJECT_NAME`, from the environment or the checkout's `.env`, else the last top-level
`name:` in its Compose files, else `<folder>_devcontainer`, as VS Code derives it), so that aw and VS
Code share the developer's existing stack and its volumes. The team commits `devcontainer.json`, which
lists it. `aw containers claim <project>` rewrites it, and removes a container left over from a moved
checkout, or refuses when that other checkout is live and running there. The CLI runs
`initializeCommand` before it reads the Compose files, so VS Code gets exactly what `aw` gets.
The project's `workspaceFolder` may stay as it is, or be absent. aw's same-path bind is an extra
mount, and aw executes commands at lane paths, independently of the editor's folder.

Alternatively, set `projects.<name>.local_compose = "compose.local.yaml"` (Mode B). This must be a
clean relative path inside `.devcontainer`, with no `..` component, and requires `runner =
"devcontainer"`. The committed `devcontainer.json` must list that file after its own Compose files.
aw writes the mount, seat ports and Compose name there instead of `aw.compose.yaml`, and excludes it
from Git. aw owns the whole file; use an empty local slot, not a file with settings to preserve.
The project's `initializeCommand` should create the slot when missing without overwriting it;
VS Code's Rebuild then keeps aw's fragment. aw writes it and runs the claim step before its own
`devcontainer up`; Mode B does not require aw's claim command in `initializeCommand`.

A server listening only on the container's loopback is not reachable through a published port, so
servers must bind `0.0.0.0`.

The fragment also carries `dev.aw.config-hash`, fingerprinting the devcontainer configuration,
listed project Compose files, checkout/Compose `.env` files, referenced host environment values,
CLI settings, and aw's mount and ports. The generated fragment is excluded from the inputs, so
writing it cannot cause a rebuild loop. Before reuse or a claim, a changed or missing label triggers
an idle check: aw checks seats, active setups and attached processes, then replaces only that
project's service container. Named volumes are kept; the old container's anonymous volumes are
left orphaned, not reattached, and changes made inside the container are lost. A container built
before 0.2.0 has no label, so it is replaced once, when idle, after the upgrade. An in-use container, unreadable state, failed
process inspection or an unidentifiable main process refuses replacement with the fix. Mount and
port mismatches on a container carrying the current hash still require explicit recreation.

The CLI itself is pinned under `[devcontainer]`: `command`, `version` and `env` (S16). `aw doctor`
checks the wiring and the pin from the files alone, and asks no container engine (R2).

**Which commands run in the container:** `aw run`, team commands, servers, and the `install`, `setup`,
`reset` and `restore` steps. `prepare`, at both levels, and `teardown` run on the host: `prepare`
writes the env files that commands in the container read, and `teardown` may run when the container
has gone. In a container, `AW_LANE_ROOT`, `AW_LANE_STATE`, `AW_OWNER` and `AW_TOOL` name host paths
that are not mounted there.

**Servers in a container (S8)** are held by a keeper, a detached host process (`aw` itself) that stays
attached through `docker exec`. The keeper's host PID is the lease holder, since a container's PIDs
may be invisible from the host. Stopping the keeper stops the server's process group in the container.
A keeper records that group, with its start time, next to the server's log; if it dies uncleanly, the
next state-changing command stops the recorded group through `docker exec`, after confirming the
start time.

**A container is in use (R49)** when a lane or the owner holds a seat on one of its servers, a lane's
setup in progress has used it, or any exec session is live in it, which covers VS Code, terminals,
`aw run` and servers. A setup records its first use of each container under the container's start
lock, in `lanes/<NN>/containers/<project>` with its generation; one that cannot be read counts as a
use. The setup asking for the container is not a use of it, so a lane's install can replace an
outdated container that nothing else uses.
`aw containers recreate` and `down` then refuse, and list what they found. There is no override.

Git always runs on the host, because worktree `.git` files name host paths.

## Change sets and publication

A lane has one branch in each repository, so a lane is a change set. Merge order comes from
`depends_on` on projects, producers first. `aw changeset` pushes each repository with commits and opens
merge requests linked to each other. `generated_contracts` on a project lists files agents may not
edit (R70).

With the `publication` safeguard on, `[publication] allow`, or `publication` on a project, pre-authorizes `push` (only the lane's own
branch), `open-merge-request` and `merge`. Everything else outward-facing asks. A force push, deleting
a branch, a release or a package is never pre-authorized. (Decided by the spec owner, 2026-11-09.)

## Modules

A module is a directory with a manifest, configuration fragments, files to install and instructions
to append. Kinds of content: Compose fragments for shared infrastructure, provider executables,
lifecycle hooks, guards, skills, MCP server declarations and docs.

- First-party modules ship in this repository and are versioned with the framework, so one pin
  covers both.
- Installed files are **managed**: their hashes are recorded, `aw upgrade` refreshes them, and a hand
  edit is detected and reported instead of overwritten. A team that wants to own a file can eject it,
  which stops management.
- Third-party modules, fetched by Git URL and commit, come after the first release.

First-party modules: mail catcher, object store, DNS stand-in, pgAdmin,
webhook forwarding, browser MCP, implementer role, plans.

## Testing architecture

- Unit tests for each package.
- A black-box acceptance suite that drives the `aw` binary with real Git and stubbed `docker` and
  `devcontainer` executables. It is seeded from the earlier implementations' tests and findings, and
  it is the main definition of correct behavior.
- The harness parity suite and recorded payload fixtures.
- Latency benchmarks: regressions and the guard budgets enforced in CI, all budgets on a physical Linux laptop before each release.
- An end-to-end suite with real Docker, run on Linux.
- CI on Linux and macOS, amd64 and arm64, on GitHub-hosted runners. The hosted Macs have no Docker, so
  devcontainers on macOS are not tested there ([checklist](../dev/macos-devcontainer-checklist.md)).
