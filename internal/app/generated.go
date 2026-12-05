package app

import (
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/evidence"
)

// ProposeGenerated validates and drafts a generated-path declaration with the matching sweep uses,
// so a declaration the command accepts is one merge evidence honours.
func ProposeGenerated(c *config.Config, team []byte, project string, paths []string) (config.GeneratedChange, error) {
	return config.ProposeGenerated(c, team, project, paths, evidence.Declared)
}
