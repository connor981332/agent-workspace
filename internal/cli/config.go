package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// loadConfig finds the workspace from the working directory and returns its configuration. It
// uses the compiled cache when it is fresh and otherwise reads the layers, but never writes: the
// commands that use it are read-only.
func loadConfig() (*workspace.Workspace, *config.Config, error) {
	a, err := app.Open(context.Background(), app.Options{Mode: app.ConfigOnly, Version: frameworkVersion(), Lenient: true})
	if err != nil {
		return nil, nil, err
	}
	return a.WS, a.Cfg, a.Broken
}

// loadProposedConfig is loadConfig for the commands that show the configuration. In a lane whose
// workspace.toml differs from the owner checkout's, it reads the lane's, the change the lane
// proposes, as aw config validate checks it, and says so on errOut.
func loadProposedConfig(errOut *ui.Out) (*workspace.Workspace, *config.Config, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, err
	}
	ws, err := workspace.Find(cwd)
	if err != nil {
		return nil, nil, err
	}
	if dir := ws.ConfigDir(); dir != ws.Owner {
		lane, lerr := os.ReadFile(filepath.Join(dir, config.TeamFile))
		owner, oerr := os.ReadFile(filepath.Join(ws.Owner, config.TeamFile))
		if lerr == nil && (oerr != nil || string(lane) != string(owner)) {
			c, err := config.Load(dir)
			if err == nil {
				errOut.Println("aw: this is the lane's workspace.toml, the change it proposes; the owner checkout's configures lanes until it is merged")
			}
			return ws, c, err
		}
	}
	return loadConfig()
}

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Read and check the workspace configuration",
		Long: `Read and check the workspace configuration.

The configuration has three layers: framework defaults, the team layer (workspace.toml) and the
individual layer (~/.config/agent-workspace/<namespace>.toml). Keys are dotted paths, such as
lanes.max or projects.web.runner. aw config reference lists every key with its meaning.`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error { return cmd.Help() }),
	}
	cmd.AddCommand(newConfigGetCmd(), newConfigExplainCmd(), newConfigReferenceCmd(), newConfigValidateCmd(), newConfigGeneratedCmd())
	return cmd
}

func newConfigGetCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "get <key>",
		Short: "Print the effective value of a key",
		Args:  cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			path, err := config.ParsePath(args[0])
			if err != nil {
				return fmt.Errorf("%q is not a key: %v → write a dotted key, such as lanes.max", args[0], err)
			}
			_, c, err := loadProposedConfig(ui.NewOut(cmd.ErrOrStderr()))
			if err != nil {
				return err
			}
			if err := unknownName(c, path); err != nil {
				return err
			}
			v, ok := c.Get(path)
			if !ok {
				if _, known := c.Explain(path); known {
					return fmt.Errorf("%s is not set → aw config reference %s gives its meaning", path, path[0])
				}
				return unknownKey(path)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, configGetJSON{Key: path.String(), Value: v})
			}
			return printValue(ui.NewOut(out), path, v)
		}),
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the key and its value as JSON")
	return cmd
}

func newConfigReferenceCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "reference [table]",
		Short: "Print every configuration key with its type, default and meaning",
		Long: `Print the configuration reference: every key, with its type, default and meaning, as Markdown.
Name a table, such as projects or lanes, for that table alone. It needs no workspace, so it works
before a key is configured.`,
		Args: cobra.MaximumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				_, err := io.WriteString(cmd.OutOrStdout(), config.Reference())
				return err
			}
			text, tables := config.ReferenceTable(args[0])
			if tables != nil {
				return problem.Errorf("%s is not a configuration table", args[0]).WithFix("name one of " + strings.Join(tables, ", "))
			}
			_, err := io.WriteString(cmd.OutOrStdout(), text)
			return err
		}),
	}
}

