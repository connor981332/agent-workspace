# Architecture plan

How aw's code gets the middle layer it was designed with: one message and fix type, an
application layer that owns the flows between components, one place for each harness's
knowledge, a runner interface, a home for sessions, one output path, and specifications that
describe what was built. The findings are in [architecture-review.md](architecture-review.md),
cited here as F1 to F9. The owner's direction, recorded there, sets the six phases and their order.

This is a refactor. Behaviour does not change, and nothing is rewritten in another language.

## Status

**State:** FULLY IMPLEMENTED

**Updated:** 2026-12-03

**Branches / MRs:** #158 (this plan, the review and the owner's direction). Phase 1: #159.
Phase 2: #160. Phase 3: #161. Phase 4: #162. Phase 5: #163. Phase 6: #168.

**Done:** Phase 1, every done-criterion met. Differences from the plan as written:
- Each phase is one branch and one PR, with one commit per planned PR step (1.1 to 1.4), so that
  the four-platform CI runs once per phase, as the owner prefers for milestones; acceptance and
  unit tests run locally after every step.
- The ratchet table starts from counts of string literals in parsed source, which differ slightly
  from the review's grep: `cli` 135, `lanes` 91, `policy` 56, `runners` 39, `state` 8.
- 1.3: `lifecycle.Incomplete` keeps the log's tail after the fix by wrapping the problem, which
  `problem.From` reads as before. `state.UnreadableError` and the state's other messages moved too,
  so that `state` reaches zero.
- 1.4: notes on allowed calls are built from problems as well, so that `policy` reaches zero. An
  ask that becomes a deny, for a harness that cannot ask, keeps its text: the fix becomes the
  original fix, then the reason and the fix that applies, joined with `problem.Arrow`. Team guards'
  messages are the team's own text, read with `problem.Parse`.
- Arrow ratchet after phase 1: `cli` 133, `lanes` 91, `runners` 39, `providers` 24, `harness` 15,
  `app` 9, `mux` 8, `launcher` 6, `broker` 5, `workspace` 4, `modules` 3, `compose` 3, `config` 2
  (the server cycle joins names with an arrow), `upgrade` 2, `procs` 2, `inspect` 2, `problem` 1.
- Bench (relative to master 16ac762): every operation passes; hook p50 13.3 ms against 14.2 ms.

