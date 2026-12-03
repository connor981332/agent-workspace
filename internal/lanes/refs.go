package lanes

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"time"

	"github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/state"
)

const refTokenLife = 15 * time.Minute

// authorizeRefs lets this command's own Git operations change refs from inside a lane, past the
// reference-transaction hook: recycling a lane creates its next branch from within it. The token is
// short-lived and recorded in state (S3), and only the Git commands run with the context it returns
// carry it, not the commands an agent runs. The Manager issues one token and reuses it.
func (m *Manager) authorizeRefs(ctx context.Context) (context.Context, error) {
	m.refMu.Lock()
	defer m.refMu.Unlock()
	if m.refToken != "" {
		return run.WithEnv(ctx, "AW_REF_TOKEN="+m.refToken), nil
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ctx, err
	}
	token := hex.EncodeToString(b)
	if err := m.Store.Write(ctx, func(tx *sql.Tx) error {
		return state.IssueRefToken(tx, token, time.Now().Add(refTokenLife))
	}); err != nil {
		return ctx, err
	}
	m.refToken = token
	return run.WithEnv(ctx, "AW_REF_TOKEN="+token), nil
}
