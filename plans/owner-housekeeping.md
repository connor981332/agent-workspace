# Housekeeping from an owner session

Make “free lane 02”, “why does sweep keep it?” and “clear what is left there” work from the
session the human asked, with one grant for the session and no repeated aw confirmations for
the operations it covers. Preserve live work, uncertain merge proof, recovery, and the team's
chosen guards.

## Status

**State:** PARTIALLY IMPLEMENTED

**Updated:** 2026-12-04

**Branches / MRs:** Plan PR #171; phase 1: #172 (`feat/housekeeping-phase-1`); phase 2: #173 (`feat/housekeeping-phase-2`); phase 3: `feat/housekeeping-phase-3`; phase 4: `feat/housekeeping-phase-4` (stacked on phase 3).

**Done:** Read issues #164 and #166 in full, including comments; checked #167's merged resolution;
traced every prompt-producing policy branch; ran seven existing acceptance scenarios and a
temporary reproduction of #166. The owner approved the design and phased acceptance criteria
on 2026-12-04. Phase 1 implements session/process-bound housekeeping, bounded fallback grants, exact
hook approval offers, self-revocation/status recovery, shared retry classification, retained tip
archives, accurate pair help and authority context. All 402 acceptance scenarios, the full unit
suite, architecture checks, targeted race tests and vet pass. Full-sample relative bench against
v0.7.0 passes all ten operations (hook p50 5.18 vs 5.17 ms; ref-hook 4.48 vs 4.50 ms).
The final flag-handling commit also passes full acceptance and a relative comparison at scale 0.3
(hook p50 5.21 vs 5.22 ms; ref-hook 4.77 vs 4.77 ms).

**In progress:** Phase 2 is PR #173 (see Implementation decisions for its review fixes and the
macOS raw-name test fix). Phase 3 is implemented on `feat/housekeeping-phase-3`, stacked on it:
`aw config generated add (<project> | --workspace) <path>… [--apply]` drafts a minimal,
comment-preserving edit validated against the effective configuration with sweep's own matching;
applying is limited to the human, a pair session (owner checkout) or a lane session (its own copy,
by recorded identity), with team guards on the destination; housekeeping and unattached sessions
are refused with the pair/review route. Sweep's next step now names both the declaration command
and `aw sweep --clean-ignored`, and blockers read "2 ignored paths (directories)". All 406
acceptance scenarios, the full unit suite, race tests and architecture checks pass. A relative
bench against v0.7.0 first reported ref-hook 6.04 vs 4.54 ms, on a path phase 3 does not touch;
an immediate rerun at scale 0.5 passed with ref-hook 5.37 vs 5.38 ms and hook 5.23 vs 5.21 ms, so
the baseline itself had moved. whoami stays about 18 % above v0.7.0, within its budget.

Phase 4 is implemented and verified locally on `feat/housekeeping-phase-4`: unattached refusals
name the destination (owner files, lane NN, aw state, shared Git metadata) with exits that reach
it and the exact grant, never attach for another lane; a secret in the owner checkout is refused to
an unattached session even with the secrets safeguard off; `aw sweep` reports are offline and use
recorded forge answers with their age, and `aw sweep --refresh` (housekeeping) fetches recorded
bases and asks the forge; every kept reason carries a structured action (`blocker`, `target`,
`command`, `authority`, `protects`) and human output ends with "Needs you". The end-to-end
scenario `owner/housekeeping-end-to-end` covers the done-when workflow. R64 is amended for
session-lifetime delegation; the delegation spec, delegate help, owner session context and
onboarding rehearsal finding are updated. All 407 acceptance scenarios, the unit suite, race
tests, architecture checks and vet pass; a relative bench against v0.7.0 passes all ten
operations (hook p50 5.27 vs 5.21 ms; ref-hook 4.48 vs 4.51 ms).

