package cli

import (
	"encoding/json"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// version is the framework version. Release builds set it with
// -ldflags "-X github.com/connor981332/agent-workspace/internal/cli.version=v1.2.3".
var version string

// versionInfo is the --json output of aw version. Its field names are part of the interface.
type versionInfo struct {
	Version      string `json:"version"`
	ConfigSchema int    `json:"config_schema"`
	StateSchema  int    `json:"state_schema"`
}

func currentVersion() versionInfo {
	return versionInfo{Version: frameworkVersion(), ConfigSchema: config.SchemaVersion, StateSchema: state.SchemaVersion}
}

// FrameworkVersion is this binary's version, for the hot path, which does not use the command tree.
func FrameworkVersion() string { return frameworkVersion() }

// frameworkVersion is the version set at link time, else the module version recorded by
// go install, else "dev". It has no leading "v": 1.4.2, as .aw/version pins it.
func frameworkVersion() string {
	if version != "" {
		return strings.TrimPrefix(version, "v")
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return strings.TrimPrefix(info.Main.Version, "v")
	}
	return "dev"
}

func newVersionCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print the framework, configuration schema and state schema versions",
		Args:  cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			return printVersion(ui.NewOut(cmd.OutOrStdout()), asJSON)
		}),
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the versions as JSON")
	return cmd
}

// printVersion is the output of aw version, and of aw --version.
func printVersion(out *ui.Out, asJSON bool) error {
	v := currentVersion()
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	_, err := out.Printf("aw %s (config schema %d, state schema %d)\n",
		v.Version, v.ConfigSchema, v.StateSchema)
	return err
}
