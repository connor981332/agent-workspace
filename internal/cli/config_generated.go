package cli

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/shell"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
)

func newConfigGeneratedCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "generated",
		Short: "Propose or apply generated-path declarations",
		Args:  cobra.NoArgs,
		RunE:  run(func(cmd *cobra.Command, _ []string) error { return cmd.Help() }),
	}
	cmd.AddCommand(newConfigGeneratedAddCmd())
	return cmd
}

type generatedJSON struct {
	File     string            `json:"file"`
	Key      string            `json:"key"`
	Added    []string          `json:"added"`
	Covered  map[string]string `json:"covered"`
	Diff     string            `json:"diff"`
	Applied  bool              `json:"applied"`
	Warnings []string          `json:"warnings"`
	Apply    string            `json:"apply,omitempty"`
	Next     string            `json:"next"`
}

func newConfigGeneratedAddCmd() *cobra.Command {
	var apply, asJSON, wsList bool
	cmd := &cobra.Command{
		Use:   "add (<project> | --workspace) <path>…",
		Short: "Declare ignored build output generated, so it no longer keeps lanes",
		Long: `Declare ignored paths that builds create as generated, so that aw sweep no longer keeps a lane
for them. Paths are relative to the project (or, with --workspace, to the workspace repository),
and match as generated already does: a directory covers what it holds, and a name without a
slash, such as *.log, matches at any depth.

Without --apply it prints the minimal change to workspace.toml and changes nothing; anyone may
ask for that. With --apply it edits workspace.toml, keeping comments and every other setting: in
a lane, the lane's own copy, which its merge request reviews; in the owner checkout, only for the
human or a pair session, whose review is the safeguard. A housekeeping grant does not cover
--apply: a one-off cleanup is not approval of a standing policy. To clear what is there now, use
aw sweep --clean-ignored <lane>, which archives it first.`,
		Args: cobra.MinimumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			project, paths := "", args
			if !wsList {
				if len(args) < 2 {
					return &usageError{fmt.Errorf("name a project and at least one path, or use --workspace for the workspace repository")}
				}
				project, paths = args[0], args[1:]
			}
			mode := app.Read
			if apply {
				mode = app.Write
			}
			w, err := app.Open(cmd.Context(), app.Options{Mode: mode, Version: frameworkVersion()})
			if err != nil {
				return err
			}
			defer w.Close()
			dir, err := generatedTarget(w, apply)
			if err != nil {
				return err
			}
			file := filepath.Join(dir, config.TeamFile)
			team, err := os.ReadFile(file)
			if err != nil {
				return problem.Errorf("reading %s: %w", file, err).WithFix("run this in the workspace, or in a lane that has its own workspace.toml")
			}
			current, err := config.Load(dir)
			if err != nil {
				return problem.Errorf("the configuration has problems: %w", err).WithFix("aw config validate lists them; fix those first")
			}
			g, err := app.ProposeGenerated(current, team, project, paths)
			if err != nil {
				return err
			}
			if _, err := config.LoadBytes(file, g.After); err != nil {
				return problem.Errorf("the change would not validate: %w", err).WithFix("nothing was written; aw config validate shows the file's problems")
			}
			res := generatedJSON{File: file, Key: g.Key, Added: g.Added, Covered: g.Covered, Diff: lineDiff(config.TeamFile, g.Before, g.After), Warnings: []string{}}
			if res.Added == nil {
				res.Added = []string{}
			}
			res.Warnings = append(res.Warnings, layerWarnings(file, team, current, project, g.Key)...)
			res.Apply = generatedCommand(project, paths) + " --apply"
			switch {
			case !g.Changed():
				res.Apply, res.Next = "", "nothing to change: every path is already declared"
			case !apply:
				res.Next = "review the diff; " + res.Apply + " writes it"
				if agentContext() != "" && dir == w.WS.Owner && !pairHere(w) {
					res.Next = "show the human this diff; the human applies it, or makes this a pair session"
				}
			default:
				if err := w.CheckGuardedWrites(cmd.Context(), []string{file}, "config", os.Args[2:]); err != nil {
					return err
				}
				if err := replaceUnchanged(file, team, g.After); err != nil {
					return err
				}
				res.Applied, res.Apply = true, ""
				res.Next = "review git diff workspace.toml, and commit it"
				if dir != w.WS.Owner {
					res.Next = "commit workspace.toml in this lane; sweep uses it once the lane is merged"
				}
			}
			out := ui.NewOut(cmd.OutOrStdout())
			if asJSON {
				return writeJSON(out, res)
			}
			for _, k := range slices.Sorted(maps.Keys(g.Covered)) {
				out.Printf("%s is already covered by %q.\n", ui.Clean(k), ui.Clean(g.Covered[k]))
			}
			if res.Diff != "" {
				out.Printf("%s", res.Diff)
			}
			for _, warn := range res.Warnings {
				out.Printf("Note: %s\n", warn)
			}
			if g.Changed() && !apply {
				out.Println("Proposal only; workspace.toml is unchanged.")
			}
			if res.Applied {
				out.Printf("Wrote %s.\n", file)
			}
			out.Printf("Next: %s\n", res.Next)
			return nil
		}),
	}
	cmd.Flags().BoolVar(&wsList, "workspace", false, "declare paths in the workspace repository itself ([workspace] generated)")
	cmd.Flags().BoolVar(&apply, "apply", false, "write the change to workspace.toml (the human, a pair session, or a lane's own copy)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the change as JSON")
	return cmd
}

// generatedTarget picks the workspace.toml to change by who is asking, never by the directory an
// agent happens to be in: a lane session's own lane, a pair session's owner checkout. The human
// chooses by where they run it. Anyone may see a proposal; applying for an unattached session is
// refused with its exits, as the hook does.
func generatedTarget(w *app.App, apply bool) (string, error) {
	if agentContext() == "" {
		return w.WS.ConfigDir(), nil
	}
	if rec, ok := callerRecord(w); ok && rec.Lane > 0 {
		root := w.Lanes().Root(rec.Lane)
		if _, err := os.Stat(filepath.Join(root, config.TeamFile)); err != nil {
			return "", problem.Errorf("lane %02d has no workspace.toml of its own to propose a change in", rec.Lane).WithFix("show the human the change without --apply")
		}
		return root, nil
	}
	if pairHere(w) {
		return w.WS.Owner, nil
	}
	if !apply {
		return w.WS.ConfigDir(), nil
	}
	if unguardedAgent() == "" {
		return w.WS.Owner, nil // the hook asked the human, who approved it
	}
	fix := "run it without --apply to show the human the diff; the human can apply it, or make this a pair session"
	if ids, _ := sessions.IssuedBy(os.Getenv); len(ids) == 1 {
		fix += " with aw pair --session " + ids[0].Harness + ":" + ids[0].ID
	}
	return "", problem.New("aw config generated add --apply changes the team's workspace.toml, which needs the human's review; housekeeping does not cover it", fix).Protecting("the team's configuration")
}

func pairHere(w *app.App) bool {
	rec, ok := callerRecord(w)
	return ok && sessions.LivePair(rec, w.Cfg.User.PairByDefault())
}

func callerRecord(w *app.App) (rec state.Session, ok bool) {
	ids, err := sessions.IssuedBy(os.Getenv)
	if err != nil || len(ids) != 1 || w.Store == nil {
		return rec, false
	}
	rec, _, err = sessions.Lookup(w.Store.DB(), os.Getenv, ids[0].Harness, ids[0].ID)
	return rec, err == nil
}

// layerWarnings says when this developer's effective value does not come from the team file alone,
// so the change would not show for them until their own setting changes.
func layerWarnings(file string, team []byte, effective *config.Config, project, key string) []string {
	teamOnly, err := config.LoadBytes(file, team)
	if err != nil {
		return nil
	}
	get := func(c *config.Config) []string {
		if project == "" {
			return c.Workspace.Generated
		}
		if p := c.Projects[project]; p != nil {
			return p.Generated
		}
		return nil
	}
	if slices.Equal(get(teamOnly), get(effective)) {
		return nil
	}
	return []string{key + " is also set outside workspace.toml (aw config explain " + key + " shows where), so the team's change may not apply to you"}
}

func generatedCommand(project string, paths []string) string {
	words := []string{"aw", "config", "generated", "add"}
	if project == "" {
		words = append(words, "--workspace")
	} else {
		words = append(words, shell.Quote(project))
	}
	for _, p := range paths {
		words = append(words, shell.Quote(p))
	}
	return strings.Join(words, " ")
}

// lineDiff shows a one-place insertion as a unified hunk: the lines around it, and the new ones.
func lineDiff(name string, before, after []byte) string {
	if bytes.Equal(before, after) {
		return ""
	}
	a := strings.SplitAfter(string(before), "\n")
	b := strings.SplitAfter(string(after), "\n")
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	from := max(pre-2, 0)
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- a/%s\n+++ b/%s\n@@ -%d +%d @@\n", name, name, from+1, from+1)
	for _, l := range a[from:pre] {
		sb.WriteString(" " + strings.TrimSuffix(l, "\n") + "\n")
	}
	for _, l := range a[pre : len(a)-suf] {
		sb.WriteString("-" + strings.TrimSuffix(l, "\n") + "\n")
	}
	for _, l := range b[pre : len(b)-suf] {
		sb.WriteString("+" + strings.TrimSuffix(l, "\n") + "\n")
	}
	end := min(len(b)-suf+2, len(b))
	for _, l := range b[len(b)-suf : end] {
		if l != "" {
			sb.WriteString(" " + strings.TrimSuffix(l, "\n") + "\n")
		}
	}
	return sb.String()
}

// replaceUnchanged writes next over file only if it still holds before, through a synced
// temporary file and a rename, keeping its mode.
func replaceUnchanged(file string, before, next []byte) error {
	info, err := os.Stat(file)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(file), ".workspace.toml-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(next); err == nil {
		err = f.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	now, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(now, before) {
		return problem.New("workspace.toml changed while the change was prepared; nothing was written", "run the command again")
	}
	return os.Rename(tmp, file)
}
