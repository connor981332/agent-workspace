# Lanes

- `bin/aw attach "<purpose>"` claims a lane for this session, names it from the purpose, and prints its root. Attaching again for the same work gets the same lane back.
- Each repository in a lane is a worktree on a branch of the lane's, `aw/<lane>`. Make more with `git switch -c` when the work splits into several changes, and switch between or rename them freely: the lane owns every branch made in it, and aw hands off and checks all of them. A branch the lane did not make is someone else's, and aw refuses to move it. Do not make worktrees by hand. `bin/aw adopt <remote-branch>` continues an existing branch from origin, such as an open merge request, and `bin/aw push --as <name>` publishes under the name the team wants (see `publishing.md`).
- A lane checks a project out on first use. `bin/aw use <project>` checks one out on the lane's branch, with the projects it depends on; `bin/aw run` and `bin/aw serve` do it for you. `AGENTS.md` lists the workspace's projects.
- Paths that instructions name, such as a `scratch/` directory, mean the lane root's copy, not the owner checkout's. A repository that is not a project of this workspace can be cloned into the lane, for example under `scratch/`: aw's guards and hooks do not cover it, and its own conventions apply.
- `bin/aw note "<text>"` records something to do before the work is done, such as a temporary change to undo. Notes outlive your memory: a session that starts in the lane is told them, and `bin/aw finish` warns while one is open. `bin/aw note --done <n>` closes one.
- `bin/aw lanes` lists the lanes, `bin/aw recap` shows each in full, and `bin/aw whoami` shows this session. They only read.

## Coordinating other lanes

For a session in the owner checkout, when the human wants work done by other agents. A session in a lane does its own work, and aw reminds it of that.

- `bin/aw new "<purpose>" --prompt "<instructions>"` starts an agent in a new lane, in a background tab of the human's terminal multiplexer. `--prompt -` reads a long brief from standard input. The new agent knows nothing of this conversation: say what to do, what done means, and what to leave alone. Without a multiplexer aw refuses and names the setting: ask the human which one they use.
- `bin/aw --json` follows the lanes: `waiting_on_human` is what a lane needs the human for, so tell them; `finished` means it was handed off, and `bin/aw recap <lane>` has the handoff.
- `bin/aw open <lane> --prompt "<what to change>"` starts a fresh agent on finished or interrupted work.
- `bin/aw sweep --apply` cleans up lanes proven merged, `bin/aw park <lane>` shelves one, and `bin/aw discard <lane> --yes` abandons one, archiving its branches first. Taking a lane from a running session is the human's decision, and aw asks them.

## Finishing

- At the end of the session, review the friction it met with the session-review skill (`aw-session-review`); its findings can go in the handoff summary.
- When you stop, or hand the work off for review with merge requests still open, run `bin/aw finish --summary "<what was done, and what to check>"`. It records the exact head of every repository and the handoff note, gives back the lane's seats, and releases the lane, so that the next session can pick the work up.
- It refuses while a repository has uncommitted work or is on a branch that is not the lane's, and lists every problem. Fix them all, then run it again.
- `bin/aw detach` releases the lane without a handoff.

## Starting over

- `bin/aw backup` saves the lane's branches before you rewrite its history; `bin/aw backup --restore <label>` moves them back.
- `bin/aw reset-branch [project…]` starts the checked-out branches over from their base, archiving what they had first.
- If aw says the lane has moved on to other work since this session attached, go back to the owner checkout and run `bin/aw attach "<what you are working on>"` again.
