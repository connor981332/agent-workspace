package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/state"
)

// runFixture runs a lane's setup against a real store, with hooks and a provider that write what
// they do to one log.
type runFixture struct {
	t     *testing.T
	c     *config.Config
	store *state.Store
	lane  state.Lane
	dir   string
	log   string

	mu        sync.Mutex
	provision map[string]int
	fail      map[string]bool      // data blocks whose provisioning fails
	during    func(data string)    // runs while a block is provisioned, when set
	where     func(project string) // runs as a step finds where it runs, when set
	retry     bool                 // runs are explicit retries (aw setup <lane>)
	owner     string               // the owner checkout, where prerequisites are checked
	// discovered is, for each run, the data blocks it asked to discover.
	discovered [][]string
	// pooled is, for each provisioning, whether it was asked to reset a lane from the pool.
	pooled map[string][]bool
}

func newRunFixture(t *testing.T, c *config.Config) *runFixture {
	t.Helper()
	dir := t.TempDir()
	store, err := state.Open(filepath.Join(dir, "state"), state.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	hookNames(c)
	c.Lifecycle.Prepare = &config.Hook{Run: `echo prepare >> "$LOG"`}
	f := &runFixture{t: t, c: c, store: store, dir: dir, log: filepath.Join(dir, "order.log"), provision: map[string]int{}, fail: map[string]bool{}}
	f.lane = state.Lane{Number: 1, Name: "one", Purpose: "test", State: state.LaneSettingUp, Generation: 1, Created: state.Now(), Updated: state.Now()}
	if err := store.Write(context.Background(), func(tx *sql.Tx) error {
		if err := state.InsertLane(tx, f.lane); err != nil {
			return err
		}
		return state.PlanSetup(tx, 1, 1, false, Names(LanePlan(c, false, nil, nil, nil)))
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

// run runs the setup for projects, as a lazy first use (or nil for every step) does.
func (f *runFixture) run(projects []string) error {
	return f.runner(projects).Run(context.Background())
}

// runner is the setup for projects. Each hook says which step it is, so the log shows the order.
func (f *runFixture) runner(projects []string) *Runner {
	return &Runner{Store: f.store, Cfg: f.c, Lane: f.lane, StateDir: f.dir, Projects: projects, Fresh: true,
		Retry: f.retry, Owner: f.owner,
		Where: func(project string) (string, []string, error) {
			if f.where != nil {
				f.where(project)
			}
			return f.dir, []string{"LOG=" + f.log}, nil
		},
		Provision: func(ctx context.Context, data string, fromPool bool) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.provision[data]++
			if f.pooled == nil {
				f.pooled = map[string][]bool{}
			}
			f.pooled[data] = append(f.pooled[data], fromPool)
			f.append("data." + data)
			if f.during != nil {
				f.during(data)
			}
			if f.fail[data] {
				return errors.New("the provider is unreachable")
			}
			return nil
		},
		After: func(ctx context.Context, data []string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.discovered = append(f.discovered, data)
			return nil
		},
	}
}

func (f *runFixture) append(line string) {
	fh, err := os.OpenFile(f.log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	defer fh.Close()
	fh.WriteString(line + "\n")
}

func (f *runFixture) order() []string {
	data, _ := os.ReadFile(f.log)
	return strings.Fields(string(data))
}

func (f *runFixture) status() map[string]string {
	steps, err := state.Steps(f.store.DB(), 1, 1)
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]string{}
	for _, s := range steps {
		out[s.Name] = s.Status
	}
	return out
}

func (f *runFixture) laneState() string {
	l, err := state.LaneByNumber(f.store.DB(), 1)
	if err != nil {
		f.t.Fatal(err)
	}
	return l.State
}

// hookNames makes each project hook write its step's name to the log.
func hookNames(c *config.Config) {
	for name, p := range c.Projects {
		set := func(h *config.Hook, step string) {
			if h != nil {
				h.Run = "echo " + name + "." + step + ` >> "$LOG"`
			}
		}
		set(p.Lifecycle.Prepare, PhasePrepare)
		set(p.Lifecycle.Setup, PhaseSetup)
		set(p.Lifecycle.Reset, PhaseReset)
		if p.Install != "" {
			p.Install = "echo " + name + `.install >> "$LOG"`
		}
	}
}

func TestRunScopedData(t *testing.T) {
	c := dataWorkspace(true)
	f := newRunFixture(t, c)

	// The claim provisions the lane's data and prepares what does not use scoped data.
	if err := f.run([]string{}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if got, want := f.order(), []string{"data.files", "prepare", "docs.prepare"}; !slices.Equal(got, want) {
		t.Fatalf("claim ran %v, want %v", got, want)
	}
	if s := f.laneState(); s != state.LaneClaimed {
		t.Fatalf("after the claim the lane is %s; scoped data waiting for a use is not unfinished setup", s)
	}
	if st := f.status(); st["data.db"] != state.StepPending || st["data.cache"] != state.StepPending || st["api.prepare"] != state.StepPending {
		t.Fatalf("scoped steps after the claim: %v", st)
	}

	// An unrelated project's first use activates nothing.
	if err := f.run([]string{"docs"}); err != nil {
		t.Fatalf("docs: %v", err)
	}
	if got := f.order()[3:]; !slices.Equal(got, []string{"docs.setup"}) {
		t.Fatalf("docs ran %v", got)
	}

	// web depends on api, which uses db and cache: they are provisioned first, once each.
	if err := f.run([]string{"web"}); err != nil {
		t.Fatalf("web: %v", err)
	}
	if got, want := f.order()[4:], []string{"data.cache", "data.db", "web.prepare", "web.install", "web.setup"}; !slices.Equal(got, want) {
		t.Fatalf("web ran %v, want %v", got, want)
	}

	// api and worker share what is already provisioned.
	if err := f.run([]string{"api", "worker"}); err != nil {
		t.Fatalf("api and worker: %v", err)
	}
	for name, n := range f.provision {
		if n != 1 {
			t.Errorf("%s was provisioned %d times", name, n)
		}
	}
	rest := f.order()[9:]
	slices.Sort(rest)
	if want := []string{"api.install", "api.prepare", "api.setup", "worker.setup"}; !slices.Equal(rest, want) {
		t.Errorf("api and worker ran %v, want %v", rest, want)
	}
	for name, s := range f.status() {
		if s != state.StepDone {
			t.Errorf("%s is %s", name, s)
		}
	}
}

func TestRunScopedDataFailure(t *testing.T) {
	c := dataWorkspace(true)
	f := newRunFixture(t, c)
	f.fail["db"] = true

	err := f.run([]string{"api", "worker"})
	if err == nil || !strings.Contains(err.Error(), "data.db failed") {
		t.Fatalf("got %v, want data.db's failure", err)
	}
	st := f.status()
	// worker shares only cache, so it is set up; api, which needs db, is held back.
	if st["data.cache"] != state.StepDone || st["worker.setup"] != state.StepDone {
		t.Errorf("worker: %v", st)
	}
	if st["data.db"] != state.StepFailed || st["api.prepare"] != state.StepPending || st["api.setup"] != state.StepPending {
		t.Errorf("api: %v", st)
	}
	if slices.Contains(f.order(), "api.prepare") {
		t.Errorf("api was prepared without its data: %v", f.order())
	}
	if s := f.laneState(); s != state.LaneIncomplete {
		t.Errorf("lane is %s", s)
	}
}

func TestRunUnscopedUnchanged(t *testing.T) {
	c := dataWorkspace(false)
	f := newRunFixture(t, c)
	if err := f.run([]string{}); err != nil {
		t.Fatal(err)
	}
	if got, want := f.order(), []string{"data.cache", "data.db", "data.files", "prepare", "api.prepare", "docs.prepare", "web.prepare"}; !slices.Equal(got, want) {
		t.Fatalf("claim ran %v, want %v", got, want)
	}
	// A lazy claim leaves the projects' own steps for their first use, as it always did.
	if s := f.laneState(); s != state.LaneClaimed {
		t.Errorf("lane is %s", s)
	}
}

func TestRunScopedEager(t *testing.T) {
	c := dataWorkspace(true)
	c.Lanes.Setup = "eager"
	f := newRunFixture(t, c)
	if err := f.run(nil); err != nil {
		t.Fatal(err)
	}
	got := f.order()
	if want := []string{"data.files", "prepare", "docs.prepare", "data.cache", "data.db"}; !slices.Equal(got[:5], want) {
		t.Fatalf("eager setup began %v, want %v", got[:5], want)
	}
	if len(got) != len(scopedPlan) {
		t.Errorf("eager setup ran %v, want every step of %v", got, scopedPlan)
	}
	if s := f.laneState(); s != state.LaneClaimed {
		t.Errorf("lane is %s", s)
	}
}

// A lane recycled while its scoped data is provisioned records nothing about the old generation's
// readiness when the provider returns, and the new generation starts unactivated.
func TestRunRecycledDuringActivation(t *testing.T) {
	f := newRunFixture(t, dataWorkspace(true))
	if err := f.run([]string{}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	f.during = func(data string) {
		if data != "db" {
			return
		}
		if err := f.store.Write(context.Background(), func(tx *sql.Tx) error {
			l, err := state.LaneByNumber(tx, 1)
			if err != nil {
				return err
			}
			l.Generation = 2
			if err := state.UpdateLane(tx, l); err != nil {
				return err
			}
			if err := state.RecordLaneData(tx, 1, "db", "lane_1_dev"); err != nil {
				return err
			}
			if err := state.PlanSetup(tx, 1, 2, true, Names(LanePlan(f.c, true, nil, nil, nil))); err != nil {
				return err
			}
			return state.SetSetupRunner(tx, 1, 12345, "replacement")
		}); err != nil {
			f.t.Error(err)
		}
	}
	if err := f.run([]string{"api"}); !errors.Is(err, state.ErrStale) {
		t.Fatalf("recycled setup returned %v, want stale", err)
	}
	a, err := state.ActivationOf(f.store.DB(), 1, 2, "db")
	if err != nil {
		t.Fatal(err)
	}
	if a.Holder != (state.Owner{PID: 12345, Start: "replacement"}) {
		t.Fatalf("old runner cleared the replacement holder: %+v", a.Holder)
	}
	if a.Status != state.StepPending || !slices.Equal(a.Owned, []string{"lane_1_dev"}) {
		t.Fatalf("generation 2: %+v", a)
	}
	if slices.Contains(f.order(), "api.prepare") {
		t.Fatalf("api's steps ran after its data's activation went stale: %v", f.order())
	}
}

func TestSetupFinishPreservesReplacementInSameGeneration(t *testing.T) {
	f := newRunFixture(t, dataWorkspace(true))
	if err := f.run([]string{}); err != nil {
		t.Fatal(err)
	}
	f.during = func(data string) {
		if data == "db" {
			if err := f.store.Write(context.Background(), func(tx *sql.Tx) error {
				return state.SetSetupRunner(tx, 1, os.Getpid(), "replacement")
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := f.run([]string{"api"}); !errors.Is(err, state.ErrStale) {
		t.Fatalf("superseded setup returned %v, want stale", err)
	}
	holder, err := state.LaneSetup(f.store.DB(), 1)
	if err != nil || holder.PIDStart != "replacement" {
		t.Fatalf("replacement holder = %+v, err = %v", holder, err)
	}
}
