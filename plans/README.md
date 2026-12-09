# Plans

Plans for building Agent Workspace itself. Each plan is one file, `plans/<slug>.md`, whose first
`## Status` block has these fields: **State**, **Updated** (YYYY-MM-DD), **Branches / MRs**,
**Done**, **In progress** and **Next step**, so a reader with no session memory can resume from it.
State is one of `DRAFT`, `PLANNED`, `PARTIALLY IMPLEMENTED`, `FULLY IMPLEMENTED` or
`FULLY VERIFIED`, and the row below must agree with it. This follows the plan convention from
requirement R82 until the framework
ships its own plan mechanism.

| Plan | State | Updated | Summary |
|---|---|---|---|
| [release-candidate.md](release-candidate.md) | PARTIALLY IMPLEMENTED | 2026-11-10 | Milestones, acceptance suite, module layout, benchmarks, release pipeline and CI for the Go release candidate. |
| [agent-feedback.md](agent-feedback.md) | FULLY IMPLEMENTED | 2026-11-13 | Response to the 0.1.5 agent ergonomics feedback, change requests and owner feature requests, in five phases. |
| [workspace-audit.md](workspace-audit.md) | FULLY IMPLEMENTED | 2026-11-13 | `aw audit`: an agent discusses an existing workspace configuration against the repositories and aw's newer capabilities, and applies agreed changes through review. |
| [dogfood-0.3.md](dogfood-0.3.md) | FULLY IMPLEMENTED | 2026-11-17 | Response to the 0.3.0 dogfood feedback: bugs, output, content merge proof, session identity and derived lane state, guard tiers, prerequisites. |
| [dogfood-0.4.md](dogfood-0.4.md) | FULLY IMPLEMENTED | 2026-11-17 | Response to the 0.4.0 dogfood feedback: guard and sweep bugs, scans that skip secrets, no trust prompts on `aw new`, lazy worktrees. |
| [architecture-review.md](architecture-review.md) | PLANNED | 2026-12-02 | Findings of the architecture audit: the missing application layer, harness and runner knowledge spread by concern, string-encoded fixes, sessions without a home, output by discipline, small drifted duplicates. Findings only, with the owner's direction; the work is in architecture.md. |
| [architecture.md](architecture.md) | FULLY IMPLEMENTED | 2026-12-03 | The refactor the review calls for, in six phases: a message and fix type, the application layer, harness descriptors and a runner interface, a sessions package, output through ui.Out, and specs that match the code. |
| [owner-housekeeping.md](owner-housekeeping.md) | FULLY IMPLEMENTED | 2026-12-05 | Owner-session prompt inventory and a four-phase response to #164 and #166: session-bound housekeeping authority, recoverable ignored-file cleanup, reviewed generated paths and destination-based guards. |
| [agent-context.md](agent-context.md) | FULLY IMPLEMENTED | 2026-12-05 | How agents learn to work in a workspace: no `CLAUDE.*` files, the personal layer at session start, a daily `aw` skill, a short always-on core with generated facts, and onboarding skills that review `AGENTS.md`. |
| [agent-trust.md](agent-trust.md) | PARTIALLY IMPLEMENTED | 2026-12-08 | aw treats agents as capable colleagues: every rule sorted into the tiers, agents can onboard a workspace, the owner checkout pairs by default, lanes own every branch they create, a foreman session coordinates lanes, and one-prompt onboarding. |
