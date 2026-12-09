# Publishing

- Commit on a branch of the lane's, in the project's worktree inside the lane. Do not commit to the default branch.
- `bin/aw push` pushes every branch of the lane's that has commits to origin, and sets its upstream. `bin/aw push --as <name>` pushes the checked-out one under the branch name the team's conventions want, and aw remembers that name. Plain `git push -u origin HEAD` from the project's worktree also works.
- Open the merge request with the forge's own tool, from the project's worktree: `gh pr create` or `glab mr create`. To comment on or merge the lane's own merge request, name no number (`gh pr merge`, `glab mr merge`), so that it means the checked-out branch.
- After a rebase, a plain push is refused, because the remote branch's history is no longer the lane's. Run `bin/aw backup` before rewriting history, then `bin/aw push --force-with-lease`, which replaces the remote branch only if nobody else pushed to it since.
- `bin/aw changeset` opens the lane's linked merge requests in merge order, one for each branch.
- When the workspace turns on the publication safeguard, pushing and merge requests need the human's approval, unless the workspace pre-authorizes them. Approval is asked for in the harness: see `refusals.md`.
- Hand the work off with `bin/aw finish` once it is pushed (see `lanes.md`).
