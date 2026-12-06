---
name: aw-workspace-design
description: Design this workspace's lanes, resources, providers and lifecycle hooks from what aw inspect finds, then prove the result with aw rehearse.
---

# Workspace design

Agents propose, the tool verifies, a human approves. You are writing a proposal. Do not commit to the default branch.

aw adapts to the projects as they are. A project change is an option you offer, with its tradeoffs, never a requirement you impose.

1. Run `bin/aw inspect --json`, and reason from its facts instead of rediscovering them.
2. Find the alternatives the projects already offer, and stop to ask the human about each before you write any configuration. Existing tooling says what the team prefers, so read it as a statement, not as noise. Look for:
   - a devcontainer beside commands that also run on the host. If it lists a gitignored local Compose
     slot, offer `projects.<name>.local_compose` so aw can own that whole slot (mount, seat ports and
     label); keep the editor's workspaceFolder. With no slot or committed aw wiring, aw generates
     `.devcontainer/aw/devcontainer.json` and the developer selects its `(aw)` choice in VS Code;
     Rebuild keeps that choice. Offer a local slot as a small optional project MR if the developer
     prefers one configuration: list it and create it when missing in initializeCommand without
     overwriting it. Explain the picker versus single-configuration tradeoff; ask before
     changing the project, and do not replace a local file whose settings the developer needs;
   - an in-memory or mock switch beside the real service in Compose, such as an event bus that can run without Kafka;
   - a database in Compose and one on the host;
   - Compose profiles, or a gitignored settings file, through which each developer already opts into services;
   - earlier worktree tooling, and how it behaved (a single app slot, a shared container).
   For each, give the human the choices, what each costs in speed, memory and fidelity, and your recommendation, then wait for the answer. Record the question, the choice and the reason in `docs/workspace-design.md`. Where the team supports several setups, the configuration supports each of them. Decide silently only where there is one reasonable answer.
3. For each project, decide and explain:
   - whether lanes get a worktree, or run the owner's checkout with lane settings;
   - which servers exist, which are scarce, and how they group into resources, with capacity, preemption and time limits;
   - which data needs a provider, and what template it starts from;
   - which lifecycle hooks are needed, and write them, safe to rerun;
   - which team commands exist, and what each needs;
   - which token resources exist, such as emulators or simulators;
   - which gitignored files a lane needs, from what aw inspect lists: `secrets` for anything an agent must not read, `local_files` for the rest, and nothing that is not needed;
   - what builds, tests and setup leave behind (logs, test reports, `tmp/`, caches), in `generated`, so that it does not keep a merged lane from being recycled; a glob such as `**/rspec.xml` matches at any depth;
   - how merged work is recognized: ask whether the team squash-merges or rebases. A lane is proven merged locally only when its commits reach the base unchanged, so a squash-merged lane needs the forge to ask. Set `[workspace] forge` when `bin/aw doctor` says `auto` does not recognize a remote's host;
   - which projects most tasks touch: list them in `[lanes] eager`, so every lane starts with them checked out and set up. A lane checks any other project out on first use (`bin/aw use <project>`, or `aw run` and `aw serve` in it), so a large workspace's lanes stay small. Give a project whose build or tests read another's files `depends_on` that project, and it comes along. The workspace's own `prepare` and data providers run before most projects are checked out: one that reads a project's directory needs that project in `eager`;
   - which repositories have their own post-checkout hook (aw inspect lists them), and whether lanes need it: every new or recycled lane runs it, and `bin/aw rehearse` says how long it took. `post_checkout = "skip"` turns a slow one off;
   - what the machine must have before a project's setup can work, such as a VPN for a private registry, a signed-in cloud CLI or a running Docker: declare each as `[prerequisites.<name>]` with a `check` that exits 0 when it is met, the `fix` the developer runs and a `message` saying why, and list it under the project's `prerequisites`. aw then checks it before that project's setup and waits on the developer instead of failing. When a setup failed (`bin/aw doctor`, or the failure aw handed you), ask whether its cause is one of these before changing the hook;
   - which settings the project's hooks read, in `[projects.<name>.env]`.
4. Check each project's own code for what goes wrong when several copies run side by side, one per lane. `bin/aw doctor --projects` reports what a program can find; look for what it cannot:
   - ports that cannot be set from the environment;
   - database names that do not vary per lane;
   - fixed Redis databases, queue names, bucket names or file storage paths;
   - browser cookies scoped to `localhost`, which collide across lanes (use `AW_HOSTNAME`);
   - idempotency keys for external providers that can repeat across restored snapshots;
   - secrets read in ways that break through links, or printed in logs;
   - absolute paths that differ between host and container.
   Sort every finding into one of three groups, and say which and why. *aw should handle it*: a gap or a bug in aw, which the project should not work around; it goes in your report as a request for aw. *A real lane problem in the project*, which would go wrong even with a perfect aw, such as a gitignore missing a rule for local env files: only these become project changes. *Accept it*: reviewed and fine, recorded in the project's `accepted_findings` with the reason. Offer each project change to the human as an option with its tradeoff, and make only those they choose, one finding at a time, with a test where one is practical. Open them with `bin/aw changeset`: the same branch in each affected project, linked merge requests and a merge order; the publication policy applies. For the most important fixes, propose a lane guard, so that branches from before the fix are refused.
5. Write `workspace.toml`, the hook scripts, and `docs/workspace-design.md`, which records each decision and the reason for it. Set `[workspace] audited_with` to the `version` that `bin/aw version --json` reports, so that a later audit knows which aw this design was made with.
6. Check it with `bin/aw config validate` and `bin/aw doctor`.
7. Run exactly `bin/aw rehearse`, from the lane root and with no `cd` prefix or pipe, so that the permission `aw onboard` granted matches it, and work from what it reports. It also recycles a lane, as the warm pool does: one it says would never be recycled needs `generated` for what its setup leaves. It tests the lane as it is now, in a throwaway copy with its own containers, so the human's checkout is not touched. When it refuses a project's own file, do not edit the project to make it pass: if the configuration never starts that file, record it in the project's `accepted_findings` with the reason, as `[projects.<name>.accepted_findings]` followed by lines like `"compose.legacy.yaml" = "never started; lanes use the shared database"`; if it is a real problem in lanes, offer the project change to the human as an option; if aw should handle it, say so in your report as a request for aw.
8. Stop, and report what you decided and why, and each project finding with its group and what became of it. Hooks run with the user's privileges, so a person reviews the result. In a pair session in the owner checkout, the usual route, leave the changes there for the developer to review; if they want a branch and a merge request, `bin/aw move-to-lane "<purpose>"` moves the work to a lane. In a lane of your own (`aw onboard --lane`), the result goes on the lane's branch and through a merge request.
