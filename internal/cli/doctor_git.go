package cli

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/doctor"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

func newDoctorGitCmd() *cobra.Command {
	var asJSON bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "git <project> [--timeout 20s]",
		Short: "Check that a project's Git remote answers, without prompts and within a time limit",
		Long: `Ask the project's origin for its HEAD with git ls-remote, and nothing else. It is the way to
check a stalled pull, fetch or push without starting another command that could wait forever.

Git runs with no terminal, so neither SSH nor a credential helper can ask for anything, and the
whole run, SSH and helpers included, is stopped at --timeout (default 20s, at most 5m). Without a
core.sshCommand, GIT_SSH or GIT_SSH_COMMAND of your own, SSH runs in batch mode with a connection
timeout. Passwords and tokens in the remote's address are hidden.

It is the only part of aw doctor that uses the network, and it runs only when asked. It exits 0
when the remote answered, and 1 when it did not, naming the fix.`,
		Args: cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			if timeout <= 0 || timeout > doctor.GitRemoteMaxTimeout {
				return &usageError{fmt.Errorf("--timeout must be more than 0 and at most %s, such as --timeout 30s", doctor.GitRemoteMaxTimeout)}
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			ws, err := workspace.Find(cwd)
			if err != nil {
				return err
			}
			c, err := config.Load(ws.ConfigDir())
			if err != nil {
				return err
			}
			p, ok := c.Projects[args[0]]
			if !ok {
				names := slices.Sorted(func(yield func(string) bool) {
					for n := range c.Projects {
						if !yield(n) {
							return
						}
					}
				})
				return &usageError{problem.Errorf("no project %s in this workspace", ui.Clean(args[0])).WithFix("name one of: " + strings.Join(names, ", "))}
			}
			// The remote is in the repository's shared configuration, so the owner checkout's copy
			// answers for every lane, including one that has not checked the project out yet.
			dir := filepath.Join(ws.Owner, p.Directory)
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
			defer stop()
			r := doctor.CheckGitRemote(ctx, args[0], dir, timeout)
			if asJSON {
				if err := writeJSON(cmd.OutOrStdout(), r); err != nil {
					return err
				}
			} else {
				out := ui.NewOut(cmd.OutOrStdout())
				mark := "✓"
				if !r.OK {
					mark = "✗"
				}
				out.Println(fmt.Sprintf("%s git %s: %s", mark, r.Project, problem.Problem{What: ui.Clean(r.Message), Fix: ui.Clean(r.Fix)}.Text()))
				for _, l := range strings.Split(r.Detail, "\n") {
					if l != "" {
						out.Println("  git: " + ui.Clean(l))
					}
				}
			}
			if !r.OK {
				return &silentError{fmt.Errorf("the remote did not answer")}
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	cmd.Flags().DurationVar(&timeout, "timeout", doctor.GitRemoteDefaultTimeout, "stop the whole check after this long")
	return cmd
}
