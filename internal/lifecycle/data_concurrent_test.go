package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/state"
)

// Concurrent first use across processes (#192). Each command is this test binary started again as
// a helper, which runs Await in one lane of a shared state store with a provider that counts its
// calls in a file, holds each call open for a while, and records the object it makes under a name
// of its lane's. Separate processes have separate identities, so the setup's holder, waiting and
// takeover are the real ones.

const helperEnv = "AW_TEST_FIRST_USE_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) != "" {
		if err := firstUseHelper(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// helperConfig is the scoped workspace every helper and the test share.
func helperConfig() *config.Config {
	c := dataWorkspace(true)
	hookNames(c)
	c.Lifecycle.Prepare = &config.Hook{Run: `echo prepare >> "$LOG"`}
	return c
}

// firstUseHelper is one command: AW_TEST_DIR holds the store and logs, AW_TEST_LANE is its lane,
// AW_TEST_PROJECT its project, and AW_TEST_FAIL names a block whose provisioning fails.
func firstUseHelper() error {
	dir := os.Getenv("AW_TEST_DIR")
	lane, _ := strconv.Atoi(os.Getenv("AW_TEST_LANE"))
	store, err := state.Open(filepath.Join(dir, "state"), state.ReadWrite)
	if err != nil {
		return err
	}
	defer store.Close()
	c := helperConfig()
	laneDir := filepath.Join(dir, "lane"+strconv.Itoa(lane))
	logf := filepath.Join(laneDir, "order.log")
	appendTo := func(path, line string) {
		fh, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			fh.WriteString(line + "\n")
			fh.Close()
		}
	}
	return Await(context.Background(), store, c, lane, os.Getenv("AW_TEST_PROJECT"), nil, os.Stderr,
		func(ctx context.Context, l state.Lane, projects []string) error {
			r := &Runner{Store: store, Cfg: c, Lane: l, StateDir: laneDir, Projects: projects,
				Where: func(string) (string, []string, error) {
					return laneDir, []string{"LOG=" + logf}, nil
				},
				Provision: func(ctx context.Context, data string, fromPool bool) error {
					appendTo(filepath.Join(laneDir, "provision.log"), data)
					appendTo(logf, "data."+data)
					name := fmt.Sprintf("lane_%d_%s", l.Number, data)
					if err := store.Write(ctx, func(tx *sql.Tx) error { return state.RecordLaneData(tx, l.Number, data, name) }); err != nil {
						return err
					}
					time.Sleep(300 * time.Millisecond) // long enough for every caller to arrive
					if os.Getenv("AW_TEST_FAIL") == data {
						return errors.New("the provider is unreachable")
					}
					return nil
				},
			}
			return r.Run(ctx)
		})
}

// lanes makes lanes 1..n in one store and runs each one's claim.
func concurrentLanes(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	store, err := state.Open(filepath.Join(dir, "state"), state.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c := helperConfig()
	for i := 1; i <= n; i++ {
		laneDir := filepath.Join(dir, "lane"+strconv.Itoa(i))
		if err := os.MkdirAll(laneDir, 0o700); err != nil {
			t.Fatal(err)
		}
		l := state.Lane{Number: i, Name: "lane" + strconv.Itoa(i), Purpose: "test", State: state.LaneSettingUp, Generation: 1, Created: state.Now(), Updated: state.Now()}
		if err := store.Write(context.Background(), func(tx *sql.Tx) error {
			if err := state.InsertLane(tx, l); err != nil {
				return err
			}
			return state.PlanSetup(tx, i, 1, false, Names(LanePlan(c, false, nil, nil, nil)))
		}); err != nil {
			t.Fatal(err)
		}
		logf := filepath.Join(laneDir, "order.log")
		r := &Runner{Store: store, Cfg: c, Lane: l, StateDir: laneDir, Projects: []string{},
			Where:     func(string) (string, []string, error) { return laneDir, []string{"LOG=" + logf}, nil },
			Provision: func(context.Context, string, bool) error { return nil },
		}
		if err := r.Run(context.Background()); err != nil {
			t.Fatalf("claim of lane %d: %v", i, err)
		}
	}
	return dir
}

type outcome struct {
	lane    int
	project string
	err     error
	out     string
}

// together starts every command at once and waits for them all.
func together(t *testing.T, dir string, fail string, cmds ...[2]string) []outcome {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := make([]outcome, len(cmds))
	var wg sync.WaitGroup
	for i, c := range cmds {
		cmd := exec.Command(exe, "-test.run=^$")
		cmd.Env = append(os.Environ(), helperEnv+"=1", "AW_TEST_DIR="+dir, "AW_TEST_LANE="+c[0], "AW_TEST_PROJECT="+c[1], "AW_TEST_FAIL="+fail)
		var buf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &buf, &buf
		lane, _ := strconv.Atoi(c[0])
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := cmd.Wait()
			out[i] = outcome{lane: lane, project: c[1], err: err, out: buf.String()}
		}()
	}
	wg.Wait()
	return out
}