**Next step:** Merge #173 when every CI check is green (all 15 are green; the merge itself was
refused by the agent's permission classifier and waits on the human), then open and merge the
phase 3 and phase 4 PRs the same way. Afterwards close #164/#166 with PR links and prepare the requested
v0.8.0 notes. Issue #170 is also open; the owner has been asked whether to fix it in a separate PR
after the plan or leave release readiness blocked, with no answer yet. No release notes, tags or
releases have been created.

## Owner's decision

Approved on 2026-12-04. After reviewing the recommendation, the owner said, “Yes, that looks
good to me.” The owner approved keeping the hooks, adding a session-bound housekeeping scope
through delegation, preserving ignored blockers with archive/restore commands, reviewing generated
declarations, and making refusals identify the actual destination and applicable grant. No
amendments were requested. The four implementation phases remain future work; this session
commits and merges the plan alone. Issues #164 and #166 stay open until implementation and
verification are complete.

## Evidence: what prompts today

Snapshot: `36d41c4`. “Owner session” here means a session registered as unattached or pair, not
simply a command whose current directory is the owner checkout. A lane session keeps its lane
identity there. Conversely, an unattached session stays unattached after `cd` into another lane
(`internal/harness/hook.go`, `resolveScope`; R23, R77).

Count a **prompt family** by the `Decision.Rule` of a reachable `Ask`. There are **eight**:
**two default families**, plus **five opt-in safeguard families and one team-guard family**.
The source has **21 `return ask(...)` sites**: attach 2, owner-only 3, git 6, containers 1,
processes 1, secrets 5, publication 1, team-guard 2. Two sites are lane-only (the lane arm of
`destructive` and `secretLinkWrite`), leaving **19 sites reachable by owner roles**, subject
to earlier rules. These are alternative decision branches, not 19 prompts per tool call.

| Family | When an owner session can actually prompt | Real example and evidence |
|---|---|---|
| `attach` | Unattached only: shell effect is unclassified, or parsing fails with no other rule requiring a hard refusal. | `python3 -I -c 1` and `curl -o x https://example.com` ask in [unattached-reads-and-asks](../acceptance/scenarios/policy/unattached-reads-and-asks.txtar). A parse error takes the other site in `decideShell`. |
| `owner-only` | Unattached without a covering maintenance delegation: the owner-only command table, restoring archived branches, applying/retrying sweep. | `aw setup`, `aw sweep --apply 02`, `aw archives --restore <id>`: `ownerOnlyRule` in `internal/policy/rules.go`. The table has **21 command names**, plus the archives and sweep flag cases: **23 command cases**, with exceptions for help, status/revoke and specific safe subcommands. [delegation-scope](../acceptance/scenarios/owner/delegation-scope.txtar) proves the maintenance exception. |
| `git` | `git-safety` enabled; pair sessions remain subject to it. | `git reset --hard`, `git branch -D main` ask in [pair-session-acts-for-human](../acceptance/scenarios/policy/pair-session-acts-for-human.txtar). `git config user.name X`, `git remote set-url origin URL` and `aw push --force-with-lease` have explicit Ask branches in `gitRule`/`awForcePush`. |
| `containers` | `containers` enabled. Unattached calls can also meet `attach`; pair isolates this family. | Pair + `docker compose down`: `containerRule`. [guard-tier-asks-and-waits](../acceptance/scenarios/policy/guard-tier-asks-and-waits.txtar) exercises that rule from a lane. |
| `processes` | `processes` enabled; also applies to pair. | Pair + `pkill node`: `killRule`; the same acceptance scenario exercises the Ask and waiting indicator. |
| `secrets` | `secrets` enabled for owner roles. | Read tool on a configured `.env`, `cat api/.env`, `cat < api/.env`: `decideFiles` and `secretRule`. A direct unattached file write can meet an earlier refusal; pair can reach the write Ask. The default link-write exception is lane-only. |
| `publication` | `publication` enabled and the action is not preauthorized. | Pair + `git push origin main` asks in [pair-owner-seat-still-refuses-destructive](../acceptance/scenarios/owner/pair-owner-seat-still-refuses-destructive.txtar). `publicationRule` also covers forge mutations and package/image publication. |
| `team-guard` | A matching team guard says `action = "ask"`; an unknown write can match guarded paths conservatively. | Pair + `touch guarded.txt` with an ask guard on `guarded.txt`: `guardsOnPath`/`guardDecision`. `unknownGuardedWrite` supplies the second site. A deny guard, or a missing `requires`, refuses instead. |

A tool call returns at most **one** Ask: shell decisions collect asks, a Deny wins, otherwise
the first Ask wins (`decideShell`). Claude and Grok can display it. Codex and OpenCode currently
cannot; `AskSupported = false` converts it to Deny with the human's recovery instruction
(`internal/harness/adapter.go`, `policy.Decide`). Harness permissions, OS sandbox approvals and
other tools' hooks are separate and are not counted here.

In particular, these are **zero-prompt reads**: file reads outside an enabled secrets guard,
`git status`, `git diff`, `git -C web worktree list`, `aw lanes`, `aw whoami`, `aw doctor`,
`aw sweep 02 --json`, and `aw delegate --status`. “Allowed” does not certify offline behavior:
current sweep can call `forgeProof` even in a report; phase 4 must bring that diagnostic under R2.

These are **hard refusals, not confirmations**: unattached `rm web/x`, direct writes to owner
files, writes into another lane, uncheckable calls when active protections need to understand
them, guard tampering where prohibited, and broken-config writes. The misleading part of #166
is `within(abs, Owner)` in `unattachedRule`/`unattachedWrite`: it lumps the owner files, every
lane worktree and aw state together and calls all of them “the owner checkout”.

Pair already skips `attach` and `owner-only`: **zero default aw prompt families** remain, or
**six** with all five safeguards and an ask team guard. Pair may write in other lanes and aw's
state, and run owner commands. `aw pair --help` incorrectly says workspace configuration stays
refused; the policy, R61 and owner-checkout specification say otherwise. Maintenance delegation
only exempts its command list; it does not authorize `rm` or direct file edits.

### The sweep/delete inconsistency

The comment on #166 reports undelegated `aw sweep --apply <lane>` succeeding while deleting an
ignored directory was refused. **That is not the current policy contract.** On this snapshot,
an unattached, undelegated owner session gets `Ask(owner-only)` for ordinary `aw sweep --apply
1`. With maintenance delegation it is allowed; pair also allows it. Raw `rm` is refused in both
unattached cases, including after `cd` to the lane. Named detach is allowed without either grant.
A temporary acceptance scenario reproduced each of these results. We cannot establish the
historical cause from the issue: pair/delegation state, hook coverage and the running pin would
need recording. Do not label the report mistaken or invent a cause.

There are two layers: the hook grants authority; the command proves what it can safely do.
Sweep rechecks lane generation, holds, repository cleanliness, heads and merge evidence before
acting (`lanes.Manager.apply`), and archives tips when ancestry does not preserve them. Raw
`rm` proves none of this. **Ignored is not generated**: ignored files may be unique human work.
That explains the safety distinction, but does not justify a dead end after the human asks for
cleanup. A built-in operation can preserve the files and revalidate its targets. A housekeeping
grant can cover that operation and proof-based sweep consistently. It must not make either raw
deletion or `--pushed` safe by assertion.

Also, untargeted `sweep --apply` currently prunes old tip archives. Housekeeping must not acquire
that irreversible side effect silently; separate archive pruning from its authorized sweep path.

### Verification of the snapshot

Seven existing scenarios passed, selected with:

```sh
cd acceptance
TMPDIR=~/.cache/aw-tmp go test -count=1 \
  -run 'TestScenarios/(policy|owner|sessions)/(unattached-reads-and-asks|pair-session-acts-for-human|guard-tier-asks-and-waits|safeguards-are-opt-in|delegation-scope|pair-granted-only-by-human|detach-named-session)$' .
```

