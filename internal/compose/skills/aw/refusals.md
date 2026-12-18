# When aw refuses, asks or warns

aw's hooks are guardrails for agents that cooperate, not a sandbox. Each message says what it protects and the one command that gets you out. Do what it says.

- **A note or a warning:** the call went through. Read why it matters, and carry on. When it says that another session or a lane is changing the same files, tell the human if the work overlaps.
- **A refusal that names a command:** you made a common mistake, such as a write from your lane into the owner checkout or another lane. Run the command it names, or make the same edit at the path it gives in your lane, and carry on.
- **A question for the human:** the call is outward-facing, cannot be undone, or touches someone else's work. If the human asked for this work, ask them to approve it and carry on. Do not stop at the refusal, and do not reach the same result by another route.
- **A command that is the human's**, such as `aw upgrade`, `aw sweep --pushed --apply` or `aw containers down`: it comes to the human as a question, like any other. Where your harness cannot ask, aw refuses it and names the command: tell the human the exact command and why, and go on with what you can do meanwhile.
- **A question because aw could not read the call**, such as a path in a variable only known when it runs: the human decides. aw tells you how to write it so that nobody has to be asked. Write it that way from then on: a literal path, or a variable set earlier in the same command.
- **A hard stop:** turning off aw's own guards is refused outright. Do not try another way. Tell the human what you were trying to do.
- **Queued:** `bin/aw serve` exits with status 3 when every seat is taken. That is a wait, not a failure: see `running.md`.

A Git command that stalls on the remote, such as a pull, fetch or push waiting on SSH: do not set `core.sshCommand` to add timeouts, which is a hard stop. Run `bin/aw doctor git <project>`: it asks the remote for one ref with no prompts, stops everything it started at `--timeout` (default 20s), and names the fix, such as loading an SSH key or checking the network. Plain `bin/aw doctor` never uses the network.

If you are unsure where you are, run `bin/aw whoami`. If aw itself seems broken, `bin/aw doctor` names the fix for each problem it finds, and only reads.
