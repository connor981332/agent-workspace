package app

import (
	"context"
	"database/sql"
	"fmt"
	"os"

	"github.com/connor981332/agent-workspace/internal/harness"
	"github.com/connor981332/agent-workspace/internal/policy"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
)

// CheckArchiveGuards enforces team denies even without harness hooks. An ask requires the exact
// hook offer on execution; the cooperative harness is responsible for human approval before then.
func (w *App) CheckArchiveGuards(ctx context.Context, a state.FileArchive, to, command string, args []string) error {
	paths, err := state.FileArchiveTargets(a, to)
	if err != nil {
		return err
	}
	return w.CheckGuardedWrites(ctx, paths, command, args)
}

// CheckGuardedWrites applies team path guards and the secrets safeguard to the files a built-in
// command writes or removes, for an agent caller, as the hook does for a shell tool.
func (w *App) CheckGuardedWrites(ctx context.Context, paths []string, command string, args []string) error {
	ids, _ := sessions.IssuedBy(os.Getenv)
	if len(ids) == 0 {
		return nil
	} // the person is the authority
	d := policy.GuardTargets(harness.ProtectionScope(w.Cfg, w.WS.Owner), paths)
	if d.Verdict == policy.Allow {
		return nil
	}
	if d.Verdict == policy.Deny {
		return &d.Problem
	}
	if len(ids) != 1 {
		return fmt.Errorf("team guard needs a human decision; run this command from the human's terminal")
	}
	offered := false
	err := w.Store.Write(ctx, func(tx *sql.Tx) error {
		offered = state.ConsumeGrantOffer(tx, ids[0].Harness+":"+ids[0].ID, append([]string{command}, args...))
		return nil
	})
	if err != nil {
		return err
	}
	if !offered {
		return &d.Problem
	}
	return nil
}
