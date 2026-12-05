package app

import (
	"os"

	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// OpenAuthority opens only local authority state, even with broken configuration. Reports neither
// migrate nor write; revocation may migrate to permit the way back out.
func OpenAuthority(write bool) (*App, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	ws, err := workspace.Find(cwd)
	if err != nil {
		return nil, err
	}
	dir, err := ws.StateDir()
	if err != nil {
		return nil, err
	}
	mode := state.ReadOnly
	if write {
		mode = state.ReadWrite
	}
	s, err := state.Open(dir, mode)
	if err != nil {
		return nil, err
	}
	return &App{WS: ws, Store: s}, nil
}