Phase 2, every done-criterion met. Differences from the plan as written:
- Order. Holding seats provisions resources, which starts servers, which may run in containers,
  so 2.1 moved that whole cluster (the plan's 2.3, 2.5 and 2.6's helpers) into `app` together with
  `app.Open`. Then 2.2 `lanes.New`, then progress (the plan's 2.4), then the command flows in
  four commits (setup, snapshot, team commands, keeper, modules and webhooks; serve's release and
  the owner flows; running and launching; onboarding, setup and upgrade), then `doctor` and the
  boundary rules.
- `Options` has no `Out`, and flows take the writers they print to, as their callers did. Which
  writer progress goes to, and its prefix, differ by command, so `app.ReportProgress(m, out,
  prefix)` sets it per command and the source check keeps it in `app`. Giving `Open` an `Out` and
  flows one output path is phase 5's work. One difference in output: every progress line is now
  cleaned of control characters, as `aw sweep`'s already was.
- Not every flow has the request and result shape yet: the moved flows keep their signatures,
  with the cobra command replaced by a context and writers. Exit-code types stay in `cli`; a flow
  that ran and failed returns it separately where `cli` must map it (`app.RehearseLane`).
- `holder` and `pairSession` stay in `cli`: they read the session identity from the environment,
  which phase 4 gives a home in `internal/sessions`.
- `app` has thin wrappers over a few component calls (`CheckMux`, `HarnessArgs`, `ResumeArgs`,
  `PromptArgs`, `ProcessStart`, `RunHost`, `OtherHooks`, `ApplyCompose`, `ApplySkills`), so that
  `cli` imports none of those packages. Phase 3's descriptors and `Runner` replace the launch and
  runner ones.
- `setEnv` is gone: a container command off a terminal passes the lane's environment to the
  docker client through `procs.KeepSpec.Env`, which is never serialized onto a command line.
- `doctor` runs only through `app.Doctor`, which supplies the lane checks, so `Options.Lanes` is a
  function `app` fills in rather than something `cli` passes.
- Contexts: `removeMaterialized` and `checkIsolated` take the caller's; lifecycle's records and
  `Runner.After` use `context.WithoutCancel(ctx)`; the keeper's two remaining
  `context.Background()` calls say why. The rule is a hard rule over `doctor`, `lifecycle`,
  `lanes` and `procs`.
- `cli` still imports 13 components, each listed in archtest's `cliComponents` with the reason:
  `lanes`, `lifecycle`, `launcher`, `audit`, `doctor`, `shell`, `policy`, `plans`, `broker`,
  `upgrade`, `modules`, `inspect` and `harness`, almost all for result types and constants.
- Scenarios: the ones the plan names were already covered. `doctor/names-fixes` runs `aw doctor`
  on an unreadable `state.db` and a broken configuration; `sweep/apply-shows-progress` and
  `cli/pull` hold standard output to JSON under `--json`; `runners/devcontainer-lane-exec` checks
  that the lane's environment reaches `docker exec` by name.
- Arrow ratchet after phase 2: `cli` 100, `app` 9 (moved messages became problems as they moved).
- Bench (relative to master 16ac762): every operation passes; hook p50 13.6 ms against 14.5 ms,
  `new-until-harness` 80.8 ms against 82.0 ms.

Phase 3, every done-criterion met. Five commits: the descriptor table, the runner, the subprocess
helper, the ref token in the context, and `procs` tests. Differences from the plan as written:
- The table is `internal/harness/descriptor`, a leaf that imports only the standard library, so
  that `ui`, `sandbox` and the hook path can read it. It has no hook events: every harness gets
  the same events from `harness`, and only Claude Code's need `MatchAll`. Launch, resume, prompt
  and sandbox arguments stay in `harness/launch`, keyed by name.
- Adding a harness touches the table, `harness/launch`, and the hook adapter in `harness` that
  parses its payloads. The adapter is code, not data, and `TestEveryHarnessHasAnAdapter` fails
  when it is missing.
- The source check refuses a slice or array literal naming two or more harnesses or their
  directories outside the table. It found two lists the review had missed: lanes' isolation
  exceptions and `sandbox.Remove`'s directories.
- `runners.Runner` has two methods, `Run` (an interactive command, exit status passed on) and
  `Supervise` (rewrite a server's `procs.Spec` to run where the project lives). `Host` supervises
  by doing nothing. A check made from configuration alone, such as validation, audit or the
  broker's container keys, uses `config.Project.InContainer` rather than a runner.
- `internal/subprocess` returns its own `*subprocess.Error` (missing, exited, exit code, standard
  error), and callers build the `Problem` with their own fix, so every message reads as before.
  It is a leaf. The allowlist for `os/exec` is per file, with a reason for each, in archtest's
  `execAllowed`: the terminal-attached host runner, `procs`' servers and keeper, lifecycle steps
  and prerequisite checks (process groups), and the detached background setup.
- `run.ExtraEnv` became `run.WithEnv(ctx, …)`. A `lanes.Manager` keeps the token it issued, so a
  command still issues at most one per Manager, and only that Manager's flows carry it.
- Scenario: `harness/parity` already runs each call through every harness, and the attach,
  sandbox and plugin scenarios cover each harness's files, so none was added.
- Arrow ratchet after phase 3: `runners` 35, `providers` 19, `mux` 7.
- Bench (relative to master 16ac762): every operation passes; hook p50 13.4 ms against 14.4 ms.
- Acceptance: `onboarding/rehearse-passes` failed once in the full suite on two of the five
  commits and passed alone six times out of six on each, so it is a flake under parallel load:
  its servers bind fixed ports inside Linux's ephemeral range. It is unrelated to this phase and
  left alone, as the rules for scenarios require.


Phase 4, every done-criterion met. Differences from the plan as written:
- `internal/sessions` holds the rules, not the records: the `Session` type, its columns and its
  queries stay in `state`, which owns the schema, and `sessions` reads them. It is a leaf: it
  imports `state`, `platform`, `problem` and the descriptor table, and never `os/exec`.
- The liveness rule is three functions: `Running` (active, and a process alive or none known),
  `Gone` (active, and every process gone: what `Recover` marks interrupted and status shows as
  interrupted) and `LivePair`. `lanes.Live` is gone.
- Identity: `IssuedBy` (which sessions the environment names), `Identify` (the one that is asking,
  checked against `--harness` and `--session`, with its PID), `Lookup` (a record by the harness's
  ID, or by the ID aw made up, which the hook adopts), `Encloses`, `Env` and `FromEnv` for
  `AW_SESSION` and `AW_SESSION_PID`, and `NewID` and `MadeUp` for the IDs aw makes up.
  `lanes.Identity` became `sessions.Identity`. `Identify`'s messages are problems, so `cli`'s
  arrow count drops to 92.
- `holder` and `pairSession`, which phase 2 left in `cli`, are `app.Holder` and
  `app.InPairSession`. `cli` passes its agent check as a function, so the process ancestry is
  still read only for a caller with no lane.
- The raw SQL in `lanes` became `state.InterruptIfActive`, `DetachSession`, `DetachLaneSessions` and
  `ForgetAllLaneData` (the names `InterruptSession` and `ForgetLaneData` were taken, with other
  meanings).
- `ui.AgentEnv` still reads `AW_SESSION` itself: `ui` may not depend on `state`. The source rule
  allows it there and nowhere else.
- New checks: liveness decided by hand (a comparison with `state.SessionActive`, or a session's
  `Alive()`) outside `sessions` and `state`; SQL text passed to `Exec` or `Query` outside `state`;
  `AW_SESSION` or `AW_SESSION_PID` written outside `sessions` and `ui`; and every package archtest
  lists must exist, so the hot path's `internal/sessions` entry checks real code.
- Decision 6: claim and sweep stay in `lanes`. They are transactions over lanes, sessions and
  repositories that `lanes` owns; `app` already builds the Manager, wires its seats and progress,
  and calls them. Moving them would shift several thousand lines without changing a boundary.
  Revisit if a second caller needs their steps composed differently.
- Bench (relative to master 16ac762): every operation passes; hook p50 13.38 ms against 14.30 ms.

Phase 5, every done-criterion met but one: the dashboard is not on `ui.Table`. Differences from
the plan as written:
- Five commits: `ui.Out` as a writer, and the prompt helpers; `cli` printing through `ui.Out`;
  streams handed to components; named JSON results; unit tests for `modules` and `plans`.
- `fmt.Fprint` in `cli` went from 285 to 0 in one step, so the check is a hard rule rather than a
  ratchet: no `fmt.Print*` in `cli`, and `fmt.Fprint*` only into a local buffer.
- `ui.Out` gains `Printf`, `Print`, `Println` and `Write`; `NewOut` returns an existing `Out`
  unchanged.
- `ui.Ask`, `ui.Confirm` and `ui.Interactive` replace the onboard and resume prompts and the two
  discard prompts. A rule refuses `ReadString` in `cli` and `app`.
- `ui.Terminal` is the one terminal check. A rule refuses `IsTerminal` outside `ui`.
- `Runner.Run` takes `runners.Stdio`, and `lanes` has a `Diagnostics` writer that `app` sets. A
  rule refuses `os.Stdin`, `os.Stdout` and `os.Stderr` outside `cmd/aw`, `cli`, `app` and `ui`,
  except the Git hook shim (`harness/githook.go`), which is its own process.
- The 27 JSON results are named types with their fields in the order the maps sorted them, so the
  output is unchanged byte for byte. Four are declared next to the command; `app` aliases the
  sandbox and compose results.
- Progress prefixes stay per command, as the owner's decision listed under
  [After this plan](#after-this-plan).
- Not done: the dashboard on `ui.Table`. `ui.Table` sizes columns to their content, while the
  dashboard pads to fixed widths (16, 20 and 30) and draws lines between rows, so moving it would
  change the output. Listed under [After this plan](#after-this-plan).
- Bench (relative to master 16ac762): every operation passes; hook p50 13.40 ms against 14.30 ms.
  The first run hung once in the preempt reset (`aw stop bench-evict` never returned); the rerun
  completed, and the hang has not recurred.

Phase 6, every done-criterion met. Differences from the plan as written:
- Two commits: the specifications describe the packages as built, then tests check them against
  the code.
- §4.2 of the release-candidate plan lists every package in `internal/`, `archtest` included.
  §4.3 states the layering as one block of nine lines, from `cmd/aw` down to the leaves; the
  leaves and the hot path's rules name the packages that exist (`gitx/gitenv`, not `gitx`).
- `docs/spec/architecture.md`'s overview shows `cli`, `app`, the components and the leaves, and
  says where the harness descriptors and their adapters live. Neither document describes
  per-harness adapter packages or a `gitx` that reads Git without subprocesses.
- New tests in `archtest/spec_test.go`: every package in `internal/` is named in §4.2, and none
  that does not exist; every import goes down §4.3's layers, never up, checked against `go list`.
  `TestListedPackagesExist` now requires each archtest entry to name an exact package.
- The hot path names `gitx/gitenv` rather than all of `gitx`, so `gitx/run`, which runs Git, no
  longer needs an exclusion.
- Every package F9 listed has unit tests, as does every other package in `internal/`.
- Acceptance: everything passes except the known `harness/mux-herdr-core` failure.

**In progress:** Nothing.

**Next step:** None in this plan. The owner's decisions that follow it are listed under
[After this plan](#after-this-plan).

## Rules for every phase

- **The acceptance suite is the safety net and does not change.** Every PR passes it unchanged:
  `cd acceptance && TMPDIR=~/.cache/aw-tmp go test -count=1 ./...`. A PR that needs to edit an
  existing scenario has changed behaviour; it stops and asks the owner. New scenarios may be added,
  and the ones this plan names are added before the code they protect moves, so that they pass on
  master first. `mux-herdr-core` fails on the owner's machine because it inherits a `PATH` with
  `herdr` and `hc`; a PR notes that failure and does not chase it.
- **Speed is checked, not assumed.** A PR that touches the hot path (`harness`, `policy`, `shell`,
  `config`, `state`, `workspace`), how commands open the workspace, or anything a read-only command
  runs, records `cd acceptance && go run ./bench -mode relative -baseline-aw <master build>` in its
  description.
- **One PR moves one thing.** Moves are mechanical where possible: a PR that moves code does not
  also change it, beyond adopting the new types. Each PR description cites the findings it closes.
- **Unit tests follow the code.** When a phase touches a package F9 lists as untested, that PR adds
  its first unit tests: `doctor` and `extproto` in phase 1, `doctor` and `timing` in phase 2,
  `procs` and `harness/launch` in phase 3, `modules` and `plans` in phase 5.
- **Checks over vigilance.** Each phase ends with rules a test enforces, so the next feature cannot
  quietly undo it. Rules about imports go in `archtest`'s `go list` tests. Rules about source (who
  constructs what, who calls what) go in a new `internal/archtest/source_test.go`, described below.
- **The plan is kept current.** Each PR updates this file's Status, and records any difference
  from the plan as written, as earlier plans do.

### The source check

`internal/archtest/source_test.go` parses the module's non-test Go files with `go/parser` (no type
checking, so it stays fast) and enforces two kinds of rule:

- **Hard rules**: a pattern may appear only in named packages. For example, a composite literal of
  `lanes.Manager` only in `internal/lanes`. A violation names the file, the line and the rule's
  reason.
- **Ratchets**: a count per package that may fall but not rise, from a table in the same file. The
  test fails when a count rises, and also when it falls without the table being lowered, so the
  table always states the truth and progress is visible in review. This is how "untouched code
  migrates over time" stays true without anyone tracking it.

## Decisions this plan makes

Conventional choices, made here so that they need no round trip. The owner can overturn any of
them.

1. **The message type lives in a new leaf package, `internal/problem`**, not in `ui`: `config`,
   `state`, `policy` and the hook path all produce problems, and it must import nothing but the
   standard library so the hot path may use it.
2. **Text stays byte-identical.** `Problem.Error()` renders `What → Fix`, exactly today's form.
   `Protects` is recorded but not printed in this plan, and no `--json` field is added: showing it
   would change output, which is a decision for after the refactor (see [After this
   plan](#after-this-plan)).
3. **Types with a JSON shape keep it.** `config.Error`, `doctor.Check`, `audit.Suggestion` and
   `inspect.Finding` are serialized and asserted by scenarios, so they keep their fields and gain a
   `Problem()` method rather than being replaced.
4. **`lanes.Manager` keeps its exported fields.** The rule that it is built in one place is
   enforced by the source check, not by unexporting fields, which would churn every caller for no
   extra safety.
5. **`doctor` stays a component.** Components may not import `app` (§4.3 rule 2), so `app` hands
   `doctor` what it needs through `doctor.Options` instead of `doctor` building a `Manager`.
6. **`lanes` keeps its own orchestration in this plan.** Phase 2 moves the flows in `cli`. Whether
   claim and sweep move up into `app` is decided in phase 4's design pass, once sessions have left
   `lanes`.
7. **Deliberate `context.Background()` stays, explicitly.** Some work must finish after the
   command is cancelled, such as `lifecycle` recording a step's end (principle 8: never fail on the
   way back out). Those sites become `context.WithoutCancel(ctx)` with a comment; the rest take the
   caller's context.
8. **No release per phase.** Phases land on master and reach the dev binary; releases follow in
   batches, as now.

## Phase 1: one message and fix type (F4)

**Intent.** "Every message names its fix" becomes a type the code can check, instead of an arrow
inside a string that eight sites cut back out. It goes first because every later phase moves code
that produces messages, and moved code adopts the type as it moves.

### Design

```go
package problem // internal/problem: a leaf; standard library only; allowed on the hot path

// Problem is something aw cannot or will not do, and what the reader does next.
type Problem struct {
	What     string // what is wrong or refused, in the reader's terms; no arrow
	Protects string // for a refusal, what it protects ("lane 03's uncommitted work"); else ""
	Fix      string // the one next step, an exact command where one exists; "" when none
	Err      error  // the cause, for errors.Is and errors.As and the log; never rendered
}

func New(what, fix string) *Problem
func Errorf(format string, args ...any) *Problem   // What from the format; a %w becomes Err
func (p *Problem) WithFix(fix string) *Problem
func (p *Problem) Protecting(what string) *Problem
func (p *Problem) Error() string                    // What, then " → " and Fix when there is one
func (p *Problem) Unwrap() error

// Carrier is a type that keeps its own shape (for --json) but can state its problem.
type Carrier interface{ Problem() Problem }

// From reads any error as a Problem: a *Problem or Carrier found with errors.As, else (until the
// ratchet reaches zero) the legacy text split at the first " → ", else the whole text as What.
func From(err error) Problem
```

Two details keep behaviour identical:

- **Wrapped problems keep their context.** `fmt.Errorf("claiming lane 03: %w", p)` prints
  `claiming lane 03: what → fix` today, and `--json` reports `claiming lane 03: what` as the
  message. `From` takes `Fix` from the `*Problem` it finds and `What` from the full text with the
  rendered fix removed from its end, so the message stays the same.
- **Only `From` cuts the arrow.** The legacy split moves into `From` and nowhere else, so a message
  whose own text contains an arrow (the server cycle, `config/config.go:1065`) is split correctly
  once it is a `*Problem`, and the transitional split disappears when the arrow ratchet reaches
  zero.

`Protects` gets one check now: the policy rules that deny are table-tested to set it. That is
where AGENTS.md's "a message says what it protects" matters most, and it is the first place the
field can be checked by a test rather than by review.

### How existing code migrates

| Today | After phase 1 |
|---|---|
| `fmt.Errorf("… → run x")`, about 348 sites | `problem.New(…, "run x")` or `problem.Errorf(…).WithFix(…)` where code is touched; counted by the arrow ratchet |
| `strings.Cut(msg, " → ")`: `cli/output.go:41`, `harness/hook.go:479`, six in `doctor` | `problem.From(err)` |
| `config.Error{Msg, Fix}` | unchanged shape; `Problem()` method; its `Error()` builds the same text |
| `state.ReadOnlyError{Reason, Fix}` | `Problem()` method; `Error()` unchanged |
| `lifecycle.PrereqResult.Unmet() string` | `Unmet() *problem.Problem` |
| `inspect.Finding`, `audit.Suggestion` | unchanged shape; `Problem()` method |
| `doctor.Check{Message, Fix}` | unchanged shape; built by `doctor.CheckOf(name, status, problem.Problem)` |
| `extproto` failure `{error, fix}` | returned as `*problem.Problem` with the extension's `fix` |
| `policy.Decision{Message}` | `Decision{Problem}`; `Message()` returns the same text for the adapters |
| `cli/doctor.go:50`, `cli/setup.go:170` building `msg → fix` by hand | `Problem.Error()` |
| `strings.Contains(err.Error(), "in line for")` (`cli/onboarding.go:885`) | `errors.As` on the queued error `cli/serve.go:376` builds |

`providers/postgres.go:219` matches `psql`'s own output, not aw's, and stays.

### PRs

1. **1.1 `internal/problem` and the source check.** The type, `From`, and unit tests that pin the
   rendered text against today's strings, including wrapped and arrow-in-message cases. `archtest`
   lists `internal/problem` as a leaf and as hot-path code. `source_test.go` arrives with its first
   rules: the arrow ratchet (string literals containing `" → "`, per package; at dc90a83: `cli`
   136, `lanes` 92, `policy` 58, `runners` 38, `providers` 24, `harness` 16, `state` 10, `app` 9,
   `mux` 8, `launcher` 6, `doctor` 6, `broker` 5, `workspace` 4, and under 4 in eight more). No
   call site changes.
2. **1.2 Readers.** `cli/output.go`, `doctor` and `harness/hook.go` read through `problem.From`.
   Hard rule: no `strings.Cut` on `" → "` outside `internal/problem`. First unit tests for `doctor`
   (F9): its conversion of errors into checks.
3. **1.3 The seven types.** `Problem()` methods and constructors as in the table above, the typed
   queued error, and first unit tests for `extproto` (F9): success, failure with a fix, unparseable
   output, timeout.
4. **1.4 Policy.** The denies in `policy` become `Problem`s with `Protects` set, and the
   decision-table test checks that every deny has it. This is the hot path, so the PR records the
   bench result for guard decisions.

### Done when

- `internal/problem` exists, is a leaf, and is allowed on the hot path; `archtest` passes.
- No `strings.Cut` on the arrow outside `internal/problem` (source check, hard rule).
- `config`, `state`, `lifecycle`, `inspect`, `audit`, `doctor`, `extproto` and `policy` state
  their problems through the type; `cli/output.go` and `doctor` read only `Problem`.
- No decision is made by matching aw's own message text.
- Every policy deny sets `Protects` (unit test).
- The arrow ratchet is in place, at zero for `policy`, `state`, `lifecycle`, `extproto` and
  `doctor`.
- `doctor` and `extproto` have unit tests.
- Acceptance unchanged and passing; bench shows no regression in guard decisions.

**Scenarios to add:** none needed: `config/server-cycle`, `config/strict-errors` and
`doctor/names-fixes` already pin the text and the `--json` shape this phase must keep. 1.1's unit
tests cover the wrapped and arrow-in-message cases, which no command reaches today.

## Phase 2: the application layer (F1, and F7's command-side half)

**Intent.** A flow exists once, in `internal/app`, and any command, `doctor` or a test can call it
without reassembling its wiring. `cli` is left with flags and rendering. This phase needs the most
design, so it gets the most here.

### Design

**Opening a workspace.** Today `cli` has three openers (`loadConfig`, `openForRead`,
`openForWrite`) and a `writeContext`. They become one:

```go
package app

type Mode int

const (
	ConfigOnly Mode = iota // workspace and configuration, no state (aw pull, aw config)
	Read                   // plus the state, read-only: never refreshes the cache, migrates or fetches
	Write                  // refreshes a stale compiled cache, opens the state for writing
)

type Options struct {
	Dir     string  // where the command runs; "" is the working directory
	Mode    Mode
	Version string  // the framework version, for the compiled cache
	Out     *ui.Out // where progress and steps go; app writes nowhere else. nil discards
	Lenient bool    // for recovery commands: return what could be opened, see Broken
}

type App struct {
	WS     *workspace.Workspace
	Cfg    *config.Config // nil only when Lenient and the configuration could not be read
	Store  *state.Store   // nil in ConfigOnly, and in Read when there is no state yet
	Out    *ui.Out
	Broken error          // Lenient only: why Cfg or Store is missing, as a Problem
	// unexported: the Manager and Broker, each built on first use
}

func Open(ctx context.Context, o Options) (*App, error)
func (a *App) Close() error
func (a *App) Lanes() *lanes.Manager   // the one fully wired Manager
func (a *App) Broker() *broker.Broker  // the one wired Broker
```

- `Open` does what the openers do now and nothing more, so a read-only command costs what it
  costs today (principle 5); `Lanes()` and `Broker()` are built on first use. `run.LogDir` is set
  in `Open` and nowhere else (F7).
- `Lenient` keeps recovery commands working when the configuration or state is broken
  (principle 2). Exactly the code that tolerates a broken workspace today opens leniently: `doctor`,
  which finds the workspace itself, and the paths in `upgrade` that only find it
  (`cli/upgrade.go:176`). 2.1 lists every such caller in its description; no command becomes
  stricter or more lenient. Everything else fails once, early, with the problem's fix.

**One Manager.** `lanes` gets a constructor, and the per-command switches move to the request they
belong to:

```go
package lanes

type Deps struct {
	WS       *workspace.Workspace
	Cfg      *config.Config
	Store    *state.Store // nil: read-only methods only, as today's store-less Managers
	Seats    func(ctx context.Context, l state.Lane, needs []string) (func(), error)
	Progress func(string)
}

func New(d Deps) *Manager
```

`AWHooksOnly` and `Onboarding`, set by `aw new` and onboarding on a shared Manager today, become
fields of `ClaimRequest`. `app.Lanes()` calls `New` with `Seats` pointing at `app`'s seat holding
and `Progress` at `a.Out`.

**Seats and the broker.** `holdSeats` (`cli/team.go:102`), `newBroker` (`cli/serve.go:41`),
`holder` and `pairSession` move into `app` as `(*App).HoldSeats(ctx, holder, needs)`,
`(*App).Broker()` and `(*App).Holder()`. The broker's `ListeningIn` and `ReleaseToken` callbacks are
wired there, once.

**Progress reaches `ui.Out`.** `ui.Out` gains `Progress(line string)`. On a pipe or for an agent it
writes the line as the callbacks do today, so the text is unchanged; for a person at a terminal it
becomes the running step's detail. The per-command prefixes (`aw: `, none for `aw pull`,
`aw: <lane>: ` for one sweep path) are kept with a prefix option on `ui.Out`; making them uniform
would change output and belongs to phase 5's design pass. Each command decides, as today, whether
progress is shown at all (for example not with `--json`), by the `Out` it passes to `Open`.

**Flows.** A flow in `app` has one shape:

```go
func (a *App) Serve(ctx context.Context, r ServeRequest) (ServeResult, error)
```

It takes a request struct (no flags), returns a result value (no printing to standard output),
reports progress to `a.Out`, and returns errors as `*problem.Problem` where it produces them. `cli`
parses flags into the request, calls the flow, and renders the result for a person or as JSON.
Exit-code classification (`usageError`, `queuedError`, `silentError`) stays in `cli`; a flow
returns a typed error and `cli` maps it.

**`doctor`.** `doctor.Options` gains `Lanes`, an interface of the two methods doctor calls
(`OwnerConfigDrift`, `CheckReadiness`), satisfied by `*lanes.Manager`. `cli` passes `a.Lanes()`.
`doctor` stops constructing a Manager, takes the caller's context instead of its six
`context.Background()` calls, and runs Git through `gitx/run` instead of `exec.Command`
(`doctor/doctor.go:402`, `:734`).

**Contexts (F7).** As each flow moves, the components it calls take the command's context:
`doctor`, `lifecycle`, `procs/keeper`, `lanes/materialize`, `lanes/rehearsal`. Where work must
finish after cancellation, `context.WithoutCancel(ctx)` with a comment (decision 7).

### Migrating call sites

| Today | After phase 2 |
|---|---|
| `openForWrite()`, `openForRead()`, `loadConfig()`, `writeContext` | `app.Open(ctx, app.Options{Mode: …})`, `*app.App` |
| 8 `&lanes.Manager{…}` literals in `cli` and `doctor` | `a.Lanes()`; in `doctor`, `Options.Lanes` |
| 8 `m.Progress = func…` assignments in `cli` | the `Out` passed to `Open` |
| `m.AWHooksOnly, m.Onboarding = …` (`cli/run.go:141`) | `ClaimRequest` fields |
| `newBroker(w)`, `holdSeats(…)`, `holder(…)` | `a.Broker()`, `a.HoldSeats(…)`, `a.Holder()` |
| `lifecycle.Runner{Seats, Provision, InContainer}` built in `cli/lifecycle.go` | `a.Lifecycle(lane)` |
| `runProject`, `intoContainer`, `hookInContainer`, `setEnv` in `cli/containers.go` | functions in `app/containers.go`; the environment is passed to the subprocess, not set on the process |
| `startServers`, `provision`, `runOnAcquire`, `seatEnv`, `urlsOf`, `startOrder` in `cli/serve.go` | `app/serve.go` |
| `splitForTry`, `setAside`, `restoreAside`, `changeOrder` in `cli/owner.go` | `app/owner.go` |
| the rehearsal, teardown and recycling in `cli/onboarding.go` | `app/onboarding.go` |

### PRs

In this order: each one makes the next a move rather than a redesign.

1. **2.1 `app.Open`.** Replaces the three openers and `writeContext`; `Lenient` for the recovery
   commands; `run.LogDir` set in one place. Unit tests for each mode and for `Lenient` with a broken
   configuration and an unreadable state. First unit tests for `timing` (F9), which `Open`'s
   callers use.
2. **2.2 `lanes.New`.** `app.Lanes()`, the 8 literals replaced, `ClaimRequest` gains the two flags,
   `doctor.Options.Lanes`. Hard rules: `lanes.Manager` literals only in `internal/lanes`;
   `lanes.New` called only from `internal/app`.
3. **2.3 Seats and broker.** `HoldSeats`, `Broker()`, `Holder()`. Hard rule: `broker.Broker`
   literals only in `internal/app` and `internal/broker`.
4. **2.4 Progress.** `ui.Out.Progress` and the prefix option; the 8 assignments go. Hard rule: a
   Manager's `Progress` is set only in `internal/app`.
5. **2.5 Containers and lifecycle wiring.** `app/containers.go`, `a.Lifecycle(lane)`; `setEnv`
   goes. This comes before serve, which uses both.
6. **2.6 Serve.** `aw serve`, `stop` and `queue`.
7. **2.7 Owner flows.** `aw try`, `move-to-lane` and `changeset`.
8. **2.8 Running and launching.** `aw run`, team commands, `aw new`, `attach`, `resume` and `pair`:
   harness launch and the multiplexer move behind `app`.
9. **2.9 Onboarding.** `onboard`, `rehearse` and the exercise, in two PRs if one would move more
   than about 600 lines.
10. **2.10 `doctor`.** Called only through `app`; contexts passed in; Git through `gitx/run`; unit
    tests for the checks that need no Docker (F9).
11. **2.11 Close the boundary.** The archtest rules below, at their final values; the plan's Status
    lists the remaining component imports in `cli` and why each is there.

### Done when

Each line is enforced by `archtest` or the source check:

- `lanes.Manager` is constructed in exactly one place: `lanes.New`, called only from
  `internal/app`.
- `broker.Broker` is constructed only in `internal/app` (and `broker`'s own tests).
- A Manager's `Progress` is set only in `internal/app`.
- `cli` does not import `os/exec`, `gitx/run`, `procs`, `runners`, `providers`, `extproto`,
  `sandbox`, `compose`, `platform`, `mux` or `harness/launch`. Any other component it still imports
  is listed in `archtest` with the reason (the result types it renders).
- `run.LogDir` is assigned only in `internal/app`; `os.Setenv` only in `cli`'s proxy to the pinned
  version (`cli/cli.go:162`).
- `doctor`, `lifecycle`, `lanes` and `procs` call `context.Background()` only where a comment says
  why (ratchet at zero for uncommented sites).
- `doctor` runs no `exec.Command` of Git.
- `app` has unit tests for `Open`; `doctor` and `timing` have unit tests.
- Acceptance unchanged and passing; bench shows no regression for read-only commands.

**Scenarios to add,** each passing on master before the code it protects moves:

- `doctor/broken-state-still-reports` (with 2.1): an unreadable `state.db`; `aw doctor` still runs
  and names the fix. `doctor/names-fixes` already covers a broken configuration.
- A scenario for each other lenient path 2.1 finds, if none already runs it on an invalid
  configuration.
- `cli/json-has-no-progress` (with 2.4): `aw pull --json` and `aw sweep --json` print only JSON on
  standard output while progress is reported.
- `run/container-env-reaches-command` (with 2.5), if `runners` scenarios do not already assert that
  the lane's environment reaches `docker exec` for `aw run`.

## Phase 3: one descriptor per harness, and a runner interface (F2, F3, F7's rest)

**Scope.** A `harness.Descriptor` per harness holds what is data about it: name, session ID
environment variable, the variables that mark an agent, hook events and configuration file, settings
and sandbox files, directories to materialize and to recognize, skills format, instruction import
file. Everything that keeps its own list today (the 8 lists in F2) reads the descriptors instead.
The descriptor table lives in a hot-path-safe package; what needs `os/exec` (launch, resume and
sandbox flags) stays in `harness/launch`, keyed by the same name. A `runners.Runner` interface with
`Host` and `Devcontainer` implementations replaces the 16 `Runner == "devcontainer"` tests and the
three container paths phase 2 moved into `app`. A shared subprocess helper (timeout, standard error
tail, error as a `Problem`) is adopted by `runners`, `providers`, `forge`, `procs` and `mux`;
`run.ExtraEnv` becomes a per-call option instead of package state.

**Done when:** a test fails if a harness in the descriptor table lacks a field another package
needs, or if any package declares a list of harness names or harness directories (source check);
adding a harness touches the table and `harness/launch` only; no `Runner == "devcontainer"` outside
`runners` and `config`'s validation; no `exec.Command` outside `gitx/run`, the subprocess helper
and an allowlist with reasons; `run.ExtraEnv` is gone; the hook path still reaches no `os/exec`;
`procs` and `harness/launch` have unit tests. Scenario to consider at design time: one per
harness that its hook configuration, materialized directories and session identity agree (the
parity suite may already cover this).

## Phase 4: sessions get a home (F5)

**Scope.** `internal/sessions` owns session records, the liveness rule ("this session is running",
written out 9 times today) and session identity (which harness and ID, from which environment
variable, using phase 3's descriptors). The raw SQL in `lanes` (`claim.go:864`, `sessions.go:36`,
`sweep.go:890`, `:1003`, `:1006`) moves behind typed functions in `state` or `sessions`. `sessions`
is read on the hot path, so it stays free of `os/exec`, which `archtest`'s existing entry for it
then really checks. The design pass also settles decision 6: whether claim and sweep move from
`lanes` into `app`.

**Done when:** `State == state.SessionActive` combined with `Alive()` appears only in `sessions`
(source check); no SQL text outside `state`; `cli/attach.go`'s identity logic is gone; the hot-path
entry for `internal/sessions` checks a real package.

## Phase 5: all output through `ui.Out` (F6)

**Scope.** Commands render only through `ui.Out`: no raw `fmt.Fprint` in `cli` (ratcheted from 285
to zero); the dashboard on `ui.Table`; one confirmation prompt helper in `ui`, replacing
`cli/onboard.go:273` and the two inline prompts; terminal detection only in `ui`; no component
writing to `os.Stdout` or `os.Stderr`. Each command's JSON result is a named type. The design pass
decides whether the per-command progress prefixes become uniform, which would change output and so
needs the owner's agreement. This is the foundation for a richer terminal interface in Go later,
which is not part of this plan.

**Done when:** no `IsTerminal` outside `ui` (source check); `fmt.Fprint` ratchet at zero in `cli`;
no `os.Stdout`/`os.Stderr` in components; one prompt helper; `modules` and `plans` have unit tests.

## Phase 6: the specifications and `archtest` describe the code (F9)

**Scope.** §4.2 and §4.3 of [release-candidate.md](release-candidate.md) and
[docs/spec/architecture.md](../docs/spec/architecture.md) are updated to the layering phases 1 to 5
built, including `problem`, the app layer and the descriptors, and stop describing what was not
built (per-harness adapter packages, a `gitx` reading Git without subprocesses, unless phases 3 or 4
built them). `archtest` entries for packages that do not exist are removed, and a test fails if one
is added again.

**Done when:** every package `archtest` names exists (test); every package in `internal/` appears
in §4.2; the dependency diagram matches `go list`; every package F9 listed has unit tests.

## After this plan

Not part of the refactor, and each a decision for the owner when it comes:

- Showing `Protects` in messages and adding it to `--json` (a change in output).
- Uniform progress prefixes (phase 5 kept them per command).
- A richer terminal interface built on `ui.Out`.
- The dashboard on `ui.Table`, which changes its layout (fixed widths and row rules today).

## Risks

- **A move changes behaviour the suite does not cover.** The suite is broad, not complete. Mitigated
  by moving without changing, adding the scenarios named above before moving, and by unit tests
  for the untested packages as they are touched.
- **Phase 2 stalls half-done, leaving two ways to do everything.** Mitigated by the order: 2.1 to
  2.4 change wiring for every command at once, so the old ways are gone early; 2.5 onward are
  independent moves that can pause between PRs without leaving a mixed state.
- **The app layer costs read-only commands time.** `Open` does no more than today's openers, and
  `Lanes()` and `Broker()` are lazy; the bench runs on every PR that touches them.
- **The hot path gains a dependency.** `problem` is a leaf with no imports outside the standard
  library, the descriptor table must stay free of `os/exec`, and `archtest` checks both.
