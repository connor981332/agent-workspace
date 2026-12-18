# How aw treats agents

aw treats an agent as a capable colleague who cannot see everything, not as a hazard to contain.
When an agent does the wrong thing in a workspace, the cause is almost always something it could
not see: whose checkout this is, that another lane holds the server, that a path is the owner's
copy and not its own. It is rarely intent. So aw's first job is to tell agents what they cannot see,
and its second is to put the few decisions that really are the human's in front of the human,
where they already are.

This replaces an earlier stance that the conventions should be "enforced by the tool, not
requested in instruction files". Enforcement stays where it earns its cost. Everywhere else, the
instructions, notes and refusal messages are the mechanism. (Revised by the spec owner,
2026-12-06.)

## The tiers

Every guard decision is one of five tiers, named by who has to act (`AGENTS.md`, "How a protection
should behave").

| Tier | Who acts | What aw does |
|---|---|---|
| Silent | nobody | Nothing |
| Warn | nobody | Lets the call through, with a note saying what it touches and why that matters |
| Redirect | the agent | Refuses, naming the exact command that does what the agent meant |
| Guard | the human | Asks in the harness; the human approves in place and the agent carries on |
| Hard stop | nobody | Refuses |

### What earns each tier

A rule starts at silent. It moves up only for one of these reasons, and only as far as the reason
needs.

- **Warn: the agent would want to know.** The call is reversible and touches only the work in
  front of it, but something about it is easy to miss: it reads the owner's copy and not the
  lane's, another session is also editing this checkout, a project is not set up yet.
- **Redirect: there is one right way, and the agent can take it.** The call would break something
  aw keeps track of, and a single command does what the agent meant: `aw serve` for a server,
  the lane's copy of a file, `aw use` for a project not checked out. A redirect corrects *how* an
  agent does something. It never changes *where*, or *with whom*, the human set it to work.
- **Guard: the human should decide.** The call could not be taken back (a force push, dropping
  unmerged work), lands on someone else's work in progress (another lane, a shared container, the
  owner's processes), leaves the machine in the team's name (publishing), or reveals a secret.
- **Hard stop: turning the guards off.** Changing how Git runs hooks, or running a command
  somewhere the guards cannot see it. Nothing else is a hard stop.

Location is never a reason by itself. "This is the owner checkout" is not harm. "This would
overwrite the owner's uncommitted change" is.

**Uncertainty costs one tier.** When aw cannot read a call, such as a path computed at run time,
the call goes to the human, who can see it, instead of being refused. It is refused only where
the rule at stake is a hard stop, or the harness cannot ask. A question never hides a refusal: what aw
can read of the call is still checked. And because a question costs the human's attention, aw tells the
agent how to write the call so that it can be read, which is also the fix where the harness cannot ask.

**The team's rules are the team's.** Team guards, roles and the opt-in safeguards (`git-safety`,
`publication`, `secrets`, `processes`, `containers`) keep the tier the team gave them. This
document is about aw's own defaults.

## The human decides in place

When something needs the human, they answer through the harness's own prompt, in the session that
asked, and the agent goes on with the result in its context. aw never makes a person carry a
command from an agent to a terminal and its output back again. A refusal whose fix is "ask the
human to run this in their own terminal" is a bug, except in the cases below.

- **Every built-in harness asks, through its own prompt**. Claude
  Code and Grok take a hook's question. OpenCode's plugin asks through OpenCode's permission prompt.
  Codex cannot be asked by a hook, so for a shell command aw rewrites the call to `aw approve <code>`,
  which a rule aw writes (`.codex/rules/aw.rules`) makes Codex ask about; Codex's approval hook tells
  aw it asked, and only then does `aw approve` run the stored command in its original directory,
  once, for that session. An ordinary command approval gives the session no ongoing authority.
  Codex still applies its own sandbox policy.
- **Codex's waiting status follows its approval hook.** A rewrite alone can still be refused or
  run without prompting when the rule is missing. aw records the waiting status when Codex's
  `PermissionRequest` hook confirms the request, and clears it when the session continues or the
  turn ends. If `aw approve` reports that Codex did not ask, have the workspace owner refresh the
  rule and hooks with `aw setup`, then restart Codex in the trusted project and review and trust
  aw's hooks in `/hooks` before retrying the original command.
- **What still cannot be asked is refused, and the refusal says why.** A Codex file edit
  (`apply_patch`), a Codex older than 0.131.0 (which would run the original call instead of the
  rewrite), an OpenCode or a plugin without the permission prompt, and a declared harness refuse a
  guard-tier call, and name the single command the human runs. That relay stays only until each of
  them can ask.
- **An approval the person handed to their harness counts as theirs.** OpenCode's `--auto` and
  Codex's automatic reviewer answer these prompts for the person, without showing them. The person
  turned that on, so aw takes the harness's answer as theirs (decided by the owner, 2026-12-10).
- **An approved question is enough.** When the hook asked and the human approved, the command's own
  check for an agent session (owner-checkout.md) accepts it. The human is not asked twice.

## Bootstrap

Before a workspace has aw's hooks, nothing an owner-only command protects exists yet: no lanes, no
seats, no guards to turn off. So `aw init`, `aw setup`, `aw add` and `aw onboard` run for an agent
in a directory where no workspace is set up yet, or where this person has not run `aw setup` yet.
That is what lets a person hand the whole of onboarding to the agent they already use. That agent
installs aw, creates the workspace, reads the repositories and proposes the configuration, and it
diagnoses its own failures along the way.

- **`aw onboard` from an agent** runs setup, prints its report, and gives the calling agent the
  workspace-design skill. It does not start a second agent. The agent makes its proposal in place, in
  the owner checkout, rehearses it there, and the human reviews it with the agent. In a Git
  workspace, `aw move-to-lane` gives it a branch when they want one. (Decided by the spec owner,
  2026-12-08: the workspace's own files need no lane.)
- **A workspace that is not a Git repository** works, and aw says once, at `aw init` and at `aw
  onboard`, what that costs and that it recommends a repository. The human chooses, and can change
  their mind at any time: aw's state and lanes stay. What a lane changes beside the projects has no
  branch there, so aw counts it as the lane's work, and keeps the lane until it is copied out or deleted.
- **Nothing asks at a terminal.** Every question setup asks, such as whether to start containers,
  has a flag that answers it, and a non-interactive run that needs an answer stops and names that
  flag.
- **The session that ran setup** is a pair session: the human is there, setting the workspace up with
  it. Setup records it as one before it installs the hooks, because a harness may apply them to the
  running session. Claude Code does, within seconds; another may read its hooks only when a session
  starts. Either way the session missed the instructions a new one starts with, so when setup
  finishes it says so, and says that lane work starts in a new session. Only the first setup in a
  checkout does this; a later one grants nothing.
- **A mistake in the configuration** is the pair session's to fix: while `workspace.toml` is invalid, its
  file tools may still read and edit it and `.aw/`.

## The owner checkout

A session the human starts in their own checkout works there, with them: it is a pair session by
default. Lanes are for work that runs alongside the human. `aw new` starts a session in one, and an
agent working in the owner checkout may take one with `aw attach` when it judges that the work
should run apart. A team or person who wants every session in a lane sets
`owner_sessions = "lane"`. A session that started in a lane never becomes a pair session by losing it:
nobody set it to work in the owner checkout.

What aw adds in the owner checkout is information: a note when another session is also writing
there, and a note naming the lane when a file the agent is editing is also changed in one.

## Lanes follow the work

A lane is a place for work, not a single branch. An agent may split its task into several
branches in one lane, and the lane owns every branch it creates: aw hands off, reports and proves
merged all of them. Only a branch the lane did not create, another lane's or the owner's, is
refused, because that is someone else's work. (Decided by the spec owner, 2026-12-08.)

## Coordinating agents

A session in the owner checkout can be a foreman: it starts lanes with a brief, follows their
progress, winds finished ones down and moves work between them, without the human running each
step. Starting, parking and cleaning up lanes is silent for it. A lane session does its own work:
the same commands are a warning there, so it asks the human in the conversation, or goes ahead when
it judges that right. Taking another live session's work away stays with the human.
(Decided by the spec owner, 2026-12-08.)

- **Starting a session.** `aw new "<purpose>" --prompt "<instructions>"`, or `aw open <lane> --prompt` on
  existing work. From an agent's shell it opens in the background of the multiplexer, and with none it
  refuses and names the setting: a session nobody can see or answer is no use to the human.
- **Following it.** `aw --json` and `aw recap --json` say for each lane what it waits on the human for
  (`waiting_on_human`) and whether it was handed off with nothing changed since (`finished`).
- **Winding it down.** `aw park`, `aw sweep --apply` for what is proven merged, and `aw discard` for a lane
  no running session holds, which archives its branches. Discarding a held lane is a question, for a pair
  session too.
