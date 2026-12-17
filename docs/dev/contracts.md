# Requirements and package dependencies

## Requirement coverage

The acceptance coverage check compares these milestones with `acceptance/requirements.toml`.
See [the requirements](../spec/requirements.md) and [the acceptance suite](../../acceptance/README.md).

| R | Requirement (short) | Milestone | Notes |
|---|---|---|---|
| R1 | Guard decision < 8 ms p99 | M1 (stub), M3 | Enforced in CI from M1. |
| R2 | No network, engine or forge in hooks and read-only commands | M1 onward | Structural import check plus recording stubs. |
| R3 | Command budgets | M1, M2, M4 | Each budget is enforced in the milestone that adds its command. |
| R4 | CI benchmarks fail on budgets | M0 onward | See docs/spec/speed.md. |
| R5 | Slow work in the background, with progress | M2, M5 | Forge proof is opt-in in M2; setup runs in the background in M5. |
| R6 | Three configuration layers | M1 | |
| R7 | Team locks | M1 | |
| R8 | `aw config explain` | M1 | |
| R9 | Strict configuration | M1 | |
| R10 | Config schema version and migration | M1 (key), M8 | |
| R11 | `bin/aw setup` with minimal prerequisites | M7 | |
| R12 | `setup` idempotent | M7 | |
| R13 | Adding a project | M11 | |
| R14 | Read-only `aw doctor` before setup | M1, grows each milestone | |
| R15 | Exact pin with a checksum per platform | M1 (local mirror), M7 | |
| R16 | Different versions in two workspaces | M1 | |
| R17 | Lanes run the owner checkout's pin | M1 | |
| R18 | `aw upgrade`, managed files | M8 | Hashes are written from M1. |
| R19 | State schema version, migration, read-only on newer | M1 (read-only), M8 (migration) | |
| R20 | Upgrades never strand lanes | M8 | |
| R21 | Worktree per project per lane, plus data | M2, M5 (data) | |
| R22 | Names from purpose, no GUIDs | M2 | Covered by `lanes/names-from-purpose`. |
| R23 | Lanes belong to work | M2 | |
| R24 | Near-instant claim from the pool | M2 | Budget: 100 ms. |
| R25 | Cleanup only when clean and proven merged | M2 | Safety invariant. |
| R26 | Warm pool and retention | M2 | |
| R27 | Explicit discard, archived refs | M2 | |
| R28 | Lane guards against old branches | M2 | F9. |
| R29 | Lifecycle hooks | M5 | S11. |
| R30 | Environment contract, rerunnable, timeouts, needs | M5 | `needs` on steps uses M4's broker. |
| R31 | Journaled steps, incomplete, resumable teardown | M2 (cleanup journal), M5 | |
| R32 | Parallel setup | M5 | |
| R33 | Providers, built-in Postgres and Redis | M5 | |
| R34 | Drop by exact name, never the template | M5 | Safety invariant. S18. |
| R35 | Named snapshots | M5 | S19. |
| R36 | Process and token resources | M4 | |
| R37 | FIFO queue with positions | M4 | |
| R38 | Owner's servers count, detected by port | M4 | |
| R39 | Owner preemption | M4 | |
| R40 | Eviction stops processes only, head of queue | M4 | Safety invariant. |
| R41 | Maximum hold, idle expiry | M4 | |
| R42 | Dead holders recovered without a daemon | M4, M6 (containers) | S8. |
| R43 | Notifications through the next tool call | M4 | Delivered by the M3 hook. S6. |
| R44 | Commands declare their resources | M4 | |
| R45 | Atomic multi-resource grants | M4 | |
| R46 | Lane and server limits, idle servers expire | M2 (lanes), M4 (servers) | |
| R47 | Host and devcontainer runners, same paths | M2 (host), M6 | S7. |
| R48 | One container per project, claim step | M6 | F1, F2. |
| R49 | Never start or stop a container unexpectedly | M3 (guard), M6 | Safety invariant. |
| R50 | Ports published at creation | M6 | F3. |
| R51 | Named team commands | M4 | |
| R52 | Composed `AGENTS.md`, edit detection | M3 | |
| R53 | Personal content never dirties the team repository | M3 | S13. |
| R54 | Team guards and hooks with requirements | M3 | S9. |
| R55 | Syntax-tree guard decisions, fail closed | M3 | |
| R56 | Harness parity suite | M3 | Claude Code, Codex, Grok and OpenCode. Declarative adapters join it in M12. |
| R57 | Harnesses without hooks | M12 | The instructions themselves exist from M3. |
| R58 | Lane agents cannot disturb the owner checkout | M3 | Safety invariant. |
| R59 | `reference-transaction` hook | M3 | S3, risk 3. |
| R60 | Pair sessions, granted only by the human | M3 | |
| R61 | Pair session limits | M3 (refusals), M4 (seat 0) | |
| R62 | `move-to-lane`, `try` | M9 | |
| R63 | Human approval for workspace self-modification | M3 (pair refusal), M9 (with delegation) | |
| R64 | Delegation | M9 | |
| R65 | Roles | M9 | |
| R66 | Personal plans, notes and skills stay private | M10 | |
| R67 | Gitignored secrets, read-only links | M2 (links), M3 (guard) | F10. |
| R68 | Guards stop reading or echoing secrets | M3 | F21. |
| R69 | Change sets | M9 | |
| R70 | Generated contracts never hand-edited | M9 | |
| R71 | `gh` and `glab`, exact-head proof | M2 (proof), M9 (MR creation and linking) | |
| R72 | Publication policy | M3 (default: ask), M9 (configurable) | |
| R73 | Shared services as modules, cannot be taken down | M10 | |
| R74 | Per-lane ports, URLs and hostname | M4 | |
| R75 | Stand-in modules | M10 | |
| R76 | Team MCP servers, isolated browser per session | M10 | F19. |
| R77 | Session records, resume without IDs | M2 (records), M3 (resume) | |
| R78 | `aw finish` | M2, M4 (lease release) | |
| R79 | Park and unpark | M2 | |
| R80 | Crash and reboot recovery | M2 (sessions), M4 (leases) | |
| R81 | Status view | M2 | |
| R82 | Plan mechanism | M10 | |
| R83 | Plans default to individual, promotion | M10 | |
| R84 | Opting out of plans | M10 | |
| R85 | Workspace-design skill | M11 | |
| R86 | Readiness-audit skill | M11 | |
| R87 | `aw rehearse` | M11 | |
| R88 | Skill output only through human review | M11 | |
| R89 | `aw doctor --projects` | M11 | |
| R90 | Linux and macOS, amd64 and arm64, real tests | M0 onward | See .github/workflows. |
| R91 | Tests without Docker; separate Docker end-to-end suite | M0 (unit, acceptance), M5 (end-to-end) | |
| R92 | Black-box acceptance suite | M0 onward | See acceptance/README.md. |
| R93 | `--json` and stable exit codes | M1 onward | Each command lands with both. |
| R94 | Safety model stated plainly | M3 (`docs/safety.md`), M12 (complete) | The README states it from v0.1. |
| R95 | Workspace audit | M12 | Added after 0.2.1. |
| R96 | The daily `aw` skill | M12 | Added after 0.8.1. |

