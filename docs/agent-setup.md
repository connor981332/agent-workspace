# Setting up Agent Workspace: a guide for the agent doing it

You are an agent, and the person you work with asked you to set up Agent Workspace (`aw`) for the
projects in a directory. This guide takes you from nothing installed to a configuration proposed for
their review. Run every command yourself. The person's part is to answer your questions and the
prompts their harness shows, and to review the result. Never ask them to copy a command into a
terminal, or paste its output back to you.

`aw` gives each piece of agent work a *lane*: a worktree of every project it touches, with its own
ports, databases and containers, so several agents can work side by side. Its hooks refuse the edits
and commands they can see would change another lane or, from a lane, the person's checkout, and send
some decisions to the person. They are guardrails for cooperative agents, not a sandbox. Guards for
destructive Git, publishing, secrets, processes and containers are off until the workspace turns them
on.

This guide is versioned with `aw`. It is for `aw` 0.9.0 and newer.

## Before you start

- **Where.** The directory the person named, which holds their project repositories, or is one. If
  they did not name one, ask. Work there: `cd` into it.
- **What you need.** Linux or macOS, Git 2.34 or newer, `curl` or `wget`, and `sha256sum` or
  `shasum`. Check with `git --version`. If something is missing, tell the person what and why, and
  stop.
- **When `aw` stops you.** Each refusal or question names its reason and the one way forward. Do what
  it says. A question is for the person: their harness shows it to them, and you carry on with the
  answer.

## 1. Install aw

```sh
curl -fsSL https://raw.githubusercontent.com/connor981332/agent-workspace/master/install.sh | sh
```

It installs `aw` to `~/.local/bin`, verifying its checksum, and ends by saying what to run next. If
it says to add `~/.local/bin` to `PATH`, run `~/.local/bin/aw` by its full path for the rest of this
guide, and tell the person they may want it on their `PATH`.

If `aw` is already installed, `aw version` shows which. Inside a workspace, the global `aw` runs the
version the workspace pins, so an older global one only matters for `aw init`: if it is older than
0.9.0, run the installer again.

- **The download or the checksum fails:** say so, with the message, and stop. Do not work around a
  checksum mismatch.

## 2. Create the workspace

```sh
aw init
```

It writes `workspace.toml` with one project per Git repository it finds directly inside (or the
directory itself, if it is a repository), the version pin, `bin/aw` and the `.gitignore` entries.
From here on, run `bin/aw`, the workspace's own launcher, rather than the global `aw`.

- **The directory is not a Git repository:** `aw init` says what that costs and that aw recommends
  one. Tell the person, in a sentence or two, and let them choose. It is not required: carry on
  either way, and run `git init` only if they say so.
- **It is already a workspace:** skip this step. If the person cloned it from their team, run
  `bin/aw setup` instead of step 3's onboarding, and you are done.
- **A project is missing:** ask the person for its repository, then
  `bin/aw add project <name> <url>`, which clones it.

## 3. Onboard

```sh
bin/aw onboard
```

Run by you, it sets the workspace up (it clones what is missing, installs the hooks and the
instructions agents get, and writes the person's individual configuration), reports what it finds
about the projects, and hands you the workspace-design task. It does not start another agent: you
are the agent. Your session becomes a *pair session*, working in the person's own checkout with
them.

Then follow what it printed: read the `aw-workspace-design` skill it names, and work through it. In
short, you will inspect the projects, ask the person the questions that are theirs, write the
configuration as a draft and validate it (`bin/aw config reference [table]` lists every key with its
meaning; `bin/aw config validate <draft>` checks it), and prove it with `bin/aw rehearse`, which
creates two lanes at once, checks that they do not collide, and removes them.

- **A setup step fails:** onboarding carries on, and its report says what failed and the fix. Fix
  it, skip it, or ask the person, as the skill says.
- **Your harness asks the person to trust the folder or its hooks:** that is theirs to answer. Claude
  Code applies aw's hooks to this session as soon as they are written. Codex and Grok ask once to
  trust them, and Codex loads them only when a session starts, so in Codex the rest of this guide
  runs without them: that is expected.
- **`aw` asks about a command:** the person answers in their harness's prompt. If your harness cannot
  ask, the refusal names the command: tell the person the command and why.

## 4. Ask about a terminal multiplexer

`aw` opens each lane's session in its own tab of a terminal multiplexer, and that is how you, or
another agent, can start work in lanes for the person. Without one, nobody can start a lane session
but the person, in a terminal of their own.

Check what is installed: `command -v tmux herdr hc`. (`hc` is Herdr Core: it counts as `"herdr"`.) Then ask the person:

- If one is installed, offer to use it. With their yes, set it in their individual configuration,
  `~/.config/agent-workspace/<namespace>.toml`, which onboarding wrote (`aw init` printed the
  namespace), under its `[user]` table:

  ```toml
  [user]
  multiplexer = "tmux"   # or "herdr"
  ```

- If none is installed, tell them what it enables, and offer to install tmux with their package
  manager. Install nothing without their yes. They can skip this, and set it up later.

Then `bin/aw config get user.multiplexer` shows what is set.

## 5. Hand off

Stop, and tell the person:

- what you set up, what you decided and why, and each finding from the design skill with what became
  of it;
- how to review the proposal: the changed files are in their checkout (`git status` shows them in a
  Git workspace), and `docs/workspace-design.md` records each decision;
- that `bin/aw doctor` checks the result at any time, and changes nothing;
- that lane work starts in a **new session**: `bin/aw new "<what to work on>"` from the workspace
  root starts one in its own lane, and any agent they start in the workspace can do the same.

Do not commit the proposal to the default branch yourself. If they want a branch and a merge
request, `bin/aw move-to-lane "<purpose>"` moves the work to a lane.
