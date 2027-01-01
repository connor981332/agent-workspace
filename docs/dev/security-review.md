# Security review of the guards and the launcher

The guards stop mistakes by cooperative agents. They are not a sandbox ([safety.md](../safety.md)), and the reviews here hold them to that. There have been two: the implementer's own pass, and a later independent review of the changes since 0.9.0. Neither is a third-party security audit or a certification.

## Independent review, December 2026

The reviewer was an AI agent (Claude Opus 5.6) in a session of its own, with no part in implementing the changes. "Independent" means that and no more: it was not a person or an outside firm.

**What it covered.** The changes from v0.9.0 to commit `f81d66785a6846385db600013b912c04bfef8253`, comparing the documented guarantees with how sessions, approvals, the launcher and cleanup behave. On Linux, it ran lint, the architecture and acceptance coverage checks, the Go tests, targeted race tests and the acceptance suite, and upgraded a disposable workspace.

**What it did not cover.** Code unchanged since 0.9.0 was not reviewed again. It did not run the real-Docker suite, benchmarks, anything on macOS, live harness sessions or a release build. Changes after that commit, including corrections to what it found, are outside it.

It found defects in the code, the release configuration and the documentation, which are handled in separate changes. A pass here is not evidence for a later commit: a release needs its own checks.

## The implementer's pass, November 2026

Done by reading the code and sending about seventy attempted bypasses through the real hook. The three sections below are its results.

## Found and fixed

| Finding | Fix | Scenario |
|---|---|---|
| An option's value before a subcommand was read as the subcommand, so `docker compose -p x down`, `docker --context x stop` and `gh --repo a/b pr merge` passed. | The guard knows which options take a value. | `policy/options-before-subcommand` |
| A command whose name is computed, such as `$(echo aw) discard one`, was allowed. | aw asks the human. | `policy/unreadable-goes-to-the-human` |
| A file-changing command given a value known only at run time, such as `rm -rf "$OLDPWD"`, was allowed in a lane. | aw asks the human. | `policy/unreadable-goes-to-the-human` |
| A script fed to a shell on standard input, such as `curl … \| sh`, was allowed. | aw asks the human. | `policy/unreadable-goes-to-the-human` |
| With `cosign` installed, a failed download of a release's signature was treated as an unsigned release, and verification was skipped. | Only a real 404 counts as unsigned. | `launcher/verifies-signature` |

## Accepted, and documented

- Code an interpreter runs (`python3 -c`, `node -e`) is not read, so its effects are not guarded. Reading it would need a sandbox.
- HTTP clients, such as `curl -X POST` to a forge's API, are not recognized as publication.
- An agent runs as the user, so it can write to `~/.cache/agent-workspace` and replace a cached binary. The launcher verifies a binary only when it downloads it, to stay off the hot path.
- `AW_TOOL_PATH` runs another binary. It is for developing `aw`, and a harness's hooks do not inherit a value an agent sets in a shell command.
- The Git hooks dispatcher does not run `aw` in the owner checkout, on purpose: plain Git must work there even if `aw` cannot.

## What was checked and held

Paths through `cd`, `pushd`, symlinks and `git -C` / `--git-dir`; `env`, `command`, `nohup`, `sudo` wrappers; force pushes and ref deletions; `git config` and `-c core.hooksPath`; process killing; secret files and environment dumps; `aw` reached by another path; agents granting pairing or delegation; a tampered delegation record; the launcher's checksum, exact-version and `.aw/lock` parsing.
