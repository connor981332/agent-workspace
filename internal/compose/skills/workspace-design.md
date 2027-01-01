---
name: aw-workspace-design
description: Design this workspace's lanes, resources, providers and lifecycle hooks from what aw inspect finds, review the instructions agents get, then prove the result with aw rehearse.
---

# Workspace design

Agents propose, the tool verifies, a human approves. You are writing a proposal. Do not commit to the default branch.

aw adapts to the projects as they are. A project change is an option you offer, with its tradeoffs, never a requirement you impose. For how any configuration key works, run `bin/aw config explain <key>`, and for the keys a table has, `bin/aw config reference <table>`, rather than guessing; the steps below say what to decide, not how each key works.

1. Run `bin/aw inspect --json`, and reason from its facts instead of rediscovering them. If the workspace itself is not a Git repository (`bin/aw doctor` says it is kept as plain files, with the tradeoffs), tell the human once what that costs and that aw recommends a repository, and let them choose. It is not required: carry on either way.
2. Find the alternatives the projects already offer, and stop to ask the human about each before you write any configuration. Existing tooling says what the team prefers, so read it as a statement, not as noise. Look for:
   - a devcontainer beside commands that also run on the host: ask whether lanes run in it, and, if the developer wants one configuration in their editor rather than a picker, whether to give aw a gitignored local Compose slot (`bin/aw config explain projects.<name>.local_compose`). That is a project change: ask first, and do not replace a local file whose settings the developer needs;
   - an in-memory or mock switch beside the real service in Compose, such as an event bus that can run without Kafka;
   - a database in Compose and one on the host;
   - Compose profiles, or a gitignored settings file, through which each developer already opts into services;
   - earlier worktree tooling, and how it behaved (a single app slot, a shared container).
   For each, give the human the choices, what each costs in speed, memory and fidelity, and your recommendation, then wait for the answer. Record the question, the choice and the reason in `docs/workspace-design.md`. Where the team supports several setups, the configuration supports each of them. Decide silently only where there is one reasonable answer.
3. For each project, decide these, and ask the human the question beside each where the answer is theirs:
   - whether lanes get a worktree, or run the owner's checkout with lane settings;
   - which servers exist, which are scarce, and how they group into resources: how many lanes may run them at once, and may the owner cut in line?
   - which data needs a provider, and what it starts from, and whether every lane needs it: data that one application uses names it in `projects`, so that lanes for other work start without its database, network or credentials;
   - which lifecycle hooks are needed: write them, safe to rerun;
   - which team commands exist, and what each holds while it runs;
   - which token resources exist, such as emulators or simulators;
   - which gitignored files a lane needs, from what aw inspect lists: `secrets` for anything sensitive, `local_files` for the rest, and nothing that is not needed. Listing a file in `secrets` does not stop agents reading it: ask the human whether aw should ask them before an agent reads one, which takes `"secrets"` in `[safeguards] enable` and is off by default;
   - what builds, tests and setup leave behind (logs, test reports, `tmp/`, caches), in `generated`, so that it does not keep a merged lane from being recycled;
   - how merged work is recognized: does the team squash-merge or rebase? A squash-merged lane is proven merged only through the forge, so set `[workspace] forge` when `bin/aw doctor` says `auto` does not recognize a remote's host;
   - which projects most tasks touch, for `[lanes] eager`, and which project's build reads another's files, for `depends_on`. The workspace's own `prepare` and data providers run before other projects are checked out: one that reads a project's directory needs that project in `eager`. Where only that project needs the result, such as its runtime version, prefer the project's own `prepare`, and keep in the workspace's only what every lane needs;
   - which repositories have their own post-checkout hook (aw inspect lists them): do lanes need it, given that `bin/aw rehearse` says how long it takes?
   - what the machine must have before a project's setup can work, such as a VPN, a signed-in cloud CLI or a running Docker: a `[prerequisites.<name>]` for each, listed under the project's `prerequisites`. When a setup failed, ask whether its cause is one of these before changing the hook;
   - which settings the project's hooks read, in `[projects.<name>.env]`.
