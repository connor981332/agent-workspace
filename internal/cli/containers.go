package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/procs"
)

func newKeepCmd() *cobra.Command {
	return &cobra.Command{
		Use:    app.KeepCommand + " <spec>",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			var spec procs.KeepSpec
			if err := json.Unmarshal([]byte(args[0]), &spec); err != nil {
				return err
			}
			code, err := procs.Keep(spec, nil, os.Stdout, os.Stderr)
			if err != nil {
				return err
			}
			if code != 0 {
				return &exitStatus{code}
			}
			return nil
		}),
	}
}

func containerProjects(c *config.Config, args []string) ([]string, error) {
	if len(args) > 0 {
		return args, nil
	}
	var out []string
	for name, p := range c.Projects {
		if p.Runner == "devcontainer" {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	if len(out) == 0 {
		return nil, fmt.Errorf("no project runs in a devcontainer → set a project's runner = \"devcontainer\"")
	}
	return out, nil
}

// containersVerb is one of the human's container commands: up, recreate or down. Removal refuses
// while the container is in use; there is deliberately no override (R49).
func containersVerb(use, short string, remove, start bool) *cobra.Command {
	return &cobra.Command{
		Use:   use + " [project…]",
		Short: short,
		RunE: run(func(cmd *cobra.Command, args []string) error {
			if why := unguardedAgent(); why != "" && !(use == "up" && delegatedHere("containers", []string{"up"})) {
				return &commandError{fmt.Errorf("aw containers %s is only for the human, and this looks like an agent session (%s) → ask the human to run it in their own terminal", use, why)}
			}
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			projects, err := containerProjects(w.Cfg, args)
			if err != nil {
				return err
			}
			ctx, out := cmd.Context(), cmd.OutOrStdout()
			for _, project := range projects {
				d, err := w.Devcontainer(project)
				if err != nil {
					return err
				}
				if remove {
					id, err := d.Running(ctx)
					if err != nil {
						return err
					}
					stateDir, err := w.WS.StateDir()
					if err != nil {
						return err
					}
					used, err := app.InUse(ctx, w.Cfg, w.Store.DB(), d, id, stateDir, 0)
					if err != nil {
						return err
					}
					if len(used) > 0 {
						return fmt.Errorf("the %s container is in use, so aw will not remove it: %s → stop these first, then run this again", project, strings.Join(used, "; "))
					}
					if err := d.Remove(ctx); err != nil {
						return err
					}
				}
				if start {
					if _, err := d.Up(ctx, cmd.ErrOrStderr()); err != nil {
						return err
					}
					fmt.Fprintf(out, "The %s container is running.\n", project)
				} else {
					fmt.Fprintf(out, "The %s container is stopped and removed. Its volumes are kept.\n", project)
				}
			}
			return nil
		}),
	}
}

func newContainersCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "containers", Short: "Start, recreate or remove the projects' devcontainers (the human's commands)"}
	claim := &cobra.Command{
		Use:   "claim <project>",
		Short: "Remove the project's container if it is left over from a moved checkout. For initializeCommand",
		Long: `Remove a container left over from a moved checkout, or refuse if that other checkout is live and
running, and write the project's Compose fragment. Each project's devcontainer.json runs this as its
initializeCommand, so that VS Code and aw treat a moved checkout the same way.`,
		Args: cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			ws, c, err := loadConfig()
			if err != nil {
				return err
			}
			d, err := app.DevcontainerIn(ws, c, args[0])
			if err != nil {
				return err
			}
			return d.Claim(cmd.Context(), cmd.ErrOrStderr())
		}),
	}
	cmd.AddCommand(claim,
		containersVerb("up", "Start the projects' containers, and run nothing in them", false, true),
		containersVerb("recreate", "Replace the projects' containers, refusing while one is in use", true, true),
		containersVerb("down", "Stop and remove the projects' containers, refusing while one is in use", true, false))
	return cmd
}
