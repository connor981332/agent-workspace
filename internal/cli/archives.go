package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/ui"
)

func newArchivesCmd() *cobra.Command {
	var asJSON, files bool
	var to string
	var restore, branch string
	cmd := &cobra.Command{
		Use:   "archives [--restore <name>[/<time>] [--branch b]]",
		Short: "List the work aw archived, and with --restore make a branch from it",
		Long: `List what aw discard, aw reset-branch and the orphan cleanup archived under
refs/aw/archive/<name>/<time>, newest first, with each repository's tip.

With --restore, make a branch at an archive's tips in every repository it holds: restored/<name>
unless --branch names another. <name> alone means its newest archive. A lane then starts from it
with aw new "<purpose>" --branch <branch>. Restoring is the human's.`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			m := w.Lanes()
			if files {
				if branch != "" {
					return &usageError{fmt.Errorf("--branch restores tips; file archives use --to")}
				}
				return fileArchivesCommand(cmd, w, restore, to, asJSON)
			}
			if to != "" {
				return &usageError{fmt.Errorf("--to requires --files --restore")}
			}
			out := ui.NewOut(cmd.OutOrStdout())
			if restore != "" {
				a, err := m.RestoreArchive(cmd.Context(), restore, branch)
				if err != nil {
					return err
				}
				if branch == "" {
					branch = "restored/" + a.Name
				}
				if asJSON {
					return writeJSON(out, archiveRestoreJSON{Restored: a, Branch: branch})
				}
				var repos []string
				for _, r := range a.Repos {
					repos = append(repos, r.Repo)
				}
				out.Printf("Restored %s as branch %s in %s.\nNext: aw new \"<purpose>\" --branch %s\n",
					ui.Clean(a.ID), ui.Clean(branch), ui.Clean(strings.Join(repos, ", ")), ui.Clean(branch))
				return nil
			}
			all, err := m.Archives(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(out, archivesJSON{Archives: all})
			}
			if len(all) == 0 {
				out.Println("Nothing is archived.")
				return nil
			}
			for _, a := range all {
				out.Println(ui.Clean(a.ID))
				for _, r := range a.Repos {
					head := r.Head
					if len(head) > 12 {
						head = head[:12]
					}
					out.Printf("   %s: %s %s\n", ui.Clean(r.Repo), head, ui.Clean(r.Subject))
				}
			}
			out.Println("\nTo pick one up again: aw archives --restore <name>, then aw new \"<purpose>\" --branch restored/<name>")
			return nil
		}),
	}
	cmd.Flags().BoolVar(&files, "files", false, "list or restore preserved ignored material (no automatic expiry)")
	cmd.Flags().StringVar(&to, "to", "", "recover file bytes under this directory after the original lane is gone")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	cmd.Flags().StringVar(&restore, "restore", "", "make a branch from this archive: <name> or <name>/<time>")
	cmd.Flags().StringVar(&branch, "branch", "", "the branch --restore makes (default restored/<name>)")
	return cmd
}

// archiveRestoreJSON is what aw archives restore --json prints.
type archiveRestoreJSON struct {
	Branch   string        `json:"branch"`
	Restored lanes.Archive `json:"restored"`
}

// archivesJSON is what aw archives --json prints.
type archivesJSON struct {
	Archives []lanes.Archive `json:"archives"`
}
