package lanes

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/state"
)

// What a provider recorded for a lane's commands reaches a command only when its project's use
// activates the data and the data is ready in the lane's generation (#192). The lane's data reaches
// every command, as it always did.
func TestDataEnvFollowsActivation(t *testing.T) {
	s, err := state.Open(filepath.Join(t.TempDir(), "state"), state.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cfg := &config.Config{Projects: map[string]*config.Project{
		"api": {}, "web": {DependsOn: []string{"api"}}, "docs": {},
	}}
	cfg.Lanes.Data = map[string]*config.Data{"db": {Provider: "external", Projects: []string{"api"}}, "files": {Provider: "external"}}
	m := &Manager{Cfg: cfg, Store: s}
	l := state.Lane{Number: 1, Name: "one", Purpose: "t", State: state.LaneClaimed, Generation: 1, Created: state.Now(), Updated: state.Now()}
	write := func(f func(tx *sql.Tx) error) {
		t.Helper()
		if err := s.Write(context.Background(), f); err != nil {
			t.Fatal(err)
		}
	}
	write(func(tx *sql.Tx) error {
		if err := state.InsertLane(tx, l); err != nil {
			return err
		}
		return state.PlanSetup(tx, 1, 1, false, []string{"data.files", "data.db"})
	})
	check := func(when string, want map[[2]string]bool) {
		t.Helper()
		for k, w := range want {
			if got := m.dataEnvFor(l, k[0], k[1]); got != w {
				t.Errorf("%s: %q gets %s's variables = %v, want %v", when, k[0], k[1], got, w)
			}
		}
	}
	check("pending", map[[2]string]bool{
		{"", "files"}: true, {"docs", "files"}: true, {"api", "db"}: false, {"web", "db"}: false, {"", "gone"}: true,
	})
	write(func(tx *sql.Tx) error { return state.EndStep(tx, 1, 1, "data.db", state.StepFailed, "x", nil) })
	check("failed", map[[2]string]bool{{"api", "db"}: false})
	write(func(tx *sql.Tx) error { return state.EndStep(tx, 1, 1, "data.db", state.StepDone, "", nil) })
	check("ready", map[[2]string]bool{{"api", "db"}: true, {"web", "db"}: true, {"docs", "db"}: false, {"", "db"}: false})
	// A recycled lane's new generation does not inherit the old one's readiness.
	l.Generation = 2
	write(func(tx *sql.Tx) error { return state.UpdateLane(tx, l) })
	check("next generation", map[[2]string]bool{{"api", "db"}: false, {"api", "files"}: true})
}