The eighth, temporary scenario registered an owner session, checked undelegated sweep Ask and
raw-delete refusal, changed its cwd into lane 01 and checked the same refusal, then checked
maintenance sweep allowance, continued raw-delete refusal, and pair allowance for both. It also
checked named detach passed the hook. It passed and was removed; the implementation must add
permanent coverage rather than depend on this audit file. Counts above come from all Ask sites,
not from a claim that these eight scenarios test every branch.

## Recommendation and alternatives

**Keep the hooks; give the human a narrow standing housekeeping grant, safe cleanup commands,
and refusals based on the destination and operation.** Build on existing delegation and session
identity rather than add a fourth session role. Keep broad pairing as an equally supported route.

#164's proposed removal would eliminate these aw hook prompts in the owner-started harness, but
also remove team guards, opt-in safeguards, session observation and checks on writes aimed at
other lanes or aw state. It would not reliably make aw commands work: `refuseAgent` still refuses
owner commands when hooks are absent. Removing that check too would erase another protection.
The owner Git dispatcher already skips aw for ordinary human Git; do not confuse it with the
harness hooks or remove the shared lane ref protection (R59).

Principle 3 means the human decides how their checkout is used; it does not give an unattached
agent authority over someone else's live lane. Principle 7 means an agent the human invited to
act for them should not need repeated aw approval for that role. Existing `aw pair`, `aw pair
--session <h:id>` and the personal `user.owner_sessions = "pair"` already express that choice.
Keep them, describe their actual reach, and offer them during onboarding/audit. Do not silently
change every owner session to pair: starting directory is not proof of human presence or review.
The narrow housekeeping grant serves the person who wants maintenance without product-code edits.

Other directions considered:

| Direction | Decision |
|---|---|
| Remove owner harness hooks entirely (#164). | Reject blanket removal for the losses above; resolve the nuisance with authority appropriate to the task. Record this as an alternative resolution, not implementation of the literal request. |
| Use pair for everything. | Available immediately, and recommended when the human wants that full authority. Too broad as the only housekeeping route. Fix the help text. |
| Extend global maintenance's TTL or whitelist `rm` in `[delegation] maintenance`. | Reject. TTL does not limit the target; a first-word `rm` exemption would apply far beyond the requested directory. Keep existing maintenance compatible. |
| New session-bound housekeeping scope in `delegate`. | Adopt. Grants operations through aw, not arbitrary writes to worktrees or the database. One grant covers repeated requests during that session. |
| Allow undelegated proof-based sweep and ignored deletion outright. | Retain the existing sweep authority boundary. Deletion lacks proof, and sweep includes teardown/data disposal and, today, archive pruning. Reversibility helps but is not authority over another session. |
| Commands for sweep blockers and destination-aware hooks. | Adopt together; neither requires dropping identity, holds or team protections. |

## Proposed behavior

### One grant, session lifetime

The human grants an existing owner session:

```sh
aw delegate --scope housekeeping --session claude:<id>
```

It lasts for that running session, across turns and same-process harness-ID changes, until
revoked, session end or verified process death. An optional `--ttl` sets an earlier expiry;
the existing maintenance TTL rules remain unchanged. No global forever grant, inheritance by
other sessions, automatic renewal after a process restart, or widening by `cd`. A lane session
must detach first; this grant does not change its identity or take its hold. A process without
verifiable identity uses an explicitly time-bounded grant under existing maintenance limits.
The state record binds the workspace, session and process identity and reports its effective
scope and expiry in `aw whoami --json`, `aw delegate --status --json` and the session context.

Granting is a human Guard action. A harness that can ask may approve this command once in place;
do not require a separate terminal ritual as well. Existing conversation authorization must not
be followed by another invented aw confirmation after that approval. An agent cannot mint,
extend or edit the grant by itself. Harnesses without Ask receive the exact human grant command.
Self-revocation and status remain available, including with broken configuration. Do not build
a natural-language authorization detector into aw.

| Operation | Unattached, no grant | Housekeeping | Pair |
|---|---|---|---|
| Read diagnostics, preview cleanup | Allow | Allow | Allow |
| `aw detach --session H:ID --lane N` | Allow already; command refuses live process | Same | Same |
| Ordinary `aw sweep --apply [lane…]`, retry of ordinary cleanup | Ask | Allow with all proofs; no tip-archive pruning | Allow, existing safeguards apply |
| Clear selected undeclared ignored blockers through the new archive operation | Ask | Allow after validation | Allow after validation |
| `aw park` / `aw unpark` | Ask | Allow, existing liveness/work checks retained | Allow |
| Propose a generated-path change | Allow read-only proposal | Allow proposal | Allow proposal/edit |
| Apply generated-path change to owner configuration | Refuse with pair/review route | Same; not housekeeping | Allow under human review and team guards |
| Raw `rm` in another lane; arbitrary edits to aw state | Refuse with safe command and pair grant | Same | Existing pair authority; team rules still apply |
| Edit owner product code | Attach or pair | Same | Allow |
| `sweep --pushed`, discard/force, prune archives, upgrade, grants, setup, shared-container changes | Existing Ask/refusal or other applicable grant | Not covered | Existing pair authority and team safeguards |

Cover `--flag=value`, wrappers, substitutions, compound commands and unknown options consistently.
A retry is authorized by the stored journal operation, not just the word `--retry`; a reclaim or
forced-discard retry never fits housekeeping. Maintenance custom commands do not become part of
housekeeping. The human may still grant a broader pair or existing maintenance scope deliberately.

### Clear blockers without losing them

Add `aw sweep --clean-ignored <lane>` as a preview. It lists only undeclared ignored blockers
from the lane's recorded repositories, their paths, entry types, file count and bytes where
readable. Say “2 ignored paths (directories)” rather than “2 ignored files” for the Cypress case.
Support project/path selection for cleaning only what the human asked for. Require one named
lane; reject wildcard/escaping path selections and incompatible sweep flags.

Preview produces a local operation manifest and the exact apply command, such as `aw sweep
--clean-ignored 02 --apply --check <id>`. The manifest binds lane generation, repositories,
selected entries and their identities; it grants no authority. The hook can read its resolved
destinations without running Git. No additional human confirmation is needed when housekeeping
already covers the command, except an independently applicable team ask guard.

Apply refuses live or uncertain holds (named detach remains the explicit recovery), claiming/
setup, parked lanes, wrong markers/branches, unreadable targets and changes since preview. It
must not remove tracked/untracked changes, declared secrets, local-file copies, aw-created
links, other worktrees or shared Git state. It archives only the selected ignored material into
a private location outside recyclable lanes, with an inventory, modes and symlink metadata.
Do not follow symlinks out of a selected tree. Recheck directory contents recursively: a parent
ignored directory can contain protected or declared children.

Archive completion must be durable and verified before removing originals. Prefer an atomic
move where possible; across filesystems copy, verify and then remove, stopping on changed
entries. Journal partial work and disk-full/interruption errors so retry never destroys the only
copy. A lane being reused, a new hold or a changed target invalidates the operation. Use existing
lane mutation serialization and revalidation; never promise protection from an uncooperative
external writer. Progress is plain and stable for agents and live for terminals.

Extend `aw archives --files` to list these archives, and `aw archives --files --restore <id>`
to restore them. Restore verifies the original lane generation and refuses collisions; `--to
<directory>` recovers files after a lane has gone. Report the exact restore command after apply.
Restoration within the same lane is covered by housekeeping only while it is safe and unheld;
other destinations use their normal write authority. Keep these archives through sweep and lane
reuse. No automatic file-archive expiry; explicit permanent purge remains a separate human Guard
action. Neither diagnostics nor manifests expose file contents.

### Declare generated paths through review

Add `aw config generated add <project> <path>…` and an explicit `--workspace` variant. With no
`--apply`, produce a validated minimal diff without changing configuration. Check the effective
layers/locks, project, relative paths, duplicates, and overlaps with secrets/local files. Reuse
the existing `generated` matching semantics, including descendants of ignored directories.

`--apply` edits the team `workspace.toml` only in an authorized pair session or a lane's own
checkout, with the diff reviewed by the human or merged normally (R63). Preserve unrelated
configuration and comments. A housekeeping grant cannot bless a future deletion policy: the
one-off archive command is the immediate way out. A declaration affects later sweep proof;
it never deletes files itself. Generated contracts (R70) are a separate concept.

### Refuse for the effect, with a working exit

Keep recorded session identity. Classify the resolved destination as owner product files,
lane N at generation G, aw-managed state, shared Git metadata, or outside aw's domain. Apply
the same classification to file tools, redirects, `git -C`, command cwd and symlink targets.
Do not infer scope or grant authority from location. Unknown write effects fail closed where
aw's protection applies; diagnostic alternatives must be commands that actually pass.

For the issue's raw deletion, name “lane 02's undeclared ignored files”, offer the preview/apply
route and the exact housekeeping grant, and explain that raw arbitrary deletion instead needs
`aw pair --session <this-id>`. For owner code, name attach or pair; for missing maintenance
authority, name the scope that covers the requested command. Do not offer attach as the fix for
editing an existing foreign lane. Never claim that a grant bypasses an enabled team guard.

Team command/path guards and opted-in safeguards continue to apply to pair and housekeeping,
including the paths a built-in cleanup will touch. Evaluate manifest paths before approval in
the hook; commands revalidate the manifest before mutation. A matching deny guard remains a
deny, an ask guard still asks, and a missing requirement fails closed. No network, subprocess or
recursive directory walk is added to the hook (R1, R2, R54–R56). The filesystem work belongs in
the command. Hooks remain cooperative guardrails, not a security sandbox.

## Phases and done-when criteria

### 1. Make owner authority explicit and pin current behavior

Implement the session-bound housekeeping record using existing delegation/session machinery,
expiry and revoke/status recovery. Define operation classification once for hooks and commands;
do not use mere hook-file presence as proof of a new grant. Correct pair help/context and show
effective authority. Separate archive pruning from housekeeping sweep, preserving the existing
human/maintenance behavior with clear output.

**Done when:** Permanent acceptance scenarios reproduce the current no-grant/maintenance/pair
matrix and the new grant's allowance for ordinary sweep, park/unpark and ordinary retries.
Grant/revoke, wrong session/workspace, expiry, process restart/reuse, same-process ID changes,
lane-scope attempts, forged records, hooks absent, unsupported Ask and broken-config recovery
are covered. One human approval covers repeated eligible commands; an unmerged/dirty/held lane
is still kept. `--pushed`, grant escalation and tip-archive pruning are excluded. R23, R25,
R60–R64, R77, R80 hold.

**Resolves:** #164's repeated default owner-command prompts for granted housekeeping; #166
direction 1 and the authority half of its sweep inconsistency. #166's stale-session step already
uses #167's `aw detach --session`; retain its live-process refusal, do not redesign it.

### 2. Preserve and clear undeclared ignored blockers

Implement preview/manifests, selection, archive/apply, journal recovery, list and restore through
the existing app/component boundaries. Share blocker discovery with sweep so they cannot drift.
Housekeeping authorizes this built-in operation, not a shell command prefix or direct DB writes.

**Done when:** An unheld merged lane with `cypress/screenshots/` and `cypress/videos/` is kept,
the selected paths are archived with exact counts, a subsequent sweep can recycle it, and bytes
can be restored after recycling. Disk-full/copy failures, interruption/retry, collisions,
non-UTF8/unusual names, symlink/parent escapes, declared children, protected paths, live/new
holders, generation changes and concurrent sweep/claim all preserve the last good copy. Apply
without authority asks once; repeated valid housekeeping applies do not. Every team deny/ask
still works on the resolved internal destinations. R23, R25, R54–R59, R67, R68, R72 hold.

**Resolves:** #166 direction 2's ignored-file cleanup and the command-safety half of the
sweep/delete inconsistency; #164's common “clear what is left” workflow.

### 3. Offer reviewed generated declarations

Implement validated proposal/apply, respecting team locks and separate workspace/project lists.
Point sweep to the exact declaration command when builds are responsible, alongside one-off
archive cleanup. Correct directory/file language in text and JSON.

**Done when:** Cypress paths can be proposed without owner changes or a grant; an authorized
pair can apply the precise diff, while housekeeping alone cannot. Lane edits stay in that lane.
Duplicate declarations are idempotent, invalid/secret/broad unsafe overlaps are rejected with a
fix, comments/unrelated settings survive, and generated paths inside ignored parents work as
existing merge evidence expects. R6–R10, R25, R63, R67 hold.

**Resolves:** #166 direction 2's generated-path command. It deliberately retains human review of
future cleanup policy instead of treating a one-off cleanup request as that approval.

### 4. Finish destination-based decisions and the complete workflow

Replace owner-tree shorthand with resolved protection targets and exact applicable grants across
file and shell decisions. Every sweep blocker gets a supported next action: detach a stale hold;
end a live session; setup an incomplete lane; unpark; address/complete notes; commit/review work;
archive ignored blockers or declare output; explicitly refresh stale proof; retry failed cleanup;
or doctor/repair an unreadable marker, lock, state or repository. Some require human decisions;
do not automatically unlock, mark work done, repair uncertain state or force-remove it.

Keep report-only diagnostics offline (R2): report local/cached forge evidence and its freshness,
and name an explicit mutating refresh command when proof needs the forge. Add that refresh to
housekeeping only for recorded lane/base evidence, without owner checkout pulls or publication.
The hook reads no forge. Ensure blocker recommendations are available as stable structured
actions with target, command, required authority and protected work, and human output ends with
what needs the person. Update requirements/specs, reference help, generated instructions,
onboarding and audit to match the final authority model.

**Done when:** From the owner checkout, an agent can diagnose lane 02 without a grant, release
its legacy placeholder with named detach, use one granted scope to archive ignored leftovers
and sweep, and repeat on another unheld lane with **zero further default aw confirmations**.
The same test leaves a live lane, owner files, unmerged commits, configured secrets and team
guards intact. Cwd changes do not change authority; mixed commands cannot hide foreign writes.
No-grant refusals name the correct grant and a runnable safe alternative; Codex/OpenCode have a
one-command human exit. All report-only tests assert no network. The full acceptance suite,
relevant unit/race tests, architecture checks, four-platform CI and hook latency checks pass
with `-count=1` and the repository's required TMPDIR. R1–R5, R14, R25, R54–R64, R72,
R77–R82, R90–R92 hold, with explicit amendments for session-lifetime delegation.

**Resolves:** #166 direction 3 and completes its three housekeeping requests. Resolves #164's
nuisance through explicit authority and accurate decisions, while declining blanket hook removal.

## Delivery and issue disposition

This is not small enough to implement during the design session: it changes authorization and
grant lifetime, adds durable filesystem recovery, and changes generated-file policy and the
hook/command boundary. Commit the approved plan and README index entry alone, merge that
documentation, then stop. No code, generated settings or issue closure belongs in that commit.
Implement in later phases; update both status and index as phases land.

Keep [#164](https://github.com/connor981332/agent-workspace/issues/164) and
[#166](https://github.com/connor981332/agent-workspace/issues/166) open after plan approval/merge.
Close them only after implementation and verification, explaining #164's chosen alternative to
hook removal. [#167](https://github.com/connor981332/agent-workspace/issues/167) and
[#169](https://github.com/connor981332/agent-workspace/pull/169) are the completed foundation;
do not reopen their placeholder lifecycle design or use `AW_SESSION` impersonation for recovery.

## Implementation decisions

- Phase 1: installed hook files do not prove approval of a new housekeeping grant. An Ask-capable
  hook records a short-lived offer bound to the exact grant arguments and requesting session. The
  command consumes it on execution (the cooperative harness executes after human approval). A
  missing offer refuses with the human command; no natural-language authorization is inferred.

- Phase 2 correction: there is no common filesystem mutation lock today. `useLock` serializes lazy
  checkout only; sweep revalidates before mutation but does not hold that lock. Extend a stable
  per-lane lock outside recyclable lane state to checkout, sweep, discard and file archive mutation.
  Hold a state write transaction for final holder/generation validation and file transfer/removal;
  new cooperative holds cannot appear inside that interval. Slow copy work stays outside the state
  transaction and is revalidated before removal. This adds the missing serialization rather than
  assuming the existing `useLock` already protects cleanup. External uncooperative writers remain
  outside the guarantee. Phase 2 preparation may overlap phase 1 CI; its PR follows phase 1 merge.

- Phase 2 review (2026-12-04), before its PR:
  - Preview is the read-only diagnostic the authority table describes. It lists a held or dirty
    lane's leftovers, recording why apply will wait (`blocked`, with the exact named-detach exit for
    a stale hold), instead of failing. Apply keeps every strict check.
  - A `clean-ignored` journal entry is not a lane removal. It never keeps a lane by itself (the
    archive is verified before any original is removed), its structured `next` is the manifest's
    own apply command, and `aw sweep --retry <id>` refuses it with that command. A later
    successful cleanup of the lane supersedes older failed ones, and `--apply` closes entries
    whose lane generation is gone. Their archives stay listed by `aw archives --files`.
  - Restore copies each entry beside its destination under a private name, verifies it and renames
    it into place, so an interrupted restore can be retried; an identical earlier restore counts as
    done, and any other collision is refused before anything is copied. Entries whose originals
    were never removed have nothing to restore, so a partly applied archive is still recoverable.
  - Git rechecks run just before, not inside, the state transaction: holding it cannot stop Git,
    and with `busy_timeout(0)` a long transaction would make hooks wait. The transaction keeps the
    holder/generation check, parents, inventory recheck and the transfer or removal.
  - If a write slips in between the last check and an atomic rename, the archive records what the
    rename actually moved rather than stranding the only copy.
  - Guards judge a symlink entry at its own path (only parents are resolved): cleanup removes or
    recreates the link and never writes through it. The hook skips reading the manifest when no
    path guard or secrets safeguard could match, keeping the hot path unchanged.
  - The no-grant Ask for `--clean-ignored --apply` and `archives --files --restore` now says what
    the command does and names the housekeeping grant for this session, rather than "removes lanes"
    or "makes branches".

- Phase 3: the edit is text, not a re-serialization. go-toml's position-aware parser finds the
  key or the table header; the result is parsed again and refused unless only that array gained
  exactly the new paths. A path already covered by a declaration is reported and skipped, so a
  repeat is idempotent. Paths that would cover the whole repository, aw's or Git's own paths, a
  secret, a local file, or (for `--workspace`) a project's directory are refused with a fix. The
  target file follows recorded identity, not the agent's directory: a lane session's own lane, a
  pair session's owner checkout. The human chooses by where they run it.

### Phase 4

- **Reports went offline (R2).** Before phase 4, a report-only `aw sweep` asked the forge live.
  Reports now read `.git/aw/forge-proofs.json`, which `--apply` and `--refresh` write, keyed by lane
  repository, base and exact head, so a changed head is never proven by an old answer. `--refresh`
  replaces the old advice to `aw pull`, which changed the owner's checkout; it fetches only each
  lane's recorded remote-tracking base into that ref.
- **Secrets are still destinations.** The end-to-end test found that an unattached file-tool write
  to the owner's configured secret was allowed when the secrets safeguard was off, because the
  secret branch skipped the unattached check. The destination and team-guard checks now run first.
- **Actions, not just prose.** `Next` stays for people; `Actions` gives agents the command and the
  authority it needs (`anyone`, `housekeeping`, `maintenance`, `lane`, `review`, `human`). Nothing
  is unlocked, marked done or force-removed automatically: unreadable state points at `aw doctor`,
  and a live session's hold is the human's decision.