4. Check each project's own code for what goes wrong when several copies run side by side, one per lane. `bin/aw doctor --projects` reports what a program can find; look for what it cannot:
   - ports that cannot be set from the environment;
   - database names that do not vary per lane;
   - fixed Redis databases, queue names, bucket names or file storage paths;
   - browser cookies scoped to `localhost`, which collide across lanes (use `AW_HOSTNAME`);
   - idempotency keys for external providers that can repeat across restored snapshots;
   - secrets read in ways that break through links, or printed in logs;
   - absolute paths that differ between host and container;
   - a `CLAUDE.md` in the project: a Claude Code session started inside the project reads it instead of the workspace's `AGENTS.md`. The project change is to move it into an `AGENTS.md` in the project, which Claude Code reads together with the workspace's.

   **Sort every finding** into one of three groups, and say which and why:
   - *aw should handle it*: a gap or a bug in aw, which the project should not work around. It goes in your report as a request for aw.
   - *A real lane problem in the project*, which would go wrong even with a perfect aw, such as a gitignore missing a rule for local env files. Only these become project changes. Offer each to the human as an option with its tradeoff, and make only those they choose, one finding at a time, with a test where one is practical. Open them with `bin/aw changeset`: the same branch in each affected project, linked merge requests and a merge order; the publication policy applies. For the most important fixes, propose a lane guard, so that branches from before the fix are refused.
   - *Accept it*: reviewed and fine, recorded in the project's `accepted_findings` with the reason, as `[projects.<name>.accepted_findings]` followed by lines like `"compose.legacy.yaml" = "never started; lanes use the shared database"`.
5. Review the instructions agents get, outside aw's generated block: `AGENTS.md`, a `CLAUDE.md` or `.claude/CLAUDE.md` at the workspace root, `.aw/instructions.md`, and each role's `instructions` file. Look for:
   - text that contradicts aw: worktrees or branches made by hand, servers started on fixed ports, a raw `docker compose up`, commits to the default branch, push or merge steps that clash with the publication safeguard, older worktree tooling;
   - text that repeats aw's block or its `aw` skill, which drifts as aw changes;
   - stale facts: projects, paths and commands that no longer exist;
   - team knowledge aw cannot generate and agents lack, which belongs in `.aw/instructions.md`.
   Offer each to the human as a change, with the text you would write, and make only those they choose. A `CLAUDE.md` at the workspace root makes Claude Code read it instead of `AGENTS.md` (`bin/aw doctor` says so): offer to move what it says into `AGENTS.md`, outside aw's block, and delete it. Until they agree, an `@AGENTS.md` line in it keeps `AGENTS.md` read; leave one an earlier aw added where it is.
6. Write the configuration as a draft first, and run `bin/aw config validate <draft>` until it passes: it names unknown keys and the known ones, and an invalid `workspace.toml` stops every session in the workspace. Then write `workspace.toml`, the hook scripts, and `docs/workspace-design.md`, which records each decision and the reason for it. Set `[workspace] audited_with` to the `version` that `bin/aw version --json` reports, so that a later audit knows which aw this design was made with.
7. Check it with `bin/aw config validate` and `bin/aw doctor`.
8. **Rehearse.** Run `bin/aw rehearse` from where you made the changes, the owner checkout in a pair session or the lane root in a lane, as a command of its own, with no `cd` prefix or pipe, so that a permission rule for it can match. If your harness asks for approval, ask the human. Work from what it reports:
   - In the owner checkout it creates two lanes and removes them. In a lane it tests the lane as it is now, in a throwaway copy with its own containers, so the human's checkout is not touched.
   - It also recycles a lane, as the warm pool does: one it says would never be recycled needs `generated` for what its setup leaves.
   - When it refuses a project's own file, do not edit the project to make it pass. Sort it as in step 4: `accepted_findings` with the reason if the configuration never starts that file, an option for the human if it is a real problem in lanes, a request for aw if aw should handle it.
9. **Hand off.** Stop, and report what you decided and why, and each finding with its group and what became of it. Hooks run with the user's privileges, so a person reviews the result.
   - In a pair session in the owner checkout, the usual route, leave the changes there for the developer to review. If they want a branch and a merge request, and the workspace is a Git repository, `bin/aw move-to-lane "<purpose>"` moves the work to a lane.
   - In a lane of your own (`bin/aw onboard --lane` or `bin/aw audit --lane`), the result goes on the lane's branch and through a merge request.