## Go module layout

### 4.2 Packages

```
cmd/aw/                     main: hot-path dispatch, then cli
internal/
  cli/                      command tree, flags, human and --json output through ui.Out, exit codes
  app/                      flows across components: init, new, attach, finish, sweep, serve, setup, pair
  problem/                  what aw cannot or will not do, what it protects, and the fix
  config/                   layers, strict schema, locks, provenance, compiled cache (writer and reader)
  state/                    SQLite store, schema versions, migrations, backup, journal, typed queries
  workspace/                finding the owner checkout and lane root, the layout, path canonicalization
  gitx/run/                 the Git subprocess wrapper, for operations that need Git's full logic
  gitx/branches/            whether a branch exists and what it was called before, without starting Git
  gitx/gitenv/              keeping Git's repository-local environment out of other commands
  sessions/                 who is asking (harness and session), and whether a recorded session runs
  lanes/                    lane records, worktrees, links, naming, pool, claim, sweep, change sets
  evidence/                 merge proof: ancestry, patch equivalence, forge exact head
  forge/                    gh and glab, read-only: change requests and their heads
  broker/                   resources, seats, queue, leases, preemption, expiry, recovery, notifications
  procs/                    starting, tracking and stopping process groups; readiness; keepers
  providers/                provider interface, postgres, redis, external (through extproto)
  lifecycle/                lifecycle hooks, install stamps, journaled steps, background runner
  runners/                  runner interface, host, devcontainer (identity, claim, mount and port checks)
  subprocess/               running a program to completion: timeouts, output, errors that name the tail
  policy/                   the decision path and its rules
  shell/                    mvdan.cc/sh wrapper: commands, redirects, literal paths, unknowns
  harness/                  hook payloads of every harness, declarative adapters, decisions, hook config
  harness/descriptor/       each harness as data: session variable, hook file, sandbox, directories, skills
  harness/launch/           launching and resuming each harness (uses subprocesses, so not hot-path safe)
  mux/                      terminal multiplexers: herdr, tmux, command templates
  compose/                  AGENTS.md block, import files, skills, MCP config, managed-file hashes
  sandbox/                  each harness's sandbox, opened exactly to the lane and the state
  doctor/                   checks with fixes, timings
  inspect/                  project facts for onboarding (M11), rehearsal (M11)
  audit/                    suggestions about a configuration, and the changelog since its last audit
  upgrade/                  pins, changelog, managed-file regeneration, migration orchestration (M8)
  launcher/                 the embedded bin/aw template, fetch and verify (global proxy, setup)
  extproto/                 extension protocol client: verbs, JSON request and response, timeouts
  modules/                  module manifests and installation (M10)
  plans/                    the plan convention: Status blocks, the index, the checker
  platform/                 OS specifics: process identity (PID and start time), ancestry, memory, boot
  timing/                   phase timings for AW_DEBUG=1 and aw doctor --timings
  ui/                       ui.Out, progress, tables, prompts, terminal detection, colors, safe text
  archtest/                 tests only: the dependency rules (§4.3) and the source check
modules/                    first-party module content (data, M10)
acceptance/                 separate Go module: runner, scenarios, stubs, fixtures, tools
  bench/                    benchmark harness and budgets.toml, inside the acceptance module
docs/dev/                   spikes, the macOS checklist, contributor notes
```

