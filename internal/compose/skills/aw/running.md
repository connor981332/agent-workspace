# Running and serving

- `bin/aw run <project> <command>` runs a command in the lane's worktree of the project, with the lane's environment: `AW_LANE`, `AW_LANE_ROOT`, `AW_PROJECT_PATH`, `AW_HOSTNAME` and the project's env file. With no command it runs the project's own `run`, usually its tests. Prefer it to running a tool directly: it checks the project out and sets it up on first use, and runs in the project's container when it has one.
- `bin/aw <name>` runs a team command, declared under `[commands.<name>]` in `workspace.toml`, in the right project and holding the resources it needs. Use the team's command when one exists for the task.
- A setup step that failed, or a tool installed since: `bin/aw setup <lane>` reruns the lane's setup in the foreground. You may run it for your own lane.

## Servers and ports

- `bin/aw serve <resource>` takes a seat on a resource and starts the lane's servers on the lane's own ports, then prints where each one listens. The lane's hostname is in `AW_HOSTNAME`.
- Do not start a server yourself on a fixed port, or with a raw `docker compose up`: another lane may be using that port, or the container.
- When every seat is taken, `bin/aw serve` joins the queue, prints its place in line and exits with status 3. You are told on a later tool call when a seat is yours. `bin/aw serve <resource> --wait` waits in the foreground instead. Do not stop another lane's servers to make room.
- `bin/aw stop <resource>` gives the seat back, and `bin/aw queue` shows who holds and who waits for each resource.
- Starting, recreating and removing devcontainers is the human's: ask them to run `aw containers up`, with the reason.
