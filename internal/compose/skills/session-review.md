---
name: aw-session-review
description: >
  Audit the session just worked for usability problems: friction, confusion, wrong or missing
  instructions, bugs, and gaps in aw, the workspace's configuration, docs or process, or its
  projects, each reported to the human with an exit. Triggers: finishing or handing off a session,
  the human asking how the session went or what slowed it down, or an end-of-session review. Not
  for auditing a workspace's configuration as configuration, which aw-workspace-audit covers, and
  not for filing one issue at a time, which aw-file-issue covers.
---

# Reviewing the session

A session meets friction: a refusal that cost a round trip, a doc that was wrong, a step with no command, a question the human had to answer. This review gathers it before the session ends, so the friction gets an exit instead of dying in the transcript. Reason from the session itself, and keep it quick. You change nothing and file nothing until the human agrees.

1. Gather what the session met: commands that failed or were refused, and why. Questions you had to ask the human, and corrections they made. Docs you had to search, that were wrong, stale or missing — aw's docs and skills, the workspace's instructions, a project's docs. Steps you retried or worked around. Things that had no command at all. Where the session was slow for a reason the tool or the setup caused. Do not rerun the session to prove a point.
2. Sort each finding by where the problem lives: aw itself; the workspace's configuration, instructions, docs or process; one of the workspace's projects; the human's machine or the harness. Rank by what fixing it would gain: what blocked or nearly blocked the work first, then friction, then polish.
3. Report to the human, grouped by where the problem lives, each finding a line or two: what happened, what it cost, and the exit you recommend:
   - *Aw itself* — a bug, a missing feature, output that misleads, or aw's own docs: offer to file it with the issue skill (`aw-file-issue`), which covers duplicates, the draft's approval and the filing.
   - *The workspace* — configuration, team commands, resources, the instructions agents get, or the team's process: offer to record it in `docs/workspace-design.md` with its reason, which goes through review like any change there, or to hand it to the audit skill (`aw-workspace-audit`) for a full pass.
   - *A project of the workspace* — its docs, code or process: name the project and what you found. Whether to fix it is the human's call: now, in a lane of its own, or in that project's tracker under that project's conventions.
   - *The machine or the harness* — a missing tool, a sign-in, a setting: say what and why; the human decides.
4. Act on what they agree: file the aw findings through `aw-file-issue`, record the workspace findings where they say. Each outward step keeps the approval that skill asks for, or the human already gave.
5. If the human cannot answer, or the session is handing off: put the findings in the handoff summary (`bin/aw finish --summary`), so the next session and the human both see them, and file and record nothing.
6. If the session met no friction worth reporting, say so plainly. That is a good result.