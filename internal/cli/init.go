package cli

import (
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/launcher"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

func newInitCmd() *cobra.Command {
	var opts app.InitOptions
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Make the current directory a workspace, pinned to this aw",
		Long: `Make the current directory a workspace, pinned to this version of aw. It may be a Git repository, which
aw recommends, or a plain folder that holds your projects' repositories.

It writes workspace.toml (one project per Git repository found directly inside, or the repository
itself), .aw/version and .aw/lock (the pin and its checksums), bin/aw (the launcher), .aw/managed,
and the .gitignore entries. It refuses a directory that is already a workspace.

The checksums come from the release, or from $AW_MIRROR when it is set.`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return err
			}
			opts.Dir = dir
			opts.Version = frameworkVersion()
			opts.Mirror = launcher.Mirror(opts.Version)
			res, err := app.Init(opts)
			if err != nil {
				return err
			}
			out := ui.NewOut(cmd.OutOrStdout())
			if asJSON {
				return writeJSON(out, res)
			}
			out.Printf("Created the workspace %s (namespace %s), pinned to aw %s.\n", res.Owner, res.Namespace, res.Version)
			out.Printf("Projects: %s\n", strings.Join(res.Projects, ", "))
			out.Printf("Wrote: %s\n", strings.Join(res.Files, ", "))
			if len(res.Missing) > 0 {
				out.Printf("Warning: the release has no binary for %s, so bin/aw will refuse to run there.\n", strings.Join(res.Missing, ", "))
			}
			if !res.Git {
				out.Println("Note: this workspace is not a Git repository. " + workspace.PlainAdvice + " To make it one: " + workspace.MakeRepository)
				if ui.Agent() {
					out.Println("Tell the human this, and let them choose. Carry on either way.")
				}
			}
			next := "Next: bin/aw onboard sets this workspace up and designs its configuration."
			if res.Git {
				next += " Commit these files when you are ready; nothing waits for it."
			}
			out.Println(next)
			return nil
		}),
	}
	cmd.Flags().StringVar(&opts.Name, "name", "", "the workspace's display name (default: the directory's name)")
	cmd.Flags().StringVar(&opts.Namespace, "namespace", "", "the workspace's namespace (default: from the directory's name)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print what was written as JSON")
	return cmd
}
