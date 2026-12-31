# Lane lifecycle

## States

A lane stores only what a person or a step can say: claimed, being set up, incomplete, parked or in
the pool. What a claimed lane is doing is worked out whenever it is shown, from its sessions, its
handoff and its repositories ([sessions.md](sessions.md), "Lane state is derived").

```
                     setting-up ──(a step fails)──▶ incomplete
                         │                              │ aw setup <lane>
          claim          ▼                              ▼
 pool ──────────────▶ claimed ◀──── unpark ──── parked
  ▲                      │  └────── park ───────▶
  │                      │  proven merged and clean
  │       recycle        ▼
  └───────────────── recyclable
                                         discard (explicit) ──▶ archived, destroyed
```

| Stored state | Meaning | Protected from cleanup |
|---|---|---|
| `pool` | Recycled, reset to the base, ready to claim | n/a |
| `claiming` | Its worktrees are being created | yes |
| `setting-up` | Claimed; setup steps still running in the background | yes |
| `claimed` | In use; what it is doing is derived (below) | until proven merged and clean |
| `incomplete` | A setup step failed; `aw run` refuses until it is retried. `aw finish` still hands its work off, with a warning, since review needs only its branches | yes |
| `parked` | Shelved on purpose | yes |

A claimed lane is shown as one of these. `aw lanes` reads no repository, so it shows only the
first, second, fourth and fifth; `aw`, `aw recap` and `aw sweep` show them all.

| Derived state | When | Protected from cleanup |
|---|---|---|
| `working` | A live session holds it | yes |
| `ready` | Nobody holds it, and its handoff still describes it | until proven merged |
| `changed` | Nobody holds it, and a head moved or a worktree changed after its handoff | until proven merged |
| `interrupted` | Nobody holds it, it has no handoff, and its last session ended without releasing it | until proven merged |
| `idle` | Nobody holds it, it has no handoff, and no session left it unfinished | until proven merged |
| `recyclable` | Every repository proven merged and clean | no |

A lane belongs to work. Sessions hold it and release it, crash or end, and the lane stays.

## Creating and claiming

`aw new` and `aw attach` claim a lane:

1. If the pool has a lane, take it. Otherwise allocate a new numbered lane, unless `[lanes] max` is
   reached, in which case the error names what can be cleaned up.
2. Record the lane's name and purpose, bump its generation, and create the lane branch in every
   lane-enabled project.

   Each lane branch starts from origin's default branch as last fetched (`origin/HEAD`, else
   `origin/main` or `origin/master`), not from the owner checkout. A repository with no such ref
   starts from the owner's branch. `--branch` starts from a named branch instead. aw never fetches
   here, because a network round trip does not fit the `aw new` budget ([speed.md](speed.md)):
   `aw pull` fetches origin in every owner checkout and fast-forwards those on the default branch.
   The claim prints a note when the owner checkout is on another branch, has commits the default
   branch lacks, or last updated origin's refs more than a day ago. A workspace repository with
   commits no remote has refuses the claim, because it holds the hooks and configuration the lane
   would run. A lane's own work is what its head has beyond both its starting commit and the base.
3. Return to the caller. Everything below runs in the background, and its progress is visible in `aw`.
4. Providers create or reset the lane's data. Data that names its `projects` waits for one of them
   ([below](#data-that-only-some-projects-use)).
5. Lifecycle steps run in order: `prepare`, each project's `install` (skipped when its stamp is
   unchanged), `setup` (or `reset` for a recycled lane). Independent projects run in parallel.
   With `[lanes] setup = "lazy"`, the default, only the data and the `prepare` steps run here: a
   project's own steps run the first time a command needs the project (`aw run`, `aw serve` or a team
   command there), in the foreground, or with `aw setup <lane> [--project <name>]`. A command an
   agent runs directly in a project not set up yet is let through with a note that says how.
   `setup = "eager"` runs every step here, for agents that run projects' commands directly.
6. The lane is claimed. A command that needs setup waits for exactly the steps it depends on.

When every lane is in use, a claim first recycles the lanes nobody holds whose work is proven merged,
as `aw sweep --apply` would, archiving as it does, and says which. Only if none can be recycled does
it fail, naming what is kept.

Before creating worktrees, each project's lane guards run against the branch. A branch that fails
them (for example, a database configuration that ignores `AW_LANE`) is refused with the fix.

## A lane's branches

A claim gives the lane one branch, `aw/<lane>`, in each project. The session may make more there, and
switch between and rename them with plain Git: the lane owns every branch made in it, per project.

