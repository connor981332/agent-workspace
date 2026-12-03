# Architecture review

An audit of how aw's code is organized, done because the architecture has never had dedicated
attention: features were built one at a time, against milestones, each wiring itself in. This file
records findings only. It deliberately prescribes nothing. The owner's direction is recorded
below, and the work it calls for is planned in [architecture.md](architecture.md).

## Status

**State:** PLANNED

**Updated:** 2026-12-02

**Branches / MRs:** #158 (this review, the owner's direction and the plan). Findings first taken at
`master` 54856b1 (after #109), re-measured at dc90a83 (after #157, 0.7.0 plus 31 commits). #157
resolved the quick fixes in F2 and F8, marked below.

**Done:** The audit: dependency graph, package sizes, abstractions, duplication, output, errors,
subprocesses, sessions, tests, and the drift between §4 of
[release-candidate.md](release-candidate.md) and the code. Findings below, with counts and
references from dc90a83. The owner's direction.

**In progress:** Nothing here. The work is tracked in [architecture.md](architecture.md).

**Next step:** None in this file. It stays findings-only: follow
[architecture.md](architecture.md), whose phases cite these findings by number. Counts here are a
snapshot; re-run [How these were measured](#how-these-were-measured) before relying on one.

## Owner's direction

Recorded on 2026-12-02.

The owner agrees with the findings and wants the changes made in one plan, in six phases, in this
order. The order matters more than the grouping: each phase makes the next one cheaper.

The first phase is a message and fix type (F4). Something like `Problem{What, Protects, Fix}`
replaces the `" → "` string convention and the seven ad-hoc message and fix types. It comes first
because every later phase moves code that produces messages. Code that moves adopts the type as
it moves; code nothing touches migrates over time.

The second phase builds the application layer (F1), and is the one that needs real design. One
constructor returns a fully wired `lanes.Manager` and replaces the ones assembled by hand. The
flows that cross components (serve, try and move-to-lane, onboarding, running in a container, and
the rest) move out of `cli` into `app`, one command at a time, until `cli` holds flags and
rendering only. Progress from components reaches `ui.Out` instead of callbacks pointed at
standard error.

The third phase gives each harness one descriptor (F2), which a test checks for completeness and
which everything that keeps its own list of harnesses reads instead, and adds a `Runner` interface
(F3) with host and devcontainer implementations. The hook path must still never reach `os/exec`,
so `harness/launch` stays a separate package.

The fourth phase adds `internal/sessions` (F5), which owns session records, the liveness check and
session identity. The raw SQL in `lanes` moves behind `state` or `sessions`.

The fifth phase sends all output through `ui.Out` (F6): no raw `fmt.Fprint` in commands, the
dashboard on `ui.Table`, one confirmation prompt helper, and terminal detection only in `ui`. This
is also the foundation for a richer terminal interface later, built in Go.

The sixth phase makes the specifications and `archtest` match the code (F9): §4.2 of the
release-candidate plan and `docs/spec/architecture.md` describe what was built, and `archtest`
entries for packages that do not exist are removed or fixed. Unit tests for the untested packages
F9 lists are added by whichever phase touches each package.

F7 (subprocesses run ad hoc, `context.Background()` inside components) is not a phase of its own;
its parts go where they belong in phases 2 and 3.

This is a refactor. Behaviour does not change, and nothing is rewritten in another language.

## Summary

The foundations were designed, and a test holds them in place. The middle, where features meet, was
never built as planned, so each feature wired itself up in `internal/cli` or in `internal/lanes`.
That, more than copied code, is why the features feel disjointed.

| Suspicion going in | Finding |
|---|---|
| There is no terminal UI module. | Partly wrong. `internal/ui` exists and `ui.Out` is well designed, but most output bypasses it (F6). |
| Harnesses are not abstracted behind one interface. | Right, though not in the way expected. Hook payloads have an adapter table; everything else a harness needs is split by concern across 8 packages (F2). |
| There is duplicate code everywhere. | Partly right. Little large-scale cloning; much small re-implementation, and one copy that had drifted from the others (F8, now resolved). |
| The features are disjointed. | Right. The layer the plan gave cross-component flows to never materialized (F1). |

Size at dc90a83: 35,699 lines of non-test Go in `internal/` and `cmd/` (34,201 at 54856b1),
4,765 lines of unit tests, 397 acceptance scenarios.

## What is solid

Recorded so that the plan knows what not to disturb.

- **Dependency rules are enforced, not remembered.** `internal/archtest` checks with `go list` that
  leaves import only leaves, that no component imports `app` or `cli`, and that the hot path never
  reaches `os/exec`, `net` or `net/http`.
- **`policy` is pure.** It imports only `shell` and `workspace`. Rules are a list of functions
  returning a `Decision`, and `Decide` turns a panic into a deny (`internal/policy/policy.go:188`).
- **`state` is well factored.** Typed query functions over `Querier` and `*sql.Tx`, schema
  versions and migrations. SQL escapes it in five places only (F5).
- **Git is centralized** in `gitx/run`, with a structured `Error`, output tails and kept logs. It
  is bypassed twice (F7).
- **`ui.Out` is a good renderer** for both audiences: steps redrawn live for a person, plain stable
  lines for an agent or a pipe, and a log of every run (`internal/ui/out.go`).
- **The acceptance suite is broad**: about 400 black-box scenarios driving the real binary, traced
  to requirements.
- **Shared helpers exist now** (#157): `workspace.Exclude`, `workspace.WriteFile`,
  `workspace.MatchPath`, `shell.Quote`, `ui.Plural`, `ui.FirstLine` and `ui.AgentEnv`.

## Findings

### F1. The application layer was planned but not built; `cli` and `lanes` fill the gap

§4.2 of the release-candidate plan gives `internal/app` the "flows across components: new, attach,
finish, sweep, serve, setup, pair", and §4.3 says flows that touch several components live there.

- `internal/app` has three files: `init`, `setup` (Git hooks and workspace registration) and
  harness hook configuration.
- `internal/cli` is 9,551 lines and imports 29 internal packages. It holds domain logic, not only
  argument parsing and output:
  - `serve.go`: starting servers, provisioning, seat environments, URLs, start order.
  - `owner.go`: `aw try` and `aw move-to-lane`, setting files aside and restoring them with Git.
  - `onboarding.go` (1,117 lines): the rehearsal exercise, teardown, recycling, hook timing.
  - `containers.go`: every path that runs a command in a container (F3).
- `internal/lanes` became a second orchestration layer. It imports `compose`, `config`, `evidence`,
  `forge`, `gitx/run`, `inspect`, `lifecycle`, `platform`, `providers`, `sandbox`, `state`,
  `timing`, `ui` and `workspace`. It is 5,905 lines, and `Manager` has 83 methods.
- `lanes.Manager` is assembled in 8 places with different fields set: some without `Store`, some
  without `Seats` or `Progress` (`cli/pull.go:31`, `cli/onboard.go:119`, `cli/onboarding.go:280`,
  `cli/lanes.go:21`, `cli/dashboard.go:36` and `:41`, `doctor/doctor.go:211` and `:230`). Which
  methods work depends on which fields a caller filled. `Progress` is then set at 8 more sites,
  each with its own prefix (`cli/adopt.go:45`, `cli/push.go:51`, `cli/lifecycle.go:186`,
  `cli/lanes.go:89` and `:258`, `cli/pull.go:33`, `cli/use.go:55`, `cli/run.go:140`).
- Cross-component dependencies are injected as function fields wired in `cli`:
  `Manager.Seats`, `Manager.Progress`, `broker.Broker.ListeningIn`, `broker.Broker.ReleaseToken`,
  and `lifecycle.Runner`'s `Seats`, `Provision` and `InContainer` (`cli/lanes.go:22`,
  `cli/serve.go:41`, `cli/lifecycle.go:214`).
- `doctor` imports 14 internal packages, reaching into `lanes`, `lifecycle`, `runners`, `compose`,
  `forge` and `state` directly.

Consequence: a flow exists only as the cobra command that implements it. Reusing one from another
command, from `doctor` or from a test means reassembling its wiring by hand.

### F2. Harness knowledge is organized by concern, not by harness

| What aw knows about a harness | Where |
|---|---|
| Hook payload parsing, replies, whether it can ask | `harness/adapter.go:48` (the adapter table) |
| Resume flags, first-prompt flags, sandbox flags | `harness/launch/launch.go` (a `switch` per function) |
| Hook event names and the hook command | `app/harnessconfig.go:15`, `:23` |
| OpenCode's plugin | `app/harnessconfig.go:28` |
| Hook configuration file per harness | `sandbox/hooks.go:15` |
| Sandbox and settings files | `sandbox/sandbox.go:27` |
| Skills and commands, per harness format | `compose/compose.go:424` |
| Instruction import file | `compose/compose.go:30`, `:251` |
| Session ID environment variable | `cli/attach.go:28`, and `CODEX_THREAD_ID` again at `cli/state.go:80` |
| "An agent is running me" | `ui/agent.go:9` (`agentMarkers`) |
| Harness directories to materialize in a lane | `lanes/materialize.go:23` |
| Harness directories to recognize when inspecting | `inspect/inspect.go:351` |
| Harness-specific branches | `app/harnessconfig.go:102`, `harness/hook.go:536` |

- The list of supported harnesses is declared 8 times: `harness.Harnesses`
  (`harness/hook.go:30`), `knownHarnesses` (`cli/onboard.go:63`), the adapter map, `harnessEnv`,
  `agentMarkers`, `sandbox.HarnessFiles`, `inspect.harnessConfig` and `lanes.workspaceRoots`.
  Nothing checks that they agree.
- Adding a harness touches about 10 files in 8 packages.
- **Resolved in #157:** the two "is an agent running me" checks used different lists. There is now
  one environment check, `ui.AgentEnv` (`ui/agent.go:18`), which decides output format and which
  `agentContext` (`cli/pair.go:33`) uses before adding process ancestry for refusals.
- Part of the split has a real cause: the hook path must stay free of `os/exec` (§4.3 rule 3), so
  `harness/launch` is separate by design. The spread beyond that boundary has no such cause.
- §4.2 planned `harness/` as an "adapter interface; claude/, codex/, grok/, opencode/". The code has
  one file of functions in a struct.

### F3. There is no runner abstraction

§4.2 planned `runners/` as a "runner interface, host, devcontainer". There is none.

- The module has two interfaces in 36k lines: `state.Querier` and `providers.Provider`.
- `Runner == "devcontainer"` (or `!=`) is tested 16 times in 12 files, including
  `broker/broker.go`, `audit`, `config`, `doctor`, `lanes/env.go`, `lanes/rehearsal.go`, and
  `cli`'s `run`, `serve`, `onboard`, `onboarding`, `team` and `containers`.
- Running something in a project's container has three paths, all in `cli`:
  `runProject` (`cli/containers.go:113`) for `aw run`, `intoContainer` (`:175`) for servers, and
  `hookInContainer` (`:147`) for lifecycle steps, which `lifecycle` reaches through an
  `InContainer` callback (`lifecycle/lifecycle.go:395`).
- Docker's environment is passed by mutating the process environment (`cli/containers.go:103`,
  `setEnv`).
- Docker is named in 13 non-test files.

### F4. "Every message names its fix" is a string convention, not a type

- About 348 formatted strings embed the fix after `" → "`.
- Eight sites parse it back out with `strings.Cut(…, " → ")`: `cli/output.go:41`,
  `harness/hook.go:479`, and six in `doctor/doctor.go` (`:102`, `:214`, `:238`, `:241`, `:286`,
  `:289`). Four more build the arrow from separate fields: `config/errors.go:27`,
  `extproto/extproto.go:59`, `lifecycle/prereq.go:64`, and `cli/doctor.go:50` with
  `cli/setup.go:170`.
- At least seven types carry their own message and fix fields: `config.Error`, `doctor.Check`,
  `lifecycle.PrereqResult` (`prereq.go:36`), `inspect.Finding` (`inspect.go:54`),
  `audit.Suggestion`, `state.ReadOnlyError`, `policy.Decision`; `extproto` failures carry an
  `error` and a `fix` in its protocol.
- Custom error types are few (eleven, four of them only for exit-code classification in `cli`).
  Two decisions are made by matching error text: `cli/onboarding.go:885` (`"in line for"`, the
  text of a message built at `cli/serve.go:376`) and `providers/postgres.go:219` (matching
  `psql`'s own output, which is legitimate).
- Consequences: a message whose own text contains an arrow splits in the wrong place wherever it
  is cut. One exists (`config/config.go:1065`, the server cycle); today it reaches only paths that
  read `config.Errors` field by field, so the hazard is latent. AGENTS.md's rule that a message says
  what it protects has no field to live in, so nothing can check it.

### F5. Sessions have no home

§4.2 planned `sessions/` for "session records, attachments, generations, handoffs, recap model". It
does not exist; `archtest` still lists it in the hot path.

- Session records are read or written in 14 files across `cli`, `lanes` and `harness`.
- "This session is running" (`State == state.SessionActive && Alive()`) is written out 9 times:
  `cli/serve.go:55`, `cli/dashboard.go:542`, `cli/run.go:209`, `cli/resume.go:50`,
  `cli/whoami.go:72` and `:92`, `harness/hook.go:460`, `lanes/sessions.go:27`,
  `lanes/claim.go:316`. "A live pair session" is a variant of it in 3 of those.
- `lanes` writes the sessions and lane-data tables with raw SQL instead of through `state`:
  `lanes/claim.go:864`, `lanes/sessions.go:36`, `lanes/sweep.go:890`, `:1003`, `:1006`.
- Session identity (which harness, which ID, from which environment variable) is worked out in
  `cli/attach.go`, separately from the harness adapters that parse the same harnesses' payloads.

### F6. Output for the two audiences depends on each command

AGENTS.md's "Two audiences" section is implemented per command, by discipline.

- `ui.Out` is constructed at 13 sites. `cli` has 285 raw `fmt.Fprint` calls.
- Files with the most direct printing and no `ui.Out`: `whoami.go` (14), `serve.go` (13),
  `modules.go` (13), `resume.go` (11), `config.go` (11), `lifecycle.go` (9), `run.go` (9),
  `owner.go` (8).
- The dashboard, the main human view, renders its own table layout (`cli/dashboard.go`) rather
  than `ui.Table`.
- Progress from components arrives through `Progress func(string)` callbacks that `cli` points at
  standard error (F1 lists the 8 sites), outside `ui.Out`'s steps.
- Terminal detection happens in 8 places outside `ui` (`cli/resume.go:94`, `cli/onboard.go:81`,
  `:275`, `cli/lanes.go:242`, `:315`, `runners/host.go:36`, `runners/devcontainer.go:903`,
  `procs/keeper.go:83`).
- Components write to `os.Stdout` or `os.Stderr` directly in 4 files (`runners/host.go`,
  `runners/devcontainer.go`, `lanes/claim.go`, `harness/githook.go`).
- 33 of 68 cobra command definitions accept `--json`. JSON errors are centralized
  (`cli/output.go`), JSON results are shaped per command.
- There is one confirmation prompt helper, local to `cli/onboard.go:273`, and two more prompts
  written inline (`cli/lanes.go:249`, `:318`).

### F7. Subprocesses other than Git are run ad hoc

- 39 `exec.Command` sites outside `gitx/run`, across 20 files, each choosing its own timeout,
  stderr capture and error wording. The heaviest: `procs` (6), `providers` (6), `cli` (8),
  `forge` (3).
- Git is run directly twice despite `gitx/run`: `doctor/doctor.go:402`, `:734`. (The third,
  `cli/onboard.go:51`, is gone.)
- Package-level mutable state set from other packages: `run.ExtraEnv` (set in
  `lanes/refs.go:34`), `run.LogDir` (set in `cli/config.go:35` and `cli/state.go:51`).
- `context.Background()` inside components: `doctor` (6), `lifecycle` (5), `procs/keeper` (2),
  `state`, `gitx/run`, `lanes/materialize`, `lanes/rehearsal`. Cancellation from the command does
  not reach that work.

### F8. Small re-implementations, one of which had drifted

**Resolved in #157**, except the last row.

| Helper | Copies at 54856b1 | Now |
|---|---|---|
| POSIX single-quoting | 4 | `shell.Quote` |
| Adding lines to `info/exclude` | 4 | `workspace.Exclude`, append-only, through Git's common directory |
| `**` path matching (`segmentsMatch`) | 2 | `workspace.MatchPath` |
| `plural` | 3 | `ui.Plural` |
| `firstLine` | 3 | `ui.FirstLine` |
| Write a file only when its content changed | 5 | `workspace.WriteFile` |
| Merging into ignore files | `app/init.go` (`ensureIgnored`) beside the above | Still separate: it merges into a committed `.gitignore`, not the exclude file. |

The `info/exclude` copies had disagreed: `compose` rewrote the whole shared file, which could erase
another claim's entries, and `sandbox` and `runners` assumed `<dir>/.git` was a directory, which
fails in a worktree. Both are fixed by the shared helper.

### F9. Gaps and drift

- Packages without unit tests: `doctor` (845 lines), `procs` (369, starts and stops process
  groups), `modules` (272), `plans` (179), `extproto` (64), `timing` (58), `harness/launch` (44).
  (`mux` has tests since 54856b1.) The acceptance suite covers some of their behaviour from
  outside.
- §4.2 of the release-candidate plan and `docs/spec/architecture.md` describe code that does not
  exist: `app` owning the flows, a runner interface, per-harness adapter packages, `sessions`, a
  `gitx` package reading Git without subprocesses. `archtest` lists `internal/sessions` as a
  hot-path package, which does not exist, so that entry checks nothing. `internal/gitx` has no
  files of its own; its entries now cover only `gitx/gitenv`, added since 54856b1.
- Function length is not a problem in general. The longest at 54856b1:
  `config.(*Config).check` (295 lines), `shell.(*walker).cmd` (218), `harness.resolveScope` (215),
  `lanes.(*Manager).Claim` (164).

## How these were measured

From the repository root, non-test Go files only unless stated.

- Sizes: `git grep -c '' <rev> -- 'internal/*.go' 'cmd/*.go' ':!*_test.go'`, summed; the same
  with `'*_test.go'` for unit tests. Scenarios: `.txtar` files under `acceptance/scenarios`.
- Import graph: `go list -f '{{.ImportPath}}|{{range .Imports}}{{.}} {{end}}' ./internal/... ./cmd/...`
- `lanes.Manager` assembly and progress: `grep -rn 'lanes\.Manager{'` and `grep -rn '\.Progress = '`.
- Same-named functions across packages: list `^func name(` definitions, keep names defined more
  than once, then compare bodies by hand.
- Harness knowledge: `grep -rnE '"(claude|codex|grok|opencode)"'` and grep for each harness's
  directories, files and environment variables.
- Runner branching: `grep -rn 'Runner == "devcontainer"\|Runner != "devcontainer"'`.
- Arrow convention: `grep -rn '→'` restricted to `Errorf`, `errors.New` and `fmt.` calls; parsers
  with `grep -rnE 'Cut\([^,]+, " → "\)'`.
- Output: count `fmt.Fprint` against `ui.NewOut`, `ui.Plain`, `*ui.Out` per `cli` file; terminal
  detection with `grep -rn 'IsTerminal'` outside `internal/ui`.
- Subprocesses: `grep -rn 'exec\.Command'` outside `internal/gitx/run`.
- Session liveness: `grep -rnE 'State == state\.SessionActive|\.Alive\(\)'` outside `internal/state`.
