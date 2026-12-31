# Upgrading

A workspace pins one exact version of `aw` in `.aw/version`. Moving to another is a change like any
other, and goes through a merge request.

```sh
git checkout -b upgrade-aw
aw upgrade                 # to the latest; or: aw upgrade --to 0.5.0
```

`aw upgrade` shows the changelog, including anything breaking, rewrites `.aw/version` and `.aw/lock`,
migrates `workspace.toml` and shows the diff, regenerates managed files, and runs `aw doctor`. If the
new binary cannot be fetched and verified, the workspace stays where it was.

When the versions it skipped touch keys your workspace sets, or `aw doctor` has suggestions for the
configuration, `aw upgrade` says so. `aw audit` then walks through what is new with you, and
`aw changelog` lists it, by default since `[workspace] audited_with`.

Commit the result. Everyone else gets it with `git pull`: the next `bin/aw` fetches and verifies the
new version once. Running sessions and existing lanes move to it at their next tool call. The first
command of a new version backs up the state to `state.db.bak-<schema>` and migrates it.

`aw upgrade` only goes forward. A binary that finds state newer than it knows goes read-only and
protects every lane, so going back past a state change takes [a few more steps](#going-back).

## From 0.9 to 1.0

`aw changelog --since 0.9.0` lists everything. These need something from you, or behave differently:

| What | What to do |
|---|---|
| Servers without a `ready` command must listen on their port | See [below](#servers-that-do-not-listen-on-their-port). |
| `aw serve` in the owner checkout refuses when a server project's `install` stamp is missing or out of date | Run `bin/aw setup`, with `--containers` for a container install, then serve again. `aw run` works meanwhile. |
| `aw run` uses the `PATH` of the project's environment, and refuses a command found through a relative entry | Make the entry absolute, or run the executable by its path, such as `./node_modules/.bin/vite`. |
| Codex gets a new hook, `Stop` | Once the upgrade is in the checkout Codex runs in, restart Codex, and review and trust aw's hooks in `/hooks`. Until then a lane can keep showing as waiting on you after a turn ends. |
| `aw finish` keeps the lane's seats while another session holds the lane | Nothing: they go back when the last session leaves. `bin/aw stop <resource>` in the lane gives one back sooner. |
| `aw upgrade` adds the skills `aw-file-issue` and `aw-session-review` | Commit them with the rest. |
| The state moves from schema 17 to 19 | Nothing. aw 0.9 can only read it afterwards: see [Going back](#going-back). |

The configuration schema stays 1, and no key has to change. If only some lanes need a database,
`projects` in its `[lanes.data.<name>]` now defers it to their first use:
[the lifecycle specification](spec/lifecycle.md#data-that-only-some-projects-use) has the steps.

Lanes, uncommitted work, held seats and running servers carry over. If `git pull`, `fetch` or `push`
stalls on the way, `bin/aw doctor git <project>` checks the remote without prompting.

## Going back

Revert the upgrade's commit, or restore `.aw/version` and `.aw/lock` from Git if it is not committed.
If the two versions share a state schema (`aw version` shows it), that is all.

Otherwise the older `aw` reads the state and changes nothing: `bin/aw lanes` works, and claiming,
serving and finishing are refused. Usually the better exit is to go forward again, by restoring the
newer pin. To stay on the older version, put back the backup made before the upgrade. It forgets
everything recorded since then: lanes, handoffs, notes, seats and snapshots.

**First discard the lanes claimed since the upgrade.** The older `aw` does not know them, and 0.9
deletes a worktree it finds where it wants to create a lane, with any uncommitted work in it.

1. While the newer version is still pinned, commit and push the work in each lane claimed since the
   upgrade, end its session, and run `bin/aw discard <lane> --yes`, which archives its branches and
   drops its data. In the other lanes, stop the servers with `bin/aw stop <resource>` and end the
   sessions: a server left running keeps its port, and the restored state does not know it.
2. Revert the pin, as above.
3. In the state directory, `.git/aw`, or `.aw/state` if the workspace started outside Git, move the
   newer state aside rather than deleting it, and copy the backup into place. From 1.0 to 0.9:

   ```sh
   cd .git/aw
   mkdir state-19 && mv state.db* state-19/    # the state, its -wal and -shm files, and the backups
   cp state-19/state.db.bak-17 state.db
   ```

4. Run `bin/aw setup`, then `bin/aw doctor`. If "lane leftovers" names a worktree, save the work in it
   before anyone claims a lane.

Upgrading again later makes a new backup, in place of the old one of the same schema.

## Servers that do not listen on their port

Since 1.0, a server with no `ready` command counts as started once it accepts connections on its
seat's port, instead of once it has stayed up for 100 ms. A server that binds a different port,
never listens, or binds later than 2 minutes now fails to start. Give it a `ready` command that
checks what it does, or set `wait_for_port = false` to keep the old behavior: its start is then
reported as not verified.

## A managed file you edited

`aw` never overwrites a managed file that was edited by hand. It lists the file, and you choose, by
running `aw upgrade` again at the same version:

```sh
aw upgrade --to 0.5.0 --eject bin/aw    # keep your edit, and stop aw managing the file
aw upgrade --to 0.5.0 --take bin/aw     # replace it with the new version
```

A hand edit to the generated block in `AGENTS.md` is reported the same way: move the change to
`.aw/instructions.md`, delete the block, and run `aw setup`.

## Automatic merge requests

With Renovate, extend `github>connor981332/agent-workspace` in your configuration. A pin needs its
checksums and managed files regenerated as well, so the preset runs `bin/aw upgrade` through
`postUpgradeTasks`. Those run only on a **self-hosted** Renovate that allows that command. The hosted
Mend Renovate app cannot run them, so there it would bump `.aw/version` without `.aw/lock`, and
`bin/aw` would refuse the pin. Do not use the preset with the hosted app.
