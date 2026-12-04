package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/ui"
)

func newPushCmd() *cobra.Command {
	var as, laneName, lease string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "push [--as <name>] [--force-with-lease[=<commit>]] [project…]",
		Short: "Push the lane's branch to origin, under the team's branch name if it differs",
		Long: `Push this lane's branch to origin and set its upstream. A lane keeps its own branch, aw/<lane>,
which aw tracks its work by; --as pushes it under the name your team's conventions want instead
(git push -u origin aw/<lane>:<name>), and aw remembers that name, so recap, finish and sweep find
the merge request, and the next aw push uses it again.

Without projects, it pushes every repository with commits of the lane's own, and every one pushed
before. Pushing follows the workspace's publication policy, like git push.

After a rebase or a rebuild, the remote branch's history is no longer the lane's, and a plain push is
refused. --force-with-lease replaces it, but only if it is still where this repository last fetched
or pushed it, so commits someone else pushed since are never lost; --force-with-lease=<commit> says
where it must be instead. With the git-safety safeguard on, the human approves it, as for git push
--force-with-lease.`,
		RunE: run(func(cmd *cobra.Command, args []string) error {
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			m := w.Lanes()
			var named []string
			if laneName != "" {
				named = []string{laneName}
			}
			l, err := laneArg(m, named)
			if err != nil {
				return err
			}
			if own := m.CallerLane(); own != 0 && own != l.Number {
				return fmt.Errorf("this runs in another lane, and a lane pushes only its own branch → run it from lane %s's root, or from the owner checkout", l.Name)
			}
			if !asJSON {
				app.ReportProgress(m, ui.NewOut(cmd.ErrOrStderr()), "aw: ")
			}
			results, err := m.Push(cmd.Context(), l, lanes.PushOptions{As: as, Lease: lease}, args)
			if err != nil {
				return err
			}
			failed := false
			for _, r := range results {
				failed = failed || r.Failed()
			}
			out := ui.NewOut(cmd.OutOrStdout())
			if asJSON {
				if err := writeJSON(out, pushJSON{Repos: results}); err != nil {
					return err
				}
			} else {
				for _, r := range results {
					line := r.Outcome
					if r.Repo != "" {
						line = fmt.Sprintf("%s: %s", ui.Clean(r.Repo), r.Outcome)
					}
					if r.Outcome == "pushed" {
						line += fmt.Sprintf(" %s to origin/%s", ui.Clean(r.Branch), ui.Clean(r.Remote))
					}
					if r.Detail != "" {
						line += " (" + ui.Clean(r.Detail) + ")"
					}
					out.Println(line)
				}
				if as != "" && !failed {
					out.Println("Push again with bin/aw push; plain git push refuses while the names differ.")
				}
			}
			if failed {
				return &silentError{errors.New("aw push could not push every repository")}
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&as, "as", "", "the branch name on origin, when it differs from the lane's")
	cmd.Flags().StringVar(&lease, "force-with-lease", "", "replace the remote branch's history, if it is still where it was last fetched or pushed (or at the commit given)")
	cmd.Flags().Lookup("force-with-lease").NoOptDefVal = lanes.LeaseLast
	cmd.Flags().StringVar(&laneName, "lane", "", "the lane (default: the one this runs in)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print what happened in each repository as JSON")
	return cmd
}

// pushJSON is what aw push --json prints.
type pushJSON struct {
	Repos []lanes.PushResult `json:"repos"`
}
