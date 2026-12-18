# User experience

The CLI is part of the design, not an afterthought. Most of the tool's value is felt through it.

## Principles

- **`aw` alone is the dashboard.** It is the command people run most, so it is local-only and fast.
- **Names, not IDs.** Work is named from its purpose (`checkout-tax`). Commands accept unique
  prefixes and fuzzy matches (`aw resume tax`). Nobody types a GUID or a lane number.
- **Interactive only for people.** Pickers and prompts appear only on a terminal. Agents and scripts
  get deterministic output, `--json` and stable exit codes.
- **Every error names its fix.** `Lane checkout-tax: setup incomplete (db:prepare failed) → aw setup
  checkout-tax`.
- **Commands for agents and commands for humans are distinct.** Agents use `attach`, `run`, `serve`,
  `stop`, `finish` and team commands. Owner-only commands (`discard`, `pair`, `delegate`, container
  management, applied sweeps) are refused to agents by the guards.
- **Personal preferences live in the individual layer**: default harness, terminal multiplexer,
  `auto_sweep`, `owner_sessions`.

## Commands

| Command | Who | Does |
|---|---|---|
| `aw` | human | Dashboard: needs you, running, parked, cleanable |
| `aw new "<purpose>" [--prompt text] [--harness h \| --shell] [--mux \| --here] [--branch b] [--projects p,…]` | both | Claim a lane and launch a harness in it, or with `--shell` your own shell, with the lane's environment; in a new multiplexer tab once `[user] multiplexer` is set, unless `--here` |
| `aw attach "<purpose>" [--branch b] [--projects p,…]` | agent | Claim a lane for the current session |
| `aw resume [name] [--all] [--mux] [--shell]` | both | Reopen sessions where they left off, or with `--shell` open your own shell in the lane |
| `aw open <name> [--prompt text] [--mux]` | both | Start a fresh session on existing work, with the handoff injected |
| `aw recap [--remote]` | human | Full status, for after a reboot or a weekend |
| `aw run <project> <cmd…>` | both | Run a command in the right place with the lane's environment |
| `aw use <project>…` | both | Check projects out in the lane, on its branch, with what they depend on (first use does it too) |
| `aw <team-command>` | both | Run a named team command, queueing for its resources |
| `aw serve <resource>` / `aw stop <resource>` | both | Take or return a seat |
| `aw queue` | both | Who holds and who waits for each resource |
| `aw push [--as <name>] [--force-with-lease[=<commit>]] [project…]` | both | Push the lane's branch to origin, under the team's branch name if it differs, and remember that name for recap, finish and sweep; `--force-with-lease` replaces a rewritten branch only if origin's is still where the lane last saw it |
| `aw backup [<label>]`, `--list`, `--restore <label>` | both | Save the lane's branch tips under `refs/aw/backup/<lane>/<label>` before rewriting history, list them, or move the branch back to one (saving where it was first); never pushed, and archived when the lane goes unless already merged or in its tip |
| `aw adopt <remote-branch> [project…]` | both | Continue an existing branch on origin in the lane: point the lane's branch at it, set its upstream, and record it as the push name; refuses while the lane has work of its own the branch does not hold |
| `aw options` | both | The team's options, their choices, and the one in effect for you (`[choose]` in your individual file) |
| `aw reset-branch [project…]` | both | Start the lane's branches over from their base, archiving each tip under `refs/aw/archive` first |
| `aw note ["<text>"] [--done <n>]` | both | Keep a note on the lane of something left to do outside it; recap and a starting session show open notes, finish warns, and sweep keeps the lane |
| `aw finish --summary "…"` | agent | Hand off as ready for review |
| `aw park` / `aw unpark` / `aw discard` | both; discarding a lane a running session holds, human | Shelve, restore or abandon work |
| `aw sweep [--apply] [lane…]` | both; `--pushed --apply` human | Recycle lanes proven merged, all of them or the ones named |
| `aw archives [--restore <name>[/<time>] [--branch b]]` | both | List what discard and reset archived; make a branch from one to start a lane on |
| `aw pull` | human | Fetch origin in every owner checkout, fast-forwarding those on the default branch, so new lanes start from the newest work |
| `aw pair` / `aw move-to-lane` / `aw try` | human | Work in the owner checkout ([owner-checkout.md](owner-checkout.md)) |
| `aw setup` / `aw doctor` / `aw inspect` / `aw rehearse` | both | Onboarding and diagnosis; an agent may run setup before aw's hooks exist ([trust.md](trust.md), "Bootstrap"), and rerunning it is safe |
| `aw snapshot <name>` / `aw restore <name>` / `aw snapshots` | both | Named copies of a lane's data, shared across the workspace |
| `aw setup <lane>` | both | Rerun a lane's prepare, then its setup from the first incomplete step; an agent may do this for its own lane |
| `aw config explain <key>` | both | Effective value and where it came from |
| `aw config reference [table]` | both | Every key, or one table's, with its type, default and meaning; works outside a workspace |
| `aw add module <name>…` / `aw modules` / `aw eject <module or file>` | human | Install, list and stop managing modules |
| `aw infra up\|ps\|logs` / `aw infra down` | both / human | The shared infrastructure |
| `aw webhook <provider>` | both | Send a provider's sandbox webhooks to this lane |
| `aw plan new\|list\|promote` / `aw check-docs` | both | Plans and their conventions |
| `aw inspect` / `aw doctor --projects` | both | Facts about the projects, and the deterministic project check |
| `aw onboard [--lane]` | both | Set the workspace up and have an agent propose its configuration, in place in the owner checkout, or in a lane of its own with `--lane`; run by an agent, it hands that agent the task instead of starting another ([onboarding.md](onboarding.md)) |
| `aw audit [--focus text]` | both | A conversation with an agent about the existing configuration, against the repositories and this aw; agreed changes go in a lane (`aw onboard --review` starts it too); run by an agent, it hands that agent the task |
| `aw changelog [--since v]` | both | What changed in aw, by default since `[workspace] audited_with`; `--json` names the keys each item touches |
| `aw add project <alias> [url]` | human in the owner checkout; both in a lane | Adding a repository: in the owner checkout it also clones it; in a lane it changes the lane's `workspace.toml` and `.gitignore` for review, and `aw setup` clones it after the merge |
| `aw delegate` | human | Expiring, scoped maintenance authority ([owner-checkout.md](owner-checkout.md#delegation)) |
| `aw changeset --title t` | both | Open this lane's linked merge requests in merge order; the publication policy applies |
| `aw upgrade` | human | Change the pinned framework version |

## Starting a session

Both paths are first-class, and neither needs a separate step to create a lane.

**`aw new "fix checkout tax rounding"`.** Claims a lane from the warm pool, names it
`checkout-tax`, records the purpose and launches the default harness in the lane root. The harness's
session ID is recorded from its first hook call. `--harness codex` overrides the default.

**`--branch <name>`** starts the lane on an existing branch, such as a teammate's branch or a change
set's, instead of a new one: the lane's worktrees check it out, tracking the remote branch when there
is one. The project's lane guards still run against it.

**Start the harness directly** (`claude`, `codex`) in the workspace, as today. The session works in the
owner checkout, with the human: it is a pair session ([trust.md](trust.md), "The owner checkout").
When the work should run apart, the agent runs `aw attach "<purpose>"`, which claims a warm lane in
milliseconds, and continues in the lane root.

**What `aw attach` says while it works.** A claim usually takes milliseconds and prints nothing
until its result. A step that takes longer than two seconds says what it is doing on stderr, then
again every ten seconds with how long it has taken: checking the projects' branches before choosing
a lane, waiting for aw's state while another aw command writes it, waiting while another attach of
the same session creates the lane, recycling lanes proven merged when every lane is in use (naming
each lane and step), and creating each project's worktree (naming the lane and project). The blocker
is named when aw knows it; the state lock does not say who holds it. Without `--wait`, attach ends
by saying that the lane's setup continues in the background. `--wait` also follows each setup step
as it starts and ends with the result. `--json` keeps stdout one JSON document: progress goes to
stderr only. Ctrl+C during the claim stops it and undoes any lane it had begun to create; Ctrl+C
during `--wait` stops only the wait, and says that setup continues in the background. No progress
line is printed after either returns.

**With `owner_sessions = "lane"`, lanes are claimed lazily, on the first write.** Reading, searching and
planning work at once, and a session that only reads never costs a lane. The guard refuses the first
write with a message telling the agent to run `aw attach "<purpose>"`, and that the human can run
`aw pair` instead.

## The session record

For every session, `aw` records: harness, harness session ID, lane (or pair), purpose, start time,
last activity, state (`active`, `interrupted`, `ended`) and the latest handoff. The purpose comes from
`aw new` or `aw attach`; failing that, from the session's first prompt (captured by a hook and
truncated); failing that, from the branch name.

## Resuming

```
$ aw resume
  checkout-tax     claude   interrupted 2h ago   web, api dirty     "Fix checkout tax rounding"
  ios-onboarding   codex    ready for review                        "Onboarding flow v2"
  rails-upgrade    claude   parked 3 days                           "Upgrade to Rails 8.1"
```

Choosing one relaunches the right harness in the right lane with the harness's own resume flag and
the recorded session ID. `aw resume tax` skips the picker.

If the harness can no longer resume (the session expired, or it was on another machine), `aw` falls
back to `aw open`: a new session on the same lane, given the latest handoff and the plan's status, so
the agent resumes from the written record instead of from chat history.

## After a reboot

Lanes, state and Git all survive a reboot; processes do not. On the first `aw` command afterwards,
dead leases are recovered and sessions that were running are marked interrupted.

```
$ aw recap
NEEDS YOU
  ios-onboarding   ready for review   ios @ 3f2a91c, api @ 88be012          "Onboarding flow v2"
                   handoff: "Simulator tests pass. Verify Apple sign-in by hand."
  checkout-tax     interrupted        web: 2 dirty, 3 ahead    last 14:02   "Fix checkout tax rounding"
                   plan next step: "Add rounding tests for JPY"
RUNNING
  (none)
PARKED
  rails-upgrade    3 days
CLEANABLE
  2 lanes proven merged → aw sweep
```

`--remote` adds merge request and CI status from the forge. `aw resume --all --mux` reopens every
interrupted session, one per window or pane of the multiplexer chosen in the individual layer (herdr,
tmux or another; see [architecture.md](architecture.md#terminal-multiplexers)).

## Finishing and cleanup

See [lifecycle.md](lifecycle.md). In short: the agent runs `aw finish`, the lane stays protected
while the human verifies, the merge is proven, and `aw sweep` returns the lane to the warm pool.
Nothing unmerged is removed without an explicit `aw discard`.

## A day with the tool

1. Morning: `aw`. Two lanes need you, one session was interrupted, one lane can be cleaned up.
2. Verify `ios-onboarding` in its lane and approve the merge request. After it merges, the lane is
   recycled.
3. `aw resume tax` puts the checkout fix back in front of Claude.
4. `aw new "add webhook retries" --harness codex` claims a second lane at once.
5. An agent needs the Rails stack and queues for it. You need it too: `aw serve rails` in your
   checkout evicts the agent and boots your copy. When you stop, the agent gets it back.
