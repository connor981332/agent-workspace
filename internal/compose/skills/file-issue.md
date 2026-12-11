---
name: aw-file-issue
description: >
  Report a bug or request a feature in aw itself, as a GitHub issue on aw's repository. Triggers: a
  bug, crash, wrong result, refusal that protects nothing, or missing feature in aw; or the human or
  an agent asking to report something to aw's maintainers. Not for issues in a workspace's own
  projects, which follow that project's conventions, and not for security vulnerabilities, which go
  to the human as a private advisory.
---

# Reporting an issue to aw

aw tracks bugs and feature requests as GitHub issues, and an agent can file one on its own. An issue is public and goes to aw's maintainers, so the human approves the draft before it is created, and every outward step needs their yes.

1. Decide what to file, and whether it is aw's at all. A bug is aw doing something wrong: a crash, a wrong result, a refusal that protects nothing. A feature request names the problem to solve, not only the solution. Something wrong in a workspace's own project is that project's issue, under that project's conventions. A security vulnerability is never a public issue: tell the human, and they open a private advisory on GitHub, as CONTRIBUTING.md says.
2. Find the repository to file against. A workspace that carries aw's own source has a project for it in `workspace.toml`, such as `agent-workspace` pointing at the team's fork: file there. Otherwise file against aw's upstream, `connor981332/agent-workspace` on GitHub. When the choice is unclear, ask the human which repository they want.
3. Check the tool. `command -v gh` finds the GitHub CLI, the way to file. It is missing: ask the human, in place, to let you install it, naming the exact command for their platform (brew, apt, winget, or https://github.com/cli/cli), and install only if they agree. A GitHub MCP tool in the harness is an equal path. With neither, go to step 6. `gh` is present but `gh auth status` fails: ask the human to sign in with `gh auth login`, which is interactive and theirs; step 6 works meanwhile.
4. Check for a duplicate. `gh issue list --repo <repo> --search "<keywords>" --state all`. One that covers it and is still live: comment on it instead, saying what is new — the human approves the comment as they would the issue.
5. Draft it, and get the approval. A one-line title saying what is wrong or missing. The body: what happened and what you expected, or the problem to solve; exact steps to reproduce; what you tried; the environment, from `bin/aw version`, the OS, the harness, and the workspace facts that matter. Redact secrets, tokens and private content from anything you paste. Show the human the full title and body, and wait for their approval. With the publication safeguard on, aw asks again when you run `gh issue create`; that is expected, not a second mistake.
6. File it. Approved and gh available: `gh issue create --repo <repo> --title "<title>" --body-file <file>`, then report the issue URL it prints. No gh: build the pre-filled URL `https://github.com/<owner>/<repo>/issues/new?title=<url-encoded>&body=<url-encoded>` and hand it to the human to open. Either way, say plainly what was filed and where.