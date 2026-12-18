package lanes

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorder collects progress lines, and fails the test on any line said after it is closed.
type recorder struct {
	t      *testing.T
	mu     sync.Mutex
	lines  []string
	closed bool
}

func (r *recorder) say(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		r.t.Errorf("progress after the operation returned: %q", line)
	}
	r.lines = append(r.lines, line)
}

func (r *recorder) close() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	return slices.Clone(r.lines)
}

func fastProgress(t *testing.T) {
	t.Helper()
	d, b := phaseDelay, beatEvery
	phaseDelay, beatEvery = 30*time.Millisecond, 30*time.Millisecond
	t.Cleanup(func() { phaseDelay, beatEvery = d, b })
}

func TestPhaseIsQuietWhenFastAndStopsForGood(t *testing.T) {
	fastProgress(t)
	r := &recorder{t: t}
	m := &Manager{Progress: r.say}
	m.phase("", "doing a quick thing")()
	time.Sleep(80 * time.Millisecond)
	if got := r.close(); len(got) != 0 {
		t.Fatalf("a fast step said %q", got)
	}

	r = &recorder{t: t}
	m.Progress = r.say
	stop := m.phase("lane x", "doing a slow thing")
	time.Sleep(100 * time.Millisecond)
	stop()
	got := r.close()
	if len(got) < 2 || got[0] != "lane x: doing a slow thing" || !strings.HasPrefix(got[1], "lane x: still doing a slow thing (") {
		t.Fatalf("a slow step said %q", got)
	}
	time.Sleep(80 * time.Millisecond) // the recorder fails the test on a late line
	(&Manager{}).phase("", "nobody is listening")()
}

func TestClaimSaysWhenItWaitsForTheStateLock(t *testing.T) {
	fastProgress(t)
	first, other, req := pairingFixture(t)
	r := &recorder{t: t}
	first.Progress = r.say
	// Another aw command holds the state's write lock while this claim reserves its lane.
	held, release := make(chan struct{}), make(chan struct{})
	first.beforeReserve = func() {
		go func() {
			tx, err := other.Store.DB().BeginTx(t.Context(), nil)
			if err != nil {
				t.Error(err)
				close(held)
				return
			}
			if _, err := tx.Exec(`UPDATE meta SET value = value WHERE key = 'none'`); err != nil {
				t.Error(err)
			}
			close(held)
			<-release
			tx.Rollback()
		}()
		<-held
		time.AfterFunc(200*time.Millisecond, func() { close(release) })
	}
	if _, err := first.Claim(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	got := r.close()
	// Only the lock wait is held long enough to be certain; a slow runner may report other steps too.
	if !slices.Contains(got, lockWait) {
		t.Fatalf("progress %q does not say it waits for the lock", got)
	}
}

func TestClaimSaysWhenCheckoutIsSlow(t *testing.T) {
	fastProgress(t)
	first, _, req := pairingFixture(t)
	r := &recorder{t: t}
	first.Progress = r.say
	first.beforeWorktree = func(string) { time.Sleep(100 * time.Millisecond) }
	c, err := first.Claim(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	got := r.close()
	want := "lane " + c.Lane.Name + ": project root: creating its worktree"
	if !slices.Contains(got, want) {
		t.Fatalf("progress %q does not include %q", got, want)
	}
	// The step is named once; later lines say it is still going.
	if i := slices.Index(got, want); slices.Contains(got[i+1:], want) {
		t.Errorf("progress %q names the step more than once", got)
	}
}

func TestCancelledClaimStopsItsProgress(t *testing.T) {
	fastProgress(t)
	first, _, req := pairingFixture(t)
	r := &recorder{t: t}
	first.Progress = r.say
	ctx, cancel := context.WithCancel(t.Context())
	first.beforeWorktree = func(string) {
		time.Sleep(60 * time.Millisecond) // long enough to have said what it does
		cancel()
	}
	if _, err := first.Claim(ctx, req); err == nil {
		t.Fatal("a cancelled claim succeeded")
	}
	got := r.close()
	if len(got) == 0 {
		t.Fatal("a slow checkout said nothing before it was cancelled")
	}
	time.Sleep(80 * time.Millisecond) // the recorder fails the test on a late line
	first.Progress, first.beforeWorktree = nil, nil
	if _, err := first.Claim(t.Context(), req); err != nil {
		t.Fatalf("claiming again after a cancelled claim: %v", err)
	}
}
