# The onboarding prompt

Give this to an agent (Claude Code, Codex, OpenCode or another harness aw supports), started in the
directory that holds your project repositories:

```text
Set up Agent Workspace (aw) for the projects in this directory. Follow the guide at
https://raw.githubusercontent.com/connor981332/agent-workspace/master/docs/agent-setup.md and run
each command yourself. Ask me the questions that are mine, and stop with a proposal for me to review.
```

The agent installs aw, creates the workspace, sets it up and proposes a configuration, rehearsed so
that lanes do not collide. Your part is to answer its questions and the prompts your harness shows,
and to review the proposal. You copy nothing else. The guide it follows is
[agent-setup.md](agent-setup.md).

This file holds the prompt's canonical text. The README quotes it, and a test checks that the quote
matches; the website should quote it from here too.