func unknownKey(p config.Path) error {
	if keys := config.KeysEnding(p); len(keys) > 0 && len(keys) <= 5 {
		return fmt.Errorf("%s is not a configuration key on its own → did you mean %s? A <name> is the name of a project, server or other entry", p, strings.Join(keys, " or "))
	}
	return fmt.Errorf("%s is not a configuration key → aw config reference %s lists the keys", p, p[0])
}

// unknownName explains a key that names a project, resource, command or data entry that does not
// exist, listing the ones that do.
func unknownName(c *config.Config, p config.Path) error {
	if len(p) < 2 {
		return nil
	}
	var kind string
	var known []string
	switch {
	case p[0] == "projects":
		kind, known = "project", keys(c.Projects)
	case p[0] == "resources":
		kind, known = "resource", keys(c.Resources)
	case p[0] == "commands":
		kind, known = "command", keys(c.Commands)
	case p[0] == "lanes" && p[1] == "data" && len(p) > 2:
		kind, known, p = "data entry", keys(c.Lanes.Data), p[1:]
	default:
		return nil
	}
	for _, k := range known {
		if k == p[1] {
			return nil
		}
	}
	list := "none are configured"
	if len(known) > 0 {
		list = "known: " + strings.Join(known, ", ")
	}
	return fmt.Errorf("there is no %s named %q → %s", kind, p[1], list)
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// printValue prints a string as it is (for scripts), any other leaf as TOML, and a table as TOML.
func printValue(w *ui.Out, p config.Path, v any) error {
	switch x := v.(type) {
	case string:
		_, err := w.Println(ui.Clean(x))
		return err
	case map[string]any:
		data, err := toml.Marshal(x)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	default:
		data, err := toml.Marshal(map[string]any{"v": v})
		if err != nil {
			return err
		}
		_, err = w.Println(strings.TrimSpace(strings.TrimPrefix(string(data), "v = ")))
		return err
	}
}

func newConfigExplainCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "explain <key>",
		Short: "Show a key's effective value and every layer that set it",
		Long: `Show a key's effective value and every layer that set it, with the file and line.

A table key explains every key under it. A setting refused because the team locked the key is
shown as refused, with the lock.`,
		Args: cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			path, err := config.ParsePath(args[0])
			if err != nil {
				return fmt.Errorf("%q is not a key: %v → write a dotted key, such as lanes.max", args[0], err)
			}
			_, c, err := loadProposedConfig(ui.NewOut(cmd.ErrOrStderr()))
			if err != nil {
				return err
			}
			if err := unknownName(c, path); err != nil {
				return err
			}
			provs, known := c.Explain(path)
			if !known {
				return unknownKey(path)
			}
			out := ui.NewOut(cmd.OutOrStdout())
			if asJSON {
				if provs == nil {
					provs = []*config.Provenance{}
				}
				return writeJSON(out, configExplainJSON{Key: path.String(), Keys: provs})
			}
			if len(provs) == 0 {
				_, err := out.Printf("%s is not set by any layer\n", path)
				return err
			}
			for i, pr := range provs {
				if i > 0 {
					out.Println()
				}
				out.Printf("%s = %s\n", pr.Key, tomlInline(pr.Value))
				for j := len(pr.Settings) - 1; j >= 0; j-- {
					s := pr.Settings[j]
					where := s.Pos.String()
					if s.Layer == config.LayerDefault {
						where = "built in"
					}
					status := s.Status
					if s.Lock != "" {
						status = fmt.Sprintf("refused: the team locks %q", s.Lock)
					}
					out.Printf("  %-10s  %-9s  %s  (%s)\n", s.Layer, tomlInline(s.Value), where, status)
				}
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the provenance as JSON")
	return cmd
}

func tomlInline(v any) string {
	if s, ok := v.(string); ok {
		return strconv.Quote(s)
	}
	data, err := toml.Marshal(map[string]any{"v": v})
	if err != nil {
		return fmt.Sprint(v)
	}
	s := strings.TrimSpace(strings.TrimPrefix(string(data), "v = "))
	if strings.HasPrefix(s, "[v]") || strings.Contains(s, "\n") {
		return "{…}"
	}
	return s
}

func newConfigValidateCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "validate [workspace.toml…]",
		Short: "Check the configuration, or the given team files, and report every problem",
		Long: `Check the configuration and report every problem, each with its file, line and fix.

With no arguments, it checks the workspace's layers. With files, it checks each as a team layer on
its own, which is how the examples in the repository are checked.`,
		RunE: run(func(cmd *cobra.Command, args []string) error {
			out := ui.NewOut(cmd.OutOrStdout())
			type result struct {
				File    string           `json:"file"`
				Valid   bool             `json:"valid"`
				Errors  []*config.Error  `json:"errors"`
				Refused []config.Refusal `json:"refused"`
			}
			var results []result
			check := func(file string, c *config.Config, err error) error {
				r := result{File: file, Valid: err == nil, Errors: []*config.Error{}, Refused: []config.Refusal{}}
				var cerrs config.Errors
				switch {
				case err == nil:
					r.Refused = append(r.Refused, c.Refused...)
				case errors.As(err, &cerrs):
					r.Errors = cerrs
				default:
					return err
				}
				results = append(results, r)
				return nil
			}
			if len(args) == 0 {
				cwd, err := os.Getwd()
				if err != nil {
					return err
				}
				ws, err := workspace.Find(cwd)
				if err != nil {
					return err
				}
				// In a lane, the lane's copy is the change being proposed, so it is the one checked.
				dir := ws.ConfigDir()
				c, err := config.Load(dir)
				if err := check(filepath.Join(dir, config.TeamFile), c, err); err != nil {
					return err
				}
				// Every choice of every option, so one nobody picks today does not rot.
				if err == nil {
					for _, p := range config.CheckEveryChoice(dir, c) {
						if err := check(fmt.Sprintf("%s, with option %s = %s", filepath.Join(dir, config.TeamFile), p.Option, p.Choice), nil, p.Err); err != nil {
							return err
						}
					}
				}
			}
			for _, f := range args {
				data, err := os.ReadFile(f)
				if err != nil {
					return fmt.Errorf("%s cannot be read: %v → check the path", f, err)
				}
				c, err := config.LoadBytes(f, data)
				if err := check(f, c, err); err != nil {
					return err
				}
				if err == nil {
					for _, p := range config.CheckEveryChoiceBytes(f, data, c) {
						if err := check(fmt.Sprintf("%s, with option %s = %s", f, p.Option, p.Choice), nil, p.Err); err != nil {
							return err
						}
					}
				}
			}

			invalid := 0
			for _, r := range results {
				if !r.Valid {
					invalid++
				}
			}
			if asJSON {
				// configValidateJSON is what aw config validate --json prints.
				type configValidateJSON struct {
					Results []result `json:"results"`
					Valid   bool     `json:"valid"`
				}
				if err := writeJSON(out, configValidateJSON{Valid: invalid == 0, Results: results}); err != nil {
					return err
				}
			} else {
				for _, r := range results {
					if r.Valid {
						out.Printf("%s: valid\n", r.File)
					} else if strings.Contains(r.File, ", with option ") {
						out.Printf("%s: invalid (a choice not in effect for you, which others may pick):\n", r.File)
					}
					for _, e := range r.Errors {
						out.Println(e.Error())
					}
					for _, ref := range r.Refused {
						out.Println("warning: " + ref.String())
					}
				}
			}
			if invalid > 0 {
				return &silentError{fmt.Errorf("%d of %d configurations are invalid", invalid, len(results))}
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the results as JSON")
	return cmd
}

// silentError is a failure whose details the command has already printed: Main exits 1 and adds
// only its one-line summary to standard error, and no JSON error object.
type silentError struct{ err error }

func (e *silentError) Error() string { return e.err.Error() }
func (e *silentError) Unwrap() error { return e.err }

// configGetJSON is what aw config get --json prints.
type configGetJSON struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

// configExplainJSON is what aw config explain --json prints.
type configExplainJSON struct {
	Key  string               `json:"key"`
	Keys []*config.Provenance `json:"keys"`
}
