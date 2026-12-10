package app

import (
	"context"
	"database/sql"
	"os"

	"github.com/connor981332/agent-workspace/internal/harness"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/runners"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
)

// Approve runs a call the human approved in Codex's prompt (internal/harness/approval.go), once,
// for the session that stored it, and returns the command's exit status. It closes the state before
// the command runs, which may run aw itself.
func (a *App) Approve(ctx context.Context, code string, stdio Stdio) (int, error) {
	if a.Store == nil {
		return 0, problem.New("this workspace has no state yet", "run aw setup")
	}
	ids, err := sessions.IssuedBy(os.Getenv)
	if err != nil {
		return 0, err
	}
	var call state.Approval
	var refused error
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		call, refused = state.TakeApproval(tx, code) // committed either way: a code is used once
		return nil
	}); err != nil {
		return 0, err
	}
	if refused != nil {
		return 0, refused
	}
	mine := false
	for _, id := range ids {
		mine = mine || id.Harness == call.Harness && id.ID == call.Session
	}
	if !mine {
		return 0, problem.New("this call was stored for another session, so aw does not run it here", "run the original command again from the session that wants it")
	}
	dir, err := a.WS.StateDir()
	if err != nil {
		return 0, err
	}
	harness.OfferGrants(dir, call.Harness+":"+call.Session, call.Command, call.Cwd)
	a.Store.Close()
	a.Store = nil
	return runners.RunHost(call.Cwd, nil, []string{"bash", "-lc", call.Command}, stdio)
}