### 4.3 Dependency direction

Each line imports only from the lines below it. `archtest` reads this block and fails if
`go list` finds an import between `internal` packages that goes across a line or up.

```
cmd/aw
cli
app
doctor
lanes · audit
broker · harness · inspect · lifecycle · runners
compose · evidence · gitx/branches · mux · procs · providers · sessions
config · extproto · forge · gitx/run · modules · policy · sandbox · state · ui
gitx/gitenv · harness/descriptor · harness/launch · launcher · plans · platform · problem · shell · subprocess · timing · upgrade · workspace
```

In words: `cmd/aw` dispatches the hot path to `harness` and everything else to `cli`; `cli`
renders what `app` and the components return; `app` holds the flows that span components;
`harness` reaches `policy` and `shell`, which decide a tool call; and the last line imports
nothing of aw's own.

Rules, checked by a test that runs `go list -deps`:

1. Leaves (`config`, `state`, `workspace`, `gitx/run`, `gitx/gitenv`, `extproto`, `platform`,
   `ui`, `timing`, `problem`, `harness/descriptor`, `subprocess`, `sessions`) import only other
   leaves.
2. Components do not import `app` or `cli`. Flows that touch several components live in `app`.
3. **The hot path is `cmd/aw` → `harness` → `policy` → `shell`, plus read-only use of `config`,
   `state`, `sessions`, `workspace`, `gitx/branches`, `gitx/gitenv` and `problem`.** None of these packages except
   `cmd/aw` may import `os/exec`, `net` or `net/http`, directly or transitively. This is why `gitx/run` and
   `harness/launch` are separate packages. It enforces R2 for hooks structurally. `cmd/aw`
   may not import them directly, but it also links the command tree (`cli`, whose flag library
   imports `net`, and later `app`, which reaches `os/exec`), so it cannot meet the transitive rule.
   Rule 4 keeps that code from running on the hot path, and T3 measures what its package
   initialization costs. Two third-party packages are exempt, by the spec owner's decision of
   2026-11-07: `modernc.org/libc` (the C library under `modernc.org/sqlite`, which imports
   `os/exec` for `system()` and `popen()`, never called by SQLite) and `github.com/google/uuid`
   (which imports `net`). The check does not descend into them; any other path to a forbidden
   package still fails, and the allowlist lives in `internal/archtest`.
4. `cmd/aw` checks for `hook` and `git-hook` as its first argument and dispatches before the command
   tree is built, so the CLI framework's setup cost never reaches the hot path.
