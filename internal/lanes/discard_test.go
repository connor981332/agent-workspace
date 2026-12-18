package lanes

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A new lane can reuse both the slot and generation of a deleted lane while
// the old discard confirmation is open. Only its creation identity differs.
func TestDiscardValidatesAllocationBeforeRelease(t *testing.T) {
	m, _, req := pairingFixture(t)
	c, err := m.Claim(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(c.Root, "keep")
	if err := os.WriteFile(marker, []byte("new work"), 0600); err != nil {
		t.Fatal(err)
	}
	old := c.Lane
	old.Created = "2000-01-01T00:00:00Z"
	calls := 0
	stop := errors.New("test release failed")
	release := func() error { calls++; return stop }
	if _, err = m.Discard(t.Context(), old, time.Now(), true, release); err == nil || !strings.Contains(err.Error(), "lane changed") || calls != 0 {
		t.Fatalf("stale confirmation: err=%v, releases=%d", err, calls)
	}
	if _, err = m.Discard(t.Context(), c.Lane, time.Now(), true, release); !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("current confirmation: err=%v, releases=%d", err, calls)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "new work" {
		t.Fatalf("replacement work changed: %q, %v", got, err)
	}
}