func lines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Fields(string(data))
}

func count(list []string, s string) int {
	n := 0
	for _, x := range list {
		if x == s {
			n++
		}
	}
	return n
}

// Commands that arrive together in two lanes: each lane activates each block once, in its own
// name, one command running the setup while the others wait and share its result; the consumer's
// steps follow its data, and run once.
func TestConcurrentFirstUse(t *testing.T) {
	dir := concurrentLanes(t, 2)
	results := together(t, dir, "",
		[2]string{"1", "api"}, [2]string{"1", "api"}, [2]string{"1", "web"}, [2]string{"1", "worker"},
		[2]string{"2", "api"}, [2]string{"2", "api"}, [2]string{"2", "docs"})
	for _, r := range results {
		if r.err != nil {
			t.Fatalf("lane %d %s: %v\n%s", r.lane, r.project, r.err, r.out)
		}
	}
	store, err := state.Open(filepath.Join(dir, "state"), state.ReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for lane := 1; lane <= 2; lane++ {
		laneDir := filepath.Join(dir, "lane"+strconv.Itoa(lane))
		prov := lines(t, filepath.Join(laneDir, "provision.log"))
		if count(prov, "db") != 1 || count(prov, "cache") != 1 || len(prov) != 2 {
			t.Errorf("lane %d provisioned %v, want db and cache once each", lane, prov)
		}
		order := lines(t, filepath.Join(laneDir, "order.log"))
		if count(order, "api.install") != 1 || count(order, "api.prepare") != 1 {
			t.Errorf("lane %d ran api's steps more than once: %v", lane, order)
		}
		if slices.Index(order, "api.prepare") < slices.Index(order, "data.db") {
			t.Errorf("lane %d prepared api before its data: %v", lane, order)
		}
		for _, d := range []string{"db", "cache"} {
			a, err := state.ActivationOf(store.DB(), lane, 1, d)
			if err != nil {
				t.Fatal(err)
			}
			want := fmt.Sprintf("lane_%d_%s", lane, d)
			if !a.Ready() || !slices.Equal(a.Owned, []string{want}) || a.Holder.PID != 0 {
				t.Errorf("lane %d %s: %+v, want ready, owning %s alone, with no holder", lane, d, a, want)
			}
		}
	}
	// Lane 2's docs command activated nothing more than lane 2's api did.
	if got := lines(t, filepath.Join(dir, "lane2", "order.log")); count(got, "docs.setup") != 1 {
		t.Errorf("lane 2: %v", got)
	}
}

// Commands that arrive together while their data's activation fails all report that failure,
// after one attempt; an unrelated project's command in the same lane succeeds; no later command
// tries again.
func TestConcurrentFirstUseFailure(t *testing.T) {
	dir := concurrentLanes(t, 1)
	results := together(t, dir, "db",
		[2]string{"1", "api"}, [2]string{"1", "api"}, [2]string{"1", "web"}, [2]string{"1", "worker"}, [2]string{"1", "docs"})
	for _, r := range results {
		uses := r.project == "api" || r.project == "web"
		switch {
		case uses && (r.err == nil || !strings.Contains(r.out, "data.db failed")):
			t.Errorf("%s: %v, want data.db's failure\n%s", r.project, r.err, r.out)
		case !uses && r.err != nil:
			t.Errorf("%s, which does not use db: %v\n%s", r.project, r.err, r.out)
		}
	}
	again := together(t, dir, "", [2]string{"1", "api"}, [2]string{"1", "web"})
	for _, r := range again {
		if r.err == nil || !strings.Contains(r.out, "data.db failed") {
			t.Errorf("%s after the failure: %v, want it reported without a retry\n%s", r.project, r.err, r.out)
		}
	}
	if prov := lines(t, filepath.Join(dir, "lane1", "provision.log")); count(prov, "db") != 1 {
		t.Errorf("db provisioned %d times without an explicit retry: %v", count(prov, "db"), prov)
	}
	store, err := state.Open(filepath.Join(dir, "state"), state.ReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a, err := state.ActivationOf(store.DB(), 1, 1, "db")
	if err != nil {
		t.Fatal(err)
	}
	// The failed attempt's object stays the lane's, for cleanup, though the data is not ready.
	if a.Status != state.StepFailed || !slices.Equal(a.Owned, []string{"lane_1_db"}) || a.Holder.PID != 0 {
		t.Errorf("db: %+v", a)
	}
}
