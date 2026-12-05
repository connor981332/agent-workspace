package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/spf13/cobra"
)

func cleanIgnoredCommand(cmd *cobra.Command, w *app.App, lane, check, project string, paths []string, apply, asJSON bool) error {
	m := w.Lanes()
	app.ReportProgress(m, ui.NewOut(cmd.ErrOrStderr()), "aw: ")
	l, err := m.Resolve(lane)
	if err != nil {
		return err
	}
	var a state.FileArchive
	if apply {
		a, err = state.ReadFileArchive(filepath.Dir(w.Store.Path()), check)
		if err != nil {
			return problem.Errorf("reading cleanup manifest: %w", err).WithFix("aw sweep --clean-ignored " + lane)
		}
		if a.Lane != l.Number {
			return &usageError{fmt.Errorf("--check names a different lane; preview this lane again")}
		}
		if err = w.CheckArchiveGuards(cmd.Context(), a, "", "sweep", os.Args[2:]); err != nil {
			return err
		}
		a, err = m.ApplyIgnored(cmd.Context(), check, l.Number)
	} else {
		a, err = m.PreviewIgnored(cmd.Context(), l, project, paths)
	}
	if err != nil {
		fix := "aw sweep --clean-ignored " + lane
		if check != "" {
			fix = "inspect the cause, then " + a.Apply + " retries the same preserved operation"
		}
		return problem.Errorf("ignored cleanup: %w", err).WithFix(fix)
	}
	out := ui.NewOut(cmd.OutOrStdout())
	if asJSON {
		return writeJSON(out, a)
	}
	files, bytes := 0, int64(0)
	for _, e := range a.Entries {
		files += e.Files
		bytes += e.Bytes
		kind := "file"
		if len(e.Nodes) > 0 && os.FileMode(e.Nodes[0].Mode).IsDir() {
			kind = "directory"
		}
		if len(e.Nodes) > 0 && os.FileMode(e.Nodes[0].Mode)&os.ModeSymlink != 0 {
			kind = "symlink"
		}
		out.Printf("%s %s (%s): %d file%s, %d byte%s\n", ui.Clean(e.Project), ui.Clean(e.Display), kind, e.Files, ui.Plural(e.Files), e.Bytes, ui.Plural(int(e.Bytes)))
	}
	out.Printf("%d ignored path%s; %d file%s, %d byte%s.\n", len(a.Entries), ui.Plural(len(a.Entries)), files, ui.Plural(files), bytes, ui.Plural(int(bytes)))
	if apply {
		out.Printf("Archived; the bytes remain outside recyclable lanes, without automatic expiry.\nRestore: %s\nAfter lane reuse: %s --to <directory>\nNext: aw sweep %d\n", a.Restore, a.Restore, a.Lane)
	} else {
		out.Printf("Preview only; no files removed.\n")
		for _, b := range a.Blocked {
			out.Printf("Apply waits for: %s\n", ui.Clean(b))
		}
		out.Printf("Apply: %s\n", a.Apply)
	}
	return nil
}

func fileArchivesCommand(cmd *cobra.Command, w *app.App, restore, to string, asJSON bool) error {
	out := ui.NewOut(cmd.OutOrStdout())
	m := w.Lanes()
	app.ReportProgress(m, ui.NewOut(cmd.ErrOrStderr()), "aw: ")
	if restore != "" {
		a, err := state.ReadFileArchive(filepath.Dir(w.Store.Path()), restore)
		if err != nil {
			return problem.Errorf("reading file archive: %w", err).WithFix("aw archives --files")
		}
		if to != "" {
			to, err = filepath.Abs(to)
			if err != nil {
				return err
			}
		}
		if err = w.CheckArchiveGuards(cmd.Context(), a, to, "archives", os.Args[2:]); err != nil {
			return err
		}
		a, err = m.RestoreFiles(cmd.Context(), restore, to)
		if err != nil {
			return problem.Errorf("restoring files: %w", err).WithFix("the archive is retained; use aw archives --files --restore " + restore + " --to <empty-directory>")
		}
		if asJSON {
			return writeJSON(out, a)
		}
		out.Printf("Restored files from %s; the archive is retained.\nNext: inspect the restored files.\n", restore)
		return nil
	}
	if to != "" {
		return &usageError{fmt.Errorf("--to requires --restore <id>")}
	}
	all, err := m.FileArchives()
	if err != nil {
		return problem.Errorf("listing file archives: %w", err).WithFix("aw doctor checks local state; retain the file-archives directory")
	}
	if asJSON {
		return writeJSON(out, struct {
			Archives []state.FileArchive `json:"archives"`
		}{all})
	}
	if len(all) == 0 {
		out.Println("No ignored-file archives; aw sweep --clean-ignored <lane> previews blockers.")
		return nil
	}
	for _, a := range all {
		status := "preview or unfinished"
		if a.Complete {
			status = "archived"
		}
		out.Printf("%s lane %02d generation %d: %s\n", a.ID, a.Lane, a.Generation, status)
		if a.Complete {
			out.Printf("Restore: %s --to <directory>\n", a.Restore)
		} else {
			out.Printf("Retry: %s\n", a.Apply)
		}
	}
	return nil
}
