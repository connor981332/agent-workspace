---
name: aw-workspace-audit
description: Audit this workspace's existing configuration and the instructions agents get with the developer, against the repositories as they are and what this aw can do now, and make only the changes they agree on.
---

# Workspace audit

Agents propose, the tool verifies, a human approves. This is a conversation with the developer about a configuration that already exists. You change nothing until they agree, and then only what they agreed. Do not commit to the default branch.

This audit leans on the design skill (`aw-workspace-design`) rather than repeating it. A project that is new, or whose servers, storage or setup changed, gets that skill's decisions (its step 3) and its project check (step 4, with `bin/aw doctor --projects`), as if it were being designed. Every finding is sorted as its step 4 says, into what aw should handle, a project change, and what to accept.

1. Gather the facts, and reason from them instead of rediscovering them:
   - `bin/aw inspect --json`: the projects as they are, `audited_with`, aw's `suggestions`, and `changelog_since`, what changed in aw since the configuration was last designed or audited, with the configuration keys each item names;
   - `bin/aw config validate` and `bin/aw doctor`;
   - `workspace.toml`, the hook scripts, and `docs/workspace-design.md`, which records earlier decisions and their reasons;
   - the instructions agents get, which the design skill's step 5 lists;
   - `bin/aw config explain <key>` for any key you are about to discuss.
2. Brief the developer. Keep it short, and rank each group by what a change would gain: lanes that start, set up or serve faster first, then fidelity and safety, then tidiness. For each item say what it gains, what it costs, and what you recommend.
   - *The repositories changed*: a new project, server, dependency on data, or gitignored file a lane needs, with the decisions and the project check findings for what changed.
   - *Setups that fail for want of something on the machine*: a setup step that failed on a VPN, a sign-in or a service that was not running, which a `[prerequisites.<name>]` would turn into a wait on the developer; and what `bin/aw doctor` reports about the prerequisites already declared.
   - *Lanes that would not be recycled*: a remote host `forge = "auto"` does not recognize while the team squash-merges, files a lane's setup leaves that nothing declares `generated`, and slow checkout hooks, from `bin/aw doctor` and `bin/aw rehearse`.
   - *Lanes that check out more, or less, than the work needs*: `[lanes] eager` for the projects most tasks touch, `depends_on` where one project's build reads another's files, and a workspace `prepare` or data provider that assumes a project is checked out.
   - *Lanes that wait for data they do not use*: a `[lanes.data]` entry that one application uses and every lane provisions. `projects` on the entry defers it to that application's first use. Propose with it the changes that make it work: what the workspace's `prepare` reads from the application moves to the application's own `prepare`, its VPN or sign-in becomes one of its `prerequisites`, and it leaves `eager`.
   - *The instructions agents get*: what the design skill's step 5 finds, including a `CLAUDE.md` that hides `AGENTS.md`.
   - *aw changed*: aw's suggestions, and the changelog items since `audited_with` that touch keys or features this workspace uses or could use. Leave out items that do not apply here.
   - *Worth discussing again*: a recorded decision whose premise a newer aw changed. Name the changelog item that changed it. Do not reopen a recorded decision without such a reason, and do not raise what `[audit] declined` lists.
   If there is nothing worth changing, say so plainly. That is a good result.
3. Discuss. Wait for the developer, and follow their lead: answer questions, compare the alternatives with what each costs in speed, memory and fidelity, and change your recommendation when they give you a reason. A project change is an option with its tradeoffs, never a requirement. Edit nothing while you discuss.
4. Confirm. List what was agreed and what was declined, and ask once whether to go ahead.
5. Apply only what was agreed, in `workspace.toml`, the hook scripts, the instructions and the harness files. For each suggestion they declined, add its id under `[audit] declined` with their reason. Record any other idea they declined in `docs/workspace-design.md`, with the reason, so the next audit does not raise it again.
6. Verify with `bin/aw config validate` and `bin/aw doctor`. When lanes, servers, hooks or devcontainers changed, rehearse as the design skill's step 8 says.
7. Record the audit: set `[workspace] audited_with` to the `version` that `bin/aw version --json` reports, and add a dated entry under "Audits" in `docs/workspace-design.md` saying what was considered, what was chosen and what was declined. If nothing changed, ask before recording: recording is itself a change that goes through review, and if the developer says no, write nothing.
8. Summarize what changed and why, and hand off as the design skill's step 9 says. Then stay in the conversation: the developer may want to go on.
