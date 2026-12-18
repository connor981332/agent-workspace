package lifecycle

import (
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/state"
)

// First use of project-scoped data (#192): what a command's demand activates, waits for and
// retries, in one process. data_concurrent_test.go races separate processes.

// await is a command in project in the fixture's lane, as aw run does it.
func (f *runFixture) await(project string, after ...string) error {
	return Await(context.Background(), f.store, f.c, f.lane.Number, project, after, io.Discard,
		func(ctx context.Context, l state.Lane, projects []string) error {
			r := f.runner(projects)
			r.Lane = l
			return r.Run(ctx)
		})
}

// A project with no steps of its own leaves its data the only step its first use needs. A data step
// belongs to no project, so the command's project is what must select it.
func TestAwaitPendingOnlyData(t *testing.T) {
	c := dataWorkspace(true)
	c.Projects["cli"] = &config.Project{}
	c.Lanes.Data["db"].Projects = []string{"api", "cli"}
	f := newRunFixture(t, c)
	if err := f.run([]string{}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := f.await("cli"); err != nil {
		t.Fatalf("first use of cli: %v", err)
	}
	if f.provision["db"] != 1 || f.provision["cache"] != 0 {
		t.Fatalf("provisioned %v, want db once and nothing else", f.provision)
	}
	if st := f.status(); st["data.db"] != state.StepDone || st["api.prepare"] != state.StepPending {
		t.Fatalf("after cli's first use: %v", st)
	}
	// Ready data is not activated again.
	if err := f.await("cli"); err != nil || f.provision["db"] != 1 {
		t.Fatalf("second use: %v, provisioned %v", err, f.provision)
	}
}

// A step a command runs after brings its project's data, though the command's own project has none.
func TestAwaitDataOfAfterStep(t *testing.T) {
	f := newRunFixture(t, dataWorkspace(true))
	if err := f.run([]string{}); err != nil {
		t.Fatal(err)
	}
	if err := f.await("docs", "worker.setup"); err != nil {
		t.Fatal(err)
	}
	if f.provision["cache"] != 1 || f.provision["db"] != 0 {
		t.Fatalf("provisioned %v, want cache, which worker uses, alone", f.provision)
	}
}

// A failed scoped block fails its consumers' commands, coherently and without a second attempt,
// while an unrelated project's first use runs, is not told of the failure, and does not reset it.
// Only an explicit retry provisions it again.
func TestAwaitFailedScopedData(t *testing.T) {
	f := newRunFixture(t, dataWorkspace(true))
	if err := f.run([]string{}); err != nil {
		t.Fatal(err)
	}
	f.fail["db"] = true
	for i := 0; i < 2; i++ {
		err := f.await("api")
		if err == nil || !strings.Contains(err.Error(), "data.db failed") || !strings.Contains(err.Error(), "aw setup one") {
			t.Fatalf("api use %d: got %v, want data.db's failure and the retry command", i, err)
		}
	}
	if f.provision["db"] != 1 {
		t.Fatalf("db was provisioned %d times without an explicit retry", f.provision["db"])
	}
	if err := f.await("docs"); err != nil {
		t.Fatalf("docs, which does not use db: %v", err)
	}
	if err := f.await("worker"); err != nil {
		t.Fatalf("worker, which shares only cache: %v", err)
	}
	if st := f.status(); st["data.db"] != state.StepFailed {
		t.Fatalf("an unrelated setup reset db's failure: %v", st)
	}
	if s := f.laneState(); s != state.LaneClaimed {
		t.Errorf("lane is %s after unrelated setups succeeded", s)
	}
	if err := f.await("api"); err == nil || f.provision["db"] != 1 {
		t.Fatalf("api after unrelated uses: %v, db provisioned %d times", err, f.provision["db"])
	}

	// aw setup <lane> retries, once, and the consumer's own steps follow.
	f.fail["db"] = false
	f.retry = true
	if err := f.run(nil); err != nil {
		t.Fatalf("explicit retry: %v", err)
	}
	f.retry = false
	if f.provision["db"] != 2 {
		t.Fatalf("db provisioned %d times, want 2", f.provision["db"])
	}
	if err := f.await("api"); err != nil {
		t.Fatal(err)
	}
	for name, s := range f.status() {
		if s != state.StepDone {
			t.Errorf("%s is %s", name, s)
		}
	}
}

// Replanning, as any later setup does, keeps a failed or interrupted activation failed.
func TestReplanKeepsFailedActivation(t *testing.T) {
	f := newRunFixture(t, dataWorkspace(true))
	if err := f.store.Write(context.Background(), func(tx *sql.Tx) error {
		if err := state.EndStep(tx, 1, 1, "data.db", state.StepFailed, "unreachable", nil); err != nil {
			return err
		}
		if err := state.StartStep(tx, 1, 1, "data.cache", ""); err != nil {
			return err
		}
		return state.EndStep(tx, 1, 1, "docs.setup", state.StepFailed, "exit 1", nil)
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.run([]string{"docs"}); err != nil {
		t.Fatalf("docs: %v", err)
	}
	st := f.status()
	if st["data.db"] != state.StepFailed || st["data.cache"] != state.StepFailed {
		t.Fatalf("replanning restarted an activation: %v", st)
	}
	if st["docs.setup"] != state.StepDone {
		t.Fatalf("a project step is retried by a rerun, as before: %v", st)
	}
	a, _ := state.ActivationOf(f.store.DB(), 1, 1, "cache")
	if a.Detail != state.Interrupted {
		t.Fatalf("cache: %+v", a)
	}
	if f.provision["db"]+f.provision["cache"] != 0 {
		t.Fatalf("provisioned %v", f.provision)
	}
}

// A project's prerequisites are checked before its scoped data is provisioned. Unmet, the data stays
// pending, not failed, and nothing is provisioned. Met, the retry activates it once.
func TestPrerequisitesBeforeActivation(t *testing.T) {
	c := dataWorkspace(true)
	flag := filepath.Join(t.TempDir(), "mysql-up")
	c.Prerequisites = map[string]*config.Prerequisite{"mysql": {Check: "test -f " + flag, Fix: "start mysql"}}
	c.Projects["api"].Prerequisites = []string{"mysql"}
	f := newRunFixture(t, c)
	f.owner = f.dir
	if err := f.run([]string{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := f.runner([]string{"api"}).Run(ctx); err == nil {
		t.Fatal("api's setup succeeded without its prerequisite")
	}
	st := f.status()
	if f.provision["db"] != 0 || f.provision["cache"] != 0 || st["data.db"] != state.StepPending || st["data.cache"] != state.StepPending {
		t.Fatalf("data with api's prerequisite unmet: provisioned %v, %v", f.provision, st)
	}
	if st["api.prepare"] != state.StepFailed {
		t.Fatalf("api.prepare is %s, want the prerequisite's failure", st["api.prepare"])
	}
	// worker shares cache and has no prerequisite: it is set up regardless.
	if err := f.run([]string{"worker"}); err != nil {
		t.Fatalf("worker: %v", err)
	}
	if f.provision["cache"] != 1 || f.status()["worker.setup"] != state.StepDone {
		t.Fatalf("worker: %v, provisioned %v", f.status(), f.provision)
	}
	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.retry = true
	if err := f.run([]string{"api"}); err != nil {
		t.Fatalf("retry with the prerequisite met: %v", err)
	}
	if f.provision["db"] != 1 || f.provision["cache"] != 1 {
		t.Fatalf("provisioned %v, want each once", f.provision)
	}
	if got := f.order(); slices.Index(got, "data.db") > slices.Index(got, "api.prepare") {
		t.Fatalf("api was prepared before its data: %v", got)
	}
}

// AW_FRESH says data was just made only to steps that can use it, and a setup discovers only the
// data it selected and has ready.
func TestFreshAndDiscoveryFollowSelection(t *testing.T) {
	c := dataWorkspace(true)
	delete(c.Lanes.Data, "files") // no data is the lane's
	f := newRunFixture(t, c)
	fresh := map[string]string{}
	for name, p := range c.Projects {
		if p.Lifecycle.Setup != nil {
			p.Lifecycle.Setup.Run = `echo ` + name + `.setup=$AW_FRESH >> "$LOG"`
		}
	}
	c.Lifecycle.Prepare.Run = `echo prepare=$AW_FRESH >> "$LOG"`
	f.fail["db"] = true
	if err := f.run([]string{}); err != nil {
		t.Fatal(err)
	}
	if err := f.run([]string{"docs"}); err != nil {
		t.Fatal(err)
	}
	if err := f.run([]string{"worker", "api"}); err == nil {
		t.Fatal("db's failure went unreported")
	}
	for _, line := range f.order() {
		if k, v, ok := strings.Cut(line, "="); ok {
			fresh[k] = v
		}
	}
	if fresh["prepare"] != "0" || fresh["docs.setup"] != "0" || fresh["worker.setup"] != "1" {
		t.Errorf("AW_FRESH: %v", fresh)
	}
	want := [][]string{nil, nil, {"cache"}}
	if len(f.discovered) != len(want) {
		t.Fatalf("discovered %v", f.discovered)
	}
	for i := range want {
		if !slices.Equal(f.discovered[i], want[i]) {
			t.Errorf("run %d discovered %v, want %v (db failed, nothing else selected)", i, f.discovered[i], want[i])
		}
	}
}

// A setup whose lane's setup is taken over while one of its hooks runs records nothing more: the
// hook's end and the steps after it are the replacement's.
func TestReplacedDuringHookRecordsNothing(t *testing.T) {
	f := newRunFixture(t, dataWorkspace(true))
	if err := f.run([]string{}); err != nil {
		t.Fatal(err)
	}
	replaced := false
	f.where = func(project string) {
		if project != "docs" || replaced {
			return
		}
		replaced = true
		if err := f.store.Write(context.Background(), func(tx *sql.Tx) error {
			return state.SetSetupRunner(tx, 1, os.Getpid(), "replacement")
		}); err != nil {
			t.Error(err)
		}
	}
	c := f.c.Projects["docs"]
	c.Lifecycle.Reset = nil
	if err := f.run([]string{"docs"}); err == nil {
		t.Fatal("the superseded setup reported success")
	}
	if st := f.status(); st["docs.setup"] == state.StepDone {
		t.Fatalf("the superseded setup recorded docs.setup: %v", st)
	}
	holder, err := state.LaneSetup(f.store.DB(), 1)
	if err != nil || holder.PIDStart != "replacement" {
		t.Fatalf("holder %+v, %v", holder, err)
	}
}

// A failed scoped block holds back the projects that use it, and not the workspace's steps or an
// unrelated project's.
func TestUnstartedIsolatesFailedScopedData(t *testing.T) {
	f := newRunFixture(t, dataWorkspace(true))
	if err := f.store.Write(context.Background(), func(tx *sql.Tx) error {
		return state.EndStep(tx, 1, 1, "data.db", state.StepFailed, "unreachable", nil)
	}); err != nil {
		t.Fatal(err)
	}
	all := func(string) bool { return true }
	got, err := Unstarted(f.c, f.store.DB(), f.lane, all)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	// api and web (which depends on api) use db; worker shares only cache.
	if want := []string{"", "docs", "worker"}; !slices.Equal(got, want) {
		t.Fatalf("unstarted %q, want %q", got, want)
	}
}
