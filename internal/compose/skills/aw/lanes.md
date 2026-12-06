# Lanes

- `bin/aw attach "<purpose>"` claims a lane for this session, names it from the purpose, and prints its root. Attaching again for the same work gets the same lane back.
- Each repository in a lane is a worktree on the lane's own branch, `aw/<lane>`, which aw tracks the work by. Work on that branch. Do not make worktrees or branches by hand, or switch a repository to another branch: `bin/aw adopt <remote-branch>` continues an existing branch from origin, such as an open merge request, and `bin/aw push --as <name>` publishes under the name the team wants (see `publishing.md`).
- A lane checks a project out on first use. `bin/aw use <project>` checks one out on the lane's branch, with the projects it depends on; `bin/aw run` and `bin/aw serve` do it for you. `AGENTS.md` lists the workspace's projects.
- Paths that instructions name, such as a `scratch/` directory, mean the lane root's copy, not the owner checkout's. A repository that is not a project of this workspace can be cloned into the lane, for example under `scratch/`: aw's guards and hooks do not cover it, and its own conventions apply.
- `bin/aw note "<text>"` records something to do before the work is done, such as a temporary change to undo. Notes outlive your memory: a session that starts in the lane is told them, and `bin/aw finish` warns while one is open. `bin/aw note --done <n>` closes one.
- `bin/aw lanes` lists the lanes, `bin/aw recap` shows each in full, and `bin/aw whoami` shows this session. They only read.

## Finishing

- When you stop, or hand the work off for review with merge requests still open, run `bin/aw finish --summary "<what was done, and what to check>"`. It records the exact head of every repository and the handoff note, gives back the lane's seats, and releases the lane, so that the next session can pick the work up.
- It refuses while a repository has uncommitted work or is off the lane's branch, and lists every problem. Fix them all, then run it again.
- `bin/aw detach` releases the lane without a handoff.

## Starting over

- `bin/aw backup` saves the lane's branch before you rewrite its history; `bin/aw backup --restore <label>` moves it back.
- `bin/aw reset-branch [project…]` starts the lane's branches over from their base, archiving what they had first.
- If aw says the lane has moved on to other work since this session attached, go back to the owner checkout and run `bin/aw attach "<what you are working on>"` again.
