---
name: aw
description: >
  REQUIRED for any change in an aw workspace (a checkout with workspace.toml and bin/aw), before the
  first edit. Triggers: lanes, attach, running tests or a team command, starting or serving an app,
  ports, hostnames, databases, snapshots and test data, branches, commits, pushing, PRs and MRs,
  rebases, worktrees, notes, finishing or handing off work, and any refusal or question from aw. Not
  for designing or auditing the workspace's configuration, which aw-workspace-design and
  aw-workspace-audit cover.
---

# Working in an aw workspace

Several agents work here at once, each in its own lane: a worktree of the projects one piece of work uses, with its own branch, ports, hostname and data. aw keeps the lanes apart. When it refuses something, its message says what protects whom, and the command to run instead.

Before the first edit:

1. `bin/aw whoami` says where this session is: the owner checkout, a lane, or a pair session.
2. The owner checkout belongs to the human. Reading needs nothing, there or from a lane. Before changing anything, run `bin/aw attach "<what you are working on>"` and work in the lane root it prints.
3. If your working directory stays where it was, start each shell command with `cd <lane root> &&`, and give file tools absolute paths inside the lane.

In a pair session, which only the human starts (`aw pair`), you work in the owner checkout with them, and their review of the diff is the safeguard. `bin/aw move-to-lane "<purpose>"` gives the work a branch of its own when they want one.

Read the guide for the topic before you act on it. Each is a file beside this one:

- `lanes.md`: claiming a lane, its projects, notes, finishing and handing off.
- `running.md`: tests, team commands, servers, ports, hostnames, and waiting for a shared resource.
- `data.md`: databases and test data, snapshots, starting fresh.
- `publishing.md`: commits, branches, pushing, merge requests, rebases.
- `refusals.md`: what aw's refusals, questions and warnings mean, and what to do about each.

This workspace's own facts, such as its projects, team commands and resources, are in aw's generated block in `AGENTS.md` and in `workspace.toml`. `bin/aw config explain <key>` says what a key does and where its value came from.
