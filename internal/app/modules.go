package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/connor981332/agent-workspace/internal/compose"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/modules"
	"github.com/connor981332/agent-workspace/internal/procs"
	"github.com/connor981332/agent-workspace/internal/runners"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// AfterModules finishes installing modules: the shared infrastructure's base Compose file, when a
// module provides services and the workspace has none yet, and the managed files from the
// configuration as the modules left it.
func AfterModules(ctx context.Context, ws *workspace.Workspace, c *config.Config) error {
	if services, _ := modules.Services(ws.Owner); len(services) > 0 {
		base := filepath.Join(ws.Owner, "infra", "compose.yaml")
		if _, err := os.Stat(base); err != nil {
			if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
				return err
			}
			infra := InfraOf(ws, c)
			if err := os.WriteFile(base, []byte(runners.BaseCompose(infra.Project, infra.Network)), 0o644); err != nil {
				return err
			}
		}
	}
	c, err := config.Load(ws.Owner)
	if err != nil {
		return err
	}
	if _, err := compose.Apply(ctx, ws.Owner, c.Workspace.Name, c.Workspace.Namespace); err != nil {
		return err
	}
	return nil
}

// Keep runs the keeper the hidden keep command starts, from its JSON spec, and returns the exit
// status of what it kept.
func Keep(spec string) (int, error) {
	var s procs.KeepSpec
	if err := json.Unmarshal([]byte(spec), &s); err != nil {
		return 0, err
	}
	return procs.Keep(s, nil, os.Stdout, os.Stderr)
}
