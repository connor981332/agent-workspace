package lanes

import (
	"strings"
	"testing"
	"time"

	"github.com/connor981332/agent-workspace/internal/evidence"
	"github.com/connor981332/agent-workspace/internal/forge"
	"github.com/connor981332/agent-workspace/internal/state"
)

// A report uses only a recorded answer for exactly this head, says how old it is, and otherwise
// says the forge was not asked: it never proves merged from a stale head.
func TestCachedForgeProof(t *testing.T) {
	m := &Manager{}
	r := state.LaneRepo{Path: "/w/.worktrees/01", BaseRef: "refs/remotes/origin/main"}
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	merged := forgeAnswer{Kind: "github", Change: forge.Change{Availability: forge.Verified, State: "merged", IID: 7}, Checked: now.Add(-3 * time.Hour).Format(time.RFC3339)}
	open := forgeAnswer{Kind: "github", Change: forge.Change{Availability: forge.Verified, State: "opened", IID: 8}, Checked: now.Add(-49 * time.Hour).Format(time.RFC3339)}
	cache := map[string]forgeAnswer{forgeKey(r, "aaa"): merged, forgeKey(r, "bbb"): open}

	ev := evidence.Repo{Head: "aaa", Reason: "not proven merged"}
	m.cachedForgeProof(r, &ev, cache, now)
	if ev.Proof != evidence.Forge || ev.Reason != "" || ev.NeedsForge {
		t.Errorf("a recorded merge for this head: %+v", ev)
	}
	ev = evidence.Repo{Head: "bbb", Reason: "not proven merged"}
	m.cachedForgeProof(r, &ev, cache, now)
	if ev.Proof == evidence.Forge || !ev.NeedsForge || !strings.Contains(ev.Reason, "(github: change !8 was opened, asked 2 days ago)") {
		t.Errorf("a recorded open change: %+v", ev)
	}
	ev = evidence.Repo{Head: "ccc", Reason: "not proven merged"}
	m.cachedForgeProof(r, &ev, cache, now)
	if ev.Proof == evidence.Forge || !ev.NeedsForge || !strings.Contains(ev.Reason, "the forge was not asked") {
		t.Errorf("a head the forge was never asked about: %+v", ev)
	}
}
