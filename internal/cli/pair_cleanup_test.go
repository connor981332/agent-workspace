package cli

import (
	"bytes"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/procs"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// A grant's cleanup that runs late gives back what the lane held when the grant committed, and not
// the seat, place in line or server of whoever holds the lane number by then.
func TestPairGrantCleanupKeepsTheNextHoldersSeat(t *testing.T) {
	store, err := state.Open(t.TempDir(), state.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	w := &app.App{WS: &workspace.Workspace{Owner: t.TempDir()}, Store: store, Cfg: &config.Config{Resources: map[string]*config.Resource{
		"heavy": {Capacity: 1},
		"site":  {Capacity: 3},
		"db":    {Capacity: 1},
	}}}
	if err := store.Write(t.Context(), func(tx *sql.Tx) error {
		if err := state.InsertLane(tx, state.Lane{Number: 3, Name: "03", Purpose: "old", State: "claimed", Generation: 1, Created: state.Now(), Updated: state.Now()}); err != nil {
			return err
		}
		_, err := state.SaveSession(tx, state.Session{Harness: "codex", HarnessSession: "s1", Lane: 3, LaneGeneration: 1, State: state.SessionActive, Home: state.HomeLane})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	b := w.Broker()
	ask := func(h broker.Holder, name string, want bool) {
		t.Helper()
		out, err := b.Request(t.Context(), h, []string{name})
		if err != nil || out.Granted != want {
			t.Fatalf("lane %d gen %d asking for %s: %+v, %v", h.Lane, h.Generation, name, out, err)
		}
	}
	ask(broker.Holder{Lane: 3, Generation: 1, Name: "03"}, "heavy", true)
	ask(broker.Holder{Lane: 5, Generation: 1, Name: "05"}, "db", true)
	ask(broker.Holder{Lane: 7, Generation: 1, Name: "07"}, "heavy", false)

	var server procs.Proc
	afterPairGrant = func() {
		// Barrier: the grant has committed and its cleanup has not run. The next holder of lane 3
		// takes a seat, starts a server and waits in line.
		next := broker.Holder{Lane: 3, Generation: 2, Name: "03"}
		ask(next, "site", true)
		ask(next, "db", false)
		if server, err = procs.Start(t.Context(), procs.Spec{Command: "sleep 60", Log: filepath.Join(t.TempDir(), "site.log")}); err != nil {
			t.Fatal(err)
		}
		site, err := state.LeaseOf(store.DB(), 3, "site")
		if err != nil {
			t.Fatal(err)
		}
		if err := b.RecordProcs(t.Context(), site.ID, []state.LeaseProc{{Server: "web.app", PID: server.PID, Start: server.Start, Log: server.Log}}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { afterPairGrant = nil; procs.Stop(server, 0) })

	cmd := &cobra.Command{}
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	if err := grantPair(t.Context(), w, "codex:s1", cmd); err != nil {
		t.Fatal(err)
	}

	leases, err := state.Leases(store.DB())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]int{}
	for _, l := range leases {
		got[l.Resource] = [2]int{l.Lane, l.Generation}
	}
	want := map[string][2]int{"heavy": {7, 1}, "site": {3, 2}, "db": {5, 1}}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s is held by lane/generation %v; want %v (all: %v; stderr %q)", name, got[name], w, got, errOut.String())
		}
	}
	queue, err := state.QueueEntries(store.DB())
	if err != nil {
		t.Fatal(err)
	}
	if len(queue) != 1 || queue[0].Lane != 3 || queue[0].Generation != 2 || queue[0].Resource != "db" {
		t.Errorf("queue = %+v; want only lane 3's generation 2, waiting for db", queue)
	}
	if !procs.Alive(server) {
		t.Error("the next holder's server was stopped by the old grant's cleanup")
	}
}
