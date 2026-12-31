# Data

- Each lane has its own data, such as its own databases, which the workspace's configuration sets up. Changing it affects no other lane.
- Data that aw's block in `AGENTS.md` says is set up on the first use of a project appears on the first `bin/aw run`, `bin/aw serve` or team command there. A snapshot leaves out data the lane has not used, and a restore needs the lane to have used what the snapshot holds. If setting it up failed, fix the cause and run `bin/aw setup <lane>`: nothing else tries again.
- `bin/aw snapshots` lists the workspace's named snapshots. `bin/aw restore <name>` replaces this lane's data with one, then runs each project's restore hook, which can migrate the data to the lane's code. It stops the lane's servers first and starts them again afterwards.
- `bin/aw snapshot <name>` saves this lane's data under a name every lane can restore, such as a state that takes long to reach.
- For fresh data, use what aw's block in `AGENTS.md` names for it, such as a snapshot or a team command; otherwise ask the human which snapshot to restore. Do not drop or recreate a database by hand: unless it is the lane's own, another lane or the human may be using it.
