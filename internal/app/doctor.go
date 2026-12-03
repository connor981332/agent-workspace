package app

import (
	"context"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/doctor"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// Doctor checks the workspace that contains dir, for the binary of version, with the lane checks
// of a Manager wired as every other is. It reads no configuration of its own first, so that it
// reports what is broken rather than failing on it (principle 2).
func Doctor(ctx context.Context, dir, version string, o doctor.Options) *doctor.Report {
	o.Lanes = laneChecks
	return doctor.RunWith(ctx, dir, version, o)
}

func laneChecks(ws *workspace.Workspace, c *config.Config) doctor.LaneChecks {
	return For(ws, c).Lanes()
}
