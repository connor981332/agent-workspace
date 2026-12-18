package cli

import (
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/doctor"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/ui"
)

func newDoctorCmd() *cobra.Command {
	var asJSON, timings, projects, prerequisites bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check the workspace and this machine, and name the fix for every problem",
		Long: `Check the workspace and this machine: the configuration, the pin and its checksums, the
launcher, the state, the .gitignore entries, Git and the tools bin/aw needs. It also dry-runs lane
creation in each project, and lists branches and worktrees that a failed lane left behind.

It only reads, so it is safe before setup and from any lane, and it never uses the network. It
exits 1 if any check fails. aw doctor git <project> checks a project's remote, within a time limit.`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			if projects {
				return doctorProjects(cmd, asJSON)
			}
			r := app.Doctor(cmd.Context(), cwd, frameworkVersion(), doctor.Options{Timings: timings, Prerequisites: prerequisites})
			out := ui.NewOut(cmd.OutOrStdout())
			if asJSON {
				if err := writeJSON(out, r); err != nil {
					return err
				}
			} else {
				color := ui.Color(os.Stdout) && cmd.OutOrStdout() == os.Stdout
				marks := map[string]string{doctor.OK: "✓", doctor.Info: "·", doctor.Warn: "!", doctor.Fail: "✗"}
				colors := map[string]string{doctor.OK: "32", doctor.Info: "2", doctor.Warn: "33", doctor.Fail: "31"}
				for _, c := range r.Checks {
					mark := marks[c.Status]
					if color {
						mark = "\x1b[" + colors[c.Status] + "m" + mark + "\x1b[0m"
					}
					line := fmt.Sprintf("%s %s: %s", mark, c.Name, problem.Problem{What: ui.Clean(c.Message), Fix: ui.Clean(c.Fix)}.Text())
					out.Println(line)
				}
				for _, p := range r.Timings {
					out.Printf("  timing  %-26s %8.3f ms\n", p.Name, float64(p.Duration)/float64(time.Millisecond))
				}
			}
			if !r.OK {
				return &silentError{fmt.Errorf("some checks failed")}
			}
			return nil
		}),
	}
	cmd.AddCommand(newDoctorGitCmd())
	cmd.Flags().BoolVar(&projects, "projects", false, "audit the projects for what would collide in lanes (it only reads files)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the checks as JSON")
	cmd.Flags().BoolVar(&timings, "timings", false, "also time each phase, to diagnose a slow workspace")
	cmd.Flags().BoolVar(&prerequisites, "prerequisites", false, "run the workspace's prerequisite checks again, instead of showing the last results")
	return cmd
}
