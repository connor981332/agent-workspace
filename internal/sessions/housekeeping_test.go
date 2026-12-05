package sessions

import (
	"context"
	"database/sql"
	"github.com/connor981332/agent-workspace/internal/platform"
	"github.com/connor981332/agent-workspace/internal/state"
	"os"
	"testing"
	"time"
)

func TestHousekeepingIdentityLifetimeAndValidation(t *testing.T) {
	store, err := state.Open(t.TempDir(), state.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	start, err := platform.ProcessIdentity(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	rec := state.Session{Harness: "claude", HarnessSession: "one", State: state.SessionActive, Home: state.HomeUnattached, Started: state.Now(), PID: os.Getpid(), PIDStart: start}
	g, err := NewGrant("/workspace", rec, 0)
	if err != nil {
		t.Fatal(err)
	}
	save := func(v Grant) {
		t.Helper()
		if e := store.Write(context.Background(), func(tx *sql.Tx) error {
			if err := RevokeGrant(tx, rec); err != nil {
				return err
			}
			return SaveGrant(tx, rec, v)
		}); e != nil {
			t.Fatal(e)
		}
	}
	save(g)
	if _, ok := CurrentGrant(store.DB(), "/workspace", rec); !ok {
		t.Fatal("live grant missing")
	}
	changed := rec
	changed.HarnessSession = "cleared"
	changed.Started = state.Now()
	if _, ok := CurrentGrant(store.DB(), "/workspace", changed); !ok {
		t.Fatal("same process /clear lost grant")
	}
	for _, test := range []struct {
		name      string
		record    state.Session
		workspace string
	}{
		{"workspace", rec, "/other"},
		{"harness", func() state.Session { s := rec; s.Harness = "codex"; return s }(), "/workspace"},
		{"ended", func() state.Session { s := rec; s.State = state.SessionEnded; return s }(), "/workspace"},
		{"pid reuse", func() state.Session { s := rec; s.PIDStart = "reused"; return s }(), "/workspace"},
		{"restart", func() state.Session { s := rec; s.PID = 999999999; return s }(), "/workspace"},
		{"lane", func() state.Session { s := rec; s.Lane = 1; s.LaneGeneration = 1; return s }(), "/workspace"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, ok := CurrentGrant(store.DB(), test.workspace, test.record); ok {
				t.Fatal("unexpected authority")
			}
		})
	}
	for _, modify := range []func(*Grant){func(v *Grant) { v.Scope = "pair" }, func(v *Grant) { v.Granted = time.Now().Add(time.Hour) }, func(v *Grant) { x := time.Now().Add(-time.Minute); v.Expires = &x }, func(v *Grant) { x := v.Granted.Add(9 * time.Hour); v.Expires = &x }, func(v *Grant) { v.PID = 0; v.ProcessStart = "" }} {
		v := g
		modify(&v)
		save(v)
		if _, ok := CurrentGrant(store.DB(), "/workspace", rec); ok {
			t.Fatal("forged grant accepted", v)
		}
	}
	save(g)
	if err := store.Write(context.Background(), func(tx *sql.Tx) error { return RevokeGrant(tx, changed) }); err != nil {
		t.Fatal(err)
	}
	if _, ok := CurrentGrant(store.DB(), "/workspace", rec); ok {
		t.Fatal("revoke after /clear failed")
	}
	rec.PID = 0
	rec.PIDStart = ""
	if _, err := NewGrant("/workspace", rec, 0); err == nil {
		t.Fatal("unknown process must use TTL")
	}
	g, err = NewGrant("/workspace", rec, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	save(g)
	if _, ok := CurrentGrant(store.DB(), "/workspace", rec); !ok {
		t.Fatal("bounded fallback missing")
	}
	rec.Started = state.Now()
	if _, ok := CurrentGrant(store.DB(), "/workspace", rec); ok {
		t.Fatal("fallback survived session restart")
	}
}