- **Recording.** The `reference-transaction` hook records a new branch as the lane's before Git commits it.
  It never sees a rename's new name, so that is read from the branch's reflog. A deleted branch stays on
  record as gone. A branch named like the base is never a lane's.
- **Not a lane's.** A branch that existed before, the owner's or another lane's, is not taken by checking
  it out: a note says so, and the hook refuses to move it. `git branch --copy` shows the hook nothing, so
  the guards redirect it to `git switch -c`.
- **What covers all of them.** The handoff's recorded heads, status, merge proof, `aw push`,
  `aw changeset` (a merge request for each), `aw backup`, archives, `aw discard` and `aw sweep`. A lane is recyclable only when every branch is proven merged.
- **What acts on the one checked out.** `aw push --as`, which names one branch, and `aw reset-branch`.

## Prerequisites

Some setups need something of the machine that no lane can provide: a VPN for a private registry,
a signed-in cloud CLI, a running Docker. `[prerequisites.<name>]` declares one, with a `check` that
exits 0 when it is met, the `fix` the human runs and a `message` saying why; a project lists those
its setup needs under `prerequisites`.

- aw checks a project's prerequisites once, before its first setup step in a lane, from the owner
  checkout and with a 20-second limit. The result is kept in `.git/aw/prerequisites.json` for every
  lane: one that was met for five minutes, one that was not for ten seconds.
- While one is not met, the setups that need it wait on the human, keeping their place: the step is
  `waiting`, `aw` shows the lane under *needs you* with the fix, and the setup checks again every
  five seconds. After half an hour it fails, naming the fix and `aw setup <lane>`. aw only prints the
  fix; the human runs it.
- The same unmet prerequisite, or the same setup step failing with the same first line, in several
  lanes is one line in `aw`, naming the lanes.
- `aw doctor` reports each prerequisite's last result without running anything; `aw doctor
  --prerequisites` and `aw setup` check them again.

## Lifecycle hooks

A worktree is created with the repository's own Git hooks turned off, so a failing hook cannot stop a
lane from existing. A project's `post-checkout` hook then runs as a setup step, `<project>.post-checkout`,
after its install and on the host. Like any step it is journaled, and `aw setup <lane>` retries it.
`post_checkout = "skip"` turns it off. The workspace repository's own hook does not run in lanes.

Hooks are team (or module) commands run at fixed points. `prepare` can be set at both levels, and
the workspace's runs first. `setup`, `reset` and `restore` are per project. `teardown` is at the
workspace level. `install` is not a hook but a per-project key with a stamp, journaled like one: a
lane reinstalls when the command or the contents of the files in `install_stamp` change. A project
whose lanes are `shared` runs the owner's checkout, so its lanes do not install.

In the owner checkout, `aw serve` checks the recorded install stamp of each server project with an
`install` command before requesting a resource seat. If a stamp is missing, unreadable, or out of
date, run `bin/aw setup` (with `--containers` for a container install) and retry. Use `aw run` for
repair commands even when the stamp is stale.

The stamp records the install command and the contents of the declared `install_stamp` files.
With no files declared, it records the command alone. A matching stamp can remain after installed
dependencies are deleted or edited. The stamp records no server readiness information.

```toml
[lifecycle]                         # workspace level
prepare = "scripts/lane-env"        # write every project's env file
teardown = "scripts/lane-cleanup"

[projects.web.lifecycle]
setup = { run = "bin/rails db:prepare", timeout = "10m" }
reset = { run = "bin/rails db:seed:replant" }

[projects.api.lifecycle]
setup = { run = "npm run build:assets", needs = ["build-slot"] }
```

| Hook | When | Working directory |
|---|---|---|
| `prepare` | After the data it can use is provisioned, before installs | lane root or project worktree |
| `install` | Per project, when its stamp changed | project worktree |
| `setup` | After installs, for a newly created lane | project worktree |
| `reset` | Instead of `setup`, for a lane recycled from the pool | project worktree |
| `teardown` | Before data is dropped, when a lane is destroyed | lane root |
| `restore` | After a snapshot is restored into the lane (optional; the place to migrate) | project worktree |

- For a project whose runner is `devcontainer`, `install`, `setup`, `reset` and `restore` run in the
  project's container. `prepare` and `teardown` run on the host at both levels
  ([architecture.md](architecture.md#runners)).
- Hooks must be safe to rerun. `aw setup <lane>` runs the `prepare` steps again, since what they
  write may depend on a tool installed since, then reruns from the first incomplete step, in the
  foreground. Data is not provisioned again. A command's first use of a project does not rerun
  `prepare`. An agent may run it for its own lane; every other use of `aw setup` is the human's.
- A failed step's error ends with the last lines its `prepare` steps printed, which often name what
  their env file left out.
- By default, `aw run <project>` and team commands wait for the workspace's `prepare` and their
  project's own steps. A team command can name others in `after = ["api.setup"]`. `aw serve` waits
  for the steps of its servers' projects. A command that a hook runs is part of setup, so it does
  not wait.
- `needs` makes a step queue for resources like any command.
- Each step's start, end, exit status and log path are journaled. A failed step marks the lane
  `incomplete` and names the retry command. A failed teardown is resumable with
  `aw sweep --apply --retry <id>`.
- Hooks run with the user's privileges. They are part of the workspace's own configuration, so
  changes to them need human review (requirement R63).

### Environment contract

Every hook, team command and server receives:

| Variable | Meaning |
|---|---|
| `AW_LANE` | Stable lane number, e.g. `03` |
| `AW_LANE_NAME` | The work's name, e.g. `checkout-tax` |
| `AW_LANE_ROOT` | Lane root directory |
| `AW_LANE_STATE` | Private state directory for the lane |
| `AW_PROJECT`, `AW_PROJECT_PATH` | The project the step runs in, and its worktree |
| `AW_OWNER` | Owner checkout of the workspace |
| `AW_NAMESPACE` | Workspace namespace |
| `AW_HOSTNAME` | The lane's hostname, e.g. `lane-03.localhost` |
| `AW_FRESH` | Hooks only: `1` when the lane's data was just created or reset |
| `AW_PHASE` | Hooks only: `prepare`, `install`, `post-checkout`, `setup`, `reset`, `restore` or `teardown` |
| `AW_<DATA>_*` | Variables from each provider, e.g. `AW_DB_URL`, `AW_CACHE_URL` |
| `AW_SEAT_<RESOURCE>`, `AW_PORT_<SERVER>`, `AW_TOKEN_<RESOURCE>` | Set while the lane holds a seat |
| `AW_TOOL` | Path to `bin/aw`, so hooks can call `"$AW_TOOL" run <project> …` |

If `prepare` writes `$AW_LANE_STATE/<project>.env` (plain `KEY=VALUE` lines), every command in that
project receives it, on either runner.

## Providers

Providers own per-lane data, where getting teardown wrong destroys something.

```toml
[lanes.data.db]
provider = "postgres"
url = "postgres://postgres@localhost:5432"   # a password belongs in the individual layer or PGPASSWORD
template = "shop_template"            # protected: nothing may connect to it
databases = ["shop_development", "shop_test"]
env = { DATABASE_URL = "{url:shop_development}" }

[lanes.data.cache]
provider = "redis"
url = "redis://localhost:6379"
```

`service` runs the provider's client in a container instead of on the host: a Compose service with one
running container, or a container's exact name. An ambiguous name is refused.

| Verb | Does |
|---|---|
| `env` | Return the variables a lane's commands receive |
| `create` | Create the lane's data, from the template where there is one |
| `reset` | Return the data to its initial state, for a recycled lane |
| `snapshot <name>` / `restore <name>` / `snapshots` | Named copies, e.g. after onboarding sandbox accounts |
| `drop` | Remove the lane's data, by exact name |
| `describe` | Report what exists, for `aw` and `aw doctor` |

Built in: **postgres** (lane databases `<name>_<lane>` cloned with `CREATE DATABASE … TEMPLATE`,
optional termination of connections before restore and drop) and **redis** (a database number per
lane, flushed on reset and drop). Others, such as an object-store bucket per lane, use the extension
protocol ([architecture.md](architecture.md#extension-protocol)).

### Data that only some projects use

A data entry belongs to every lane, and is provisioned when the lane is claimed, unless it names the
projects that use it:

```toml
[lanes.data.monolith-db]
provider = "external"
command = "scripts/mysql-provider"
projects = ["monolith"]
```

- **When.** The lane gets the data on the first command, server or setup of a project named, or of one
  that `depends_on` it. Checking a project out does not count. Commands that start together share one
  activation and its result. With `setup = "eager"` every project is set up at claim time, and so is
  its data.
- **Order.** The project's prerequisites are checked, the data is provisioned, then the project's
  `prepare`, `install` and `setup` run. That project's `prepare` therefore waits for first use too,
  and can read the data's variables. The workspace's `prepare` still runs at claim time, without them.
- **Who receives it.** Only commands of those projects get its variables.
- **Failure.** It holds back only those projects. Later commands are told, and only `aw setup <lane>`
  tries again.
- **Unused.** Its provider is never called: not by claiming, status, `aw finish`, snapshots, returning
  the lane to the pool or removing it. A lane from the pool resets data it kept on the next first use.

An empty list, a name that is no project, a repeat, and a project whose lanes are `shared` are
configuration errors.

**Moving an application's setup out of the claim.** A workspace whose own `prepare` reads one
application's files needs that application checked out in every lane, through `[lanes] eager`. To let
a lane work without it, change these together:

1. Add `projects` to the application's data.
2. Move what reads its checkout, such as a runtime pin, from `[lifecycle] prepare` to
   `[projects.<name>.lifecycle] prepare`, which writes `$AW_LANE_STATE/<name>.env`.
3. Leave in `[lifecycle] prepare` only what every lane needs and what every machine can do. What the
   application needs of the machine, such as a VPN, goes in its `prerequisites`.
4. Remove it from `[lanes] eager`.

```toml
# Before
[lanes]
eager = ["monolith"]
[lifecycle]
prepare = "scripts/lane-env"          # reads monolith/.ruby-version

