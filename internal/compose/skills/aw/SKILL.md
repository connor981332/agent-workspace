---
name: aw
description: >
  REQUIRED for any change in an aw workspace (a checkout with workspace.toml and bin/aw), before the
  first edit. Triggers: lanes, attach, running tests or a team command, starting or serving an app,
  ports, hostnames, databases, snapshots and test data, branches, commits, pushing, PRs and MRs,
  rebases, worktrees, starting or coordinating other agents, notes, finishing or handing off work, and any refusal or question from aw. Not
  for designing or auditing the workspace's configuration, which aw-workspace-design and
  aw-workspace-audit cover.
---

# Working in an aw workspace

Agents work here in two places: with the human in the owner checkout, which is the human's own, and alongside them in lanes. A lane is a worktree of the projects one piece of work uses, with its own branch, ports, hostname and data. aw keeps the lanes apart. When it refuses something, its message says what protects whom, and the command to run instead.

Before the first edit:

1. `bin/aw whoami` says where this session is: the owner checkout, a lane, or a pair session.
2. Work where the human started you. In the owner checkout you are a pair session: edit in place, with the human, whose review of the diff is the safeguard. In a lane, change files only there. Reading needs nothing, anywhere.
3. In a lane, if your working directory stays where it was, start each shell command with `cd <lane root> &&`, and give file tools absolute paths inside the lane.

A lane helps when the work should run apart from the human's: it is long, another session is changing the same files, or it needs its own branch, servers or data. From the owner checkout, `bin/aw attach "<what you are working on>"` gives you one for new work, and `bin/aw move-to-lane "<purpose>"` takes the uncommitted changes there with it. Finishing the lane brings you back to the owner checkout. Do not move work the human asked you to do in front of them without saying so.

Some workspaces, or people, want every session in a lane (`owner_sessions = "lane"`). There, aw refuses the first write in the owner checkout and names `bin/aw attach`.

Read the guide for the topic before you act on it. Each is a file beside this one:

- `lanes.md`: claiming a lane, its projects and branches, notes, finishing and handing off, and starting and following other agents' lanes.
- `running.md`: tests, team commands, servers, ports, hostnames, and waiting for a shared resource.
- `data.md`: databases and test data, snapshots, starting fresh.
- `publishing.md`: commits, branches, pushing, merge requests, rebases.
- `refusals.md`: what aw's refusals, questions and warnings mean, and what to do about each.

This workspace's own facts, such as its projects, team commands and resources, are in aw's generated block in `AGENTS.md` and in `workspace.toml`. `bin/aw config explain <key>` says what a key does and where its value came from, and `bin/aw config reference [table]` lists the keys, those not set yet included.
