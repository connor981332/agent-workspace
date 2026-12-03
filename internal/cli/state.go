package cli

import (
	"context"

	"github.com/connor981332/agent-workspace/internal/app"
)

// openForWrite opens the workspace for a state-changing command (app.Write).
func openForWrite() (*app.App, error) {
	return app.Open(context.Background(), app.Options{Mode: app.Write, Version: frameworkVersion()})
}