# After
[lifecycle]
prepare = "scripts/lane-env"          # what every lane needs
[projects.monolith]
prerequisites = ["vpn"]
[projects.monolith.lifecycle]
prepare = '"$AW_OWNER/scripts/monolith-env"'   # reads .ruby-version, writes $AW_LANE_STATE/monolith.env
```

Lanes that exist keep data they already have. One that the provider's failure had left `incomplete`
runs other projects' commands at once, and `aw setup <lane>` completes it.

Rules for every provider: drop by exact recorded name, never through project code; never connect to
the template; refuse to act on data not recorded as belonging to the lane.

Project code can make databases of its own, such as Rails' parallel test databases. The provider
records every database whose name begins with one of the lane's recorded names followed by `_`: at
`create`, after each `setup` and `reset`, and again before `reset` and `drop`. After that they are
recorded names like any other. A name recorded as another lane's, the template and snapshots are
never picked up this way.

`aw snapshot <name>`, `aw restore <name>` and `aw snapshots` work on the lane they run in, and agents
may use them. Snapshot names are shared across the workspace, so one onboarded snapshot can seed other
lanes, and a name in use is never overwritten. A Postgres snapshot copies the lane's configured
databases, not the copies project code made of them. Both commands stop the lane's servers first and
start them again afterwards, because Postgres cannot copy a database in use;
`terminate = true` ends other connections before a restore or drop. Redis takes no snapshots.

A snapshot copies only the data whose setup has finished in the lane, and records the rest as left
out, without contacting their providers. A restore replaces only the data the snapshot holds, checks
first that the lane has each of it set up, and leaves the rest as it is, saying so. A snapshot taken
before aw recorded what it leaves out is restored the same way, with a note that what it lacks may
not have existed then. If taking a snapshot fails part-way, the copies it made are dropped; one that
cannot be stays listed as incomplete in `aw snapshots`, keeps its name, and is never restored. This
covers a Postgres block that fails after copying some of its databases. aw knows only the copies a
provider named: an external one that fails part-way through its own `snapshot` returns no names, so
what it had copied by then is for the provider to remove.

`aw snapshots` lists the data each snapshot holds. `aw snapshots --json` also lists what it left out,
with a `membership` for each data entry: `member` (copied), `absent` (left out: unused in that lane, or
its provider takes no snapshots), `pending` (being taken, or left incomplete by a failure) or `legacy`
(taken before aw recorded this).

Dropping a lane's data tries every recorded object, even after one fails, and keeps the record of each
it could not drop, so that a retry acts on exactly those. A lane taken from the pool resets its data
before its first use, and the variables an earlier generation recorded never reach the new one's
commands, even if that reset fails.

Restoring a snapshot taken on an older schema leaves the data behind the code. Teams run migrations in
a `restore` hook.

## External-service stand-ins

Modules provide shared stand-ins. Per-lane isolation beyond the first release is decided when
the stand-in modules are built (see [README.md](README.md#settled-questions)):

| Service | First release | Later |
|---|---|---|
| Mail catcher | One shared catcher; each lane sends with its own SMTP username, which tags its mail, and has a filtered inbox URL (decided 2026-11-09) | A real per-lane inbox |
| Object store | A bucket per lane through a provider | — |
| DNS stand-in | A fixture zone, with lane hostnames | Per-lane zones |
| Webhook forwarding | The most recent lane to run `aw webhook <provider>` receives its sandbox events, and the lane before is told (decided 2026-11-09) | Routing when several lanes share one sandbox account |
| Provider sandbox accounts | Shared; snapshots keep onboarded state | One account per lane |

## Finishing

`aw finish --summary "…" [--plan <path>]`, run by the agent:

1. Records the exact head of every branch the lane owns, in every repository.
2. Writes the handoff note (summary, plan link, what the human should verify).
3. Releases the lane: the session no longer holds it, and every lease the lane holds is given back
   and its servers stopped. The lane is then `ready`, and stays protected while the human verifies
   it.

`aw detach` releases without a handoff. A session that ends without either leaves its lane
`interrupted`, and `aw open <lane>` has a fresh session pick it up.

## Merge proof

A lane becomes `recyclable` only when every repository in it is clean and every branch the lane owns
there has one of these:

1. Its head is an ancestor of the base branch.
2. Its commits are patch-equivalent to commits on the base, for histories without merge commits.
3. Merging its head into the base would leave the base's tree as it is (`git merge-tree
   --write-tree`, Git 2.38 or later): every change it made is already there, as after a squash or a
   rebase merge. This proves that nothing would be lost, not who merged it. A conflict or any
   difference proves nothing.
4. A forge reports exactly one merged change from the same repository at exactly this head.

Proven any way but the first, the lane's commits are not in the base though their changes are, so
the tip is archived under `refs/aw/archive/<name>/<time>` before the lane is recycled or removed,
as `aw discard` archives. `aw sweep --apply` removes archives older than `[lanes]
archive_retention` (30 days by default). A lane kept as unproven says every check that was tried.
The proof is against the base as last fetched, and `aw sweep` never fetches: when origin was last
fetched in a repository more than an hour ago, its reason says when, and the lane's next steps start
with `aw pull`, after which work merged since is proven.

A deleted remote branch, a handoff and a quiet session prove nothing. Ignored files that a project
(or, for the workspace repository, `[workspace]`) does not list as `generated` block recycling,
because they may be someone's work. When Git reports a whole ignored directory and a generated
path lies inside it, aw looks at the files inside instead. Removal never forces. `aw sweep` says,
for each kept lane, what would let it be recycled.

## Warm pool

`aw sweep` previews which lanes are recyclable and why the rest are kept. `aw sweep --apply`
recycles them: worktrees are reset to the base and cleaned, providers reset the data, the lane is
renamed back to its number and returns to the pool. The pool keeps `[lanes] pool` lanes. Lanes beyond
that, and lanes older than `[lanes] retention`, are destroyed: `teardown` runs, providers drop the
data and the worktrees are removed. Every step is journaled.

Individuals can set `auto_sweep = true`, which recycles proven-merged lanes in the background. It is
safe because it uses the same proof.

## Reclaiming work in review

A lane whose work is pushed and waiting on review is idle, but it still counts against `[lanes]
max` and holds its disk. `aw sweep` reports it as `reclaim`, not `keep`, when no session holds it,
it has no open notes, and every repository in it is clean and either proven merged or in an open
change that the forge reports at exactly the repository's head (a draft counts). Anything less,
such as a change at an older head, a closed one, or a forge that cannot be asked, keeps it.

Plain `aw sweep --apply` leaves such a lane alone. `aw sweep --pushed --apply` re-checks it, then
archives each unmerged branch under `refs/aw/archive/<name>/<time>`, as `aw discard` does, and
destroys the lane: `teardown` runs and providers drop its data. To continue the work after review,
`aw new --branch <branch>` starts a lane on the pushed branch. It is the human's:
a maintenance delegation does not cover `--pushed`.

## Parking and discarding

- `aw park <lane>` releases the lane's leases, stops its servers and protects it indefinitely.
  `aw unpark` returns it to `working`.
- `aw discard <lane>` abandons unmerged work. It asks for confirmation (or `--yes` from the owner),
  archives every branch the lane owns under `refs/aw/archive/<lane-name>/<date>`, then destroys the
  lane. It refuses a lane with uncommitted work unless `--force` says the human chose to lose it:
  the branches are still archived, and only the uncommitted changes go. An agent may discard
  its own lane, or one that no running session holds; a lane another session holds, and `--force`, are
  questions for the human ([trust.md](trust.md#coordinating-agents)). A pair session is asked only about
  the held lane.
