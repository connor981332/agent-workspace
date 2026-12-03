package app

import (
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/doctor"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// LaneChecks gives doctor its lane checks, from a Manager wired as every other is. It is
// doctor.Options.Lanes.
func LaneChecks(ws *workspace.Workspace, c *config.Config) doctor.LaneChecks {
	return For(ws, c).Lanes()
}
