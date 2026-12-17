package lanes

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

func pairingFixture(t *testing.T) (*Manager, *Manager, ClaimRequest) {
	t.Helper()
	owner := t.TempDir()
	g := run.In(owner)
	git := func(args ...string) {
		t.Helper()
		if _, err := g.Run(t.Context(), args...); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	git("-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "base")
	dir := t.TempDir()
	open := func() *state.Store {
		t.Helper()
		store, err := state.Open(dir, state.ReadWrite)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		return store
	}
	cfg := &config.Config{
		Lanes:    config.Lanes{Max: 4, BranchPrefix: "aw/"},
		User:     config.User{OwnerSessions: "pair"},
		Projects: map[string]*config.Project{"root": {Directory: "."}},
	}
	ws := &workspace.Workspace{Owner: owner}
	return New(Deps{WS: ws, Cfg: cfg, Store: open()}),
		New(Deps{WS: ws, Cfg: cfg, Store: open()}),
		ClaimRequest{Purpose: "first claim", Who: sessions.Identity{Harness: "codex", Session: "pairing-race"}}
}

func grantPairForTest(t *testing.T, store *state.Store, who sessions.Identity) {
	t.Helper()
	err := store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := state.SaveSession(tx, state.Session{
			Harness: who.Harness, HarnessSession: who.Session, Pair: true, State: state.SessionActive,
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func checkPaired(t *testing.T, store *state.Store, who sessions.Identity) {
	t.Helper()
	s, err := state.SessionByHarnessID(store.DB(), who.Harness, who.Session)
	if err != nil || !s.Pair || s.Lane != 0 {
		t.Fatalf("session = %+v, %v; want paired with no lane", s, err)
	}
}

func TestPairingSupersedesAttachBeforeReservation(t *testing.T) {
	for _, renewed := range []bool{false, true} {
		name := "first grant"
		if renewed {
			name = "renewed grant"
		}
		t.Run(name, func(t *testing.T) {
			first, human, req := pairingFixture(t)
			if renewed {
				grantPairForTest(t, human.Store, req.Who)
			}
			planned, resume := make(chan struct{}), make(chan struct{})
			result := make(chan error, 1)
			first.beforeReserve = func() {
				close(planned)
				<-resume
			}
			go func() {
				_, err := first.Claim(t.Context(), req)
				result <- err
			}()
			<-planned
			grantPairForTest(t, human.Store, req.Who)
			close(resume)
			err := <-result
			var changed errAttachSuperseded
			if !errors.As(err, &changed) || !changed.paired {
				t.Fatalf("attach = %v; want newer paired outcome", err)
			}
			checkPaired(t, human.Store, req.Who)
			if ls, err := state.Lanes(human.Store.DB()); err != nil || len(ls) != 0 {
				t.Fatalf("lanes = %+v, %v; want no allocations", ls, err)
			}
			if _, err := os.Stat(first.Root(1)); !os.IsNotExist(err) {
				t.Fatalf("stale attach left a worktree: %v", err)
			}
			// Under default pairing a new attach intentionally changes scope.
			if c, err := human.Claim(t.Context(), req); err != nil || c.Lane.Number != 1 {
				t.Fatalf("intentional attach = %+v, %v", c, err)
			}
		})
	}
}

func TestPairingSurvivesCanceledBuild(t *testing.T) {
	first, human, req := pairingFixture(t)
	other, err := human.Claim(t.Context(), ClaimRequest{Purpose: "unrelated"})
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(other.Root, "work.txt")
	if err := os.WriteFile(work, []byte("keep this work"), 0o600); err != nil {
		t.Fatal(err)
	}
	building, resume := make(chan struct{}), make(chan struct{})
	first.Progress = func(msg string) {
		if strings.HasSuffix(msg, ": creating its worktree") {
			close(building)
			<-resume
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := first.Claim(ctx, req)
		result <- err
	}()
	<-building
	grantPairForTest(t, human.Store, req.Who)
	cancel()
	close(resume)
	if err := <-result; err == nil {
		t.Fatal("canceled attach succeeded")
	}
	checkPaired(t, human.Store, req.Who)
	if ls, err := state.Lanes(human.Store.DB()); err != nil || len(ls) != 1 || ls[0].Number != other.Lane.Number {
		t.Fatalf("lanes = %+v, %v; want only the unrelated lane", ls, err)
	}
	if b, err := os.ReadFile(work); err != nil || string(b) != "keep this work" {
		t.Fatalf("unrelated worktree changed: %q, %v", b, err)
	}
}

func TestFailedBuildCannotDetachNewerClaim(t *testing.T) {
	first, human, req := pairingFixture(t)
	building, resume := make(chan struct{}), make(chan struct{})
	first.Progress = func(msg string) {
		if strings.HasSuffix(msg, ": creating its worktree") {
			close(building)
			<-resume
		}
	}
	result := make(chan error, 1)
	go func() {
		_, err := first.Claim(t.Context(), req)
		result <- err
	}()
	<-building
	grantPairForTest(t, human.Store, req.Who)
	newer := req
	newer.Purpose = "second claim"
	c, err := human.Claim(t.Context(), newer)
	if err != nil {
		close(resume)
		t.Fatal(err)
	}
	// A pre-existing branch keeps the pending worktree add from succeeding.
	g := run.In(first.WS.Owner)
	if _, err := g.Run(t.Context(), "branch", "aw/first-claim"); err != nil {
		close(resume)
		t.Fatal(err)
	}
	close(resume)
	if err := <-result; err == nil {
		t.Fatal("expected build failure")
	}
	s, err := state.SessionByHarnessID(human.Store.DB(), req.Who.Harness, req.Who.Session)
	if err != nil || !s.InLane(c.Lane) {
		t.Fatalf("newer attachment was lost: %+v, %v", s, err)
	}
	if ls, err := state.Lanes(human.Store.DB()); err != nil || len(ls) != 1 || ls[0].Number != c.Lane.Number {
		t.Fatalf("lanes = %+v, %v; want only the newer claim", ls, err)
	}
	if _, err := g.Run(t.Context(), "show-ref", "--verify", "refs/heads/aw/first-claim"); err != nil {
		t.Fatalf("rollback removed a branch it did not create: %v", err)
	}
}

func TestDuplicateAttachReusesConcurrentReservation(t *testing.T) {
	first, second, req := pairingFixture(t)
	planned, resume := make(chan struct{}), make(chan struct{})
	first.beforeReserve = func() {
		close(planned)
		<-resume
	}
	type result struct {
		c   *Claimed
		err error
	}
	done := make(chan result, 1)
	go func() {
		c, err := first.Claim(t.Context(), req)
		done <- result{c, err}
	}()
	<-planned
	c, err := second.Claim(t.Context(), req)
	close(resume)
	dup := <-done
	if err != nil || dup.err != nil || !dup.c.Reused || !sameAllocation(dup.c.Lane, c.Lane) {
		t.Fatalf("duplicate attach = %+v, %v; other attach = %+v, %v", dup.c, dup.err, c, err)
	}
	if ls, err := state.Lanes(second.Store.DB()); err != nil || len(ls) != 1 {
		t.Fatalf("lanes = %+v, %v; want one allocation", ls, err)
	}
}

// A reservation already committed when the grant arrives still has to finish recording the
// worktrees. The claimant and anyone waiting to reuse it must both yield to the grant.
func TestPairingSupersedesBuildAndReuse(t *testing.T) {
	first, human, req := pairingFixture(t)
	building, resume := make(chan struct{}), make(chan struct{})
	first.Progress = func(msg string) {
		if strings.HasSuffix(msg, ": creating its worktree") {
			close(building)
			<-resume
		}
	}
	result := make(chan error, 1)
	go func() {
		_, err := first.Claim(t.Context(), req)
		result <- err
	}()
	select {
	case <-building:
	case err := <-result:
		t.Fatalf("build never reached barrier: %v", err)
	}
	decision, decisionErr := human.sessionDecision(human.Store.DB(), req.Who)
	s, sessionErr := state.SessionByHarnessID(human.Store.DB(), req.Who.Harness, req.Who.Session)
	l, laneErr := state.LaneByNumber(human.Store.DB(), 1)
	grantPairForTest(t, human.Store, req.Who)
	close(resume)
	err := <-result
	if lookupErr := errors.Join(decisionErr, sessionErr, laneErr); lookupErr != nil {
		t.Fatal(lookupErr)
	}
	var changed errAttachSuperseded
	if !errors.As(err, &changed) || !changed.paired {
		t.Fatalf("build returned %v; want newer paired outcome", err)
	}
	if _, err := human.waitBuilt(t.Context(), req.Who, decision, s, l); !errors.As(err, &changed) || !changed.paired {
		t.Fatalf("reuse returned %v; want newer paired outcome", err)
	}
	checkPaired(t, human.Store, req.Who)
	l, err = state.LaneByNumber(human.Store.DB(), 1)
	if err != nil || l.State != state.LaneClaimed {
		t.Fatalf("built worktrees should be recorded with the reservation closed: %+v, %v", l, err)
	}
}

func TestAttachIgnoresSessionActivityAndAdoptsCanonicalID(t *testing.T) {
	first, second, req := pairingFixture(t)
	grantPairForTest(t, second.Store, req.Who)
	s, err := state.SessionByHarnessID(second.Store.DB(), req.Who.Harness, req.Who.Session)
	if err != nil {
		t.Fatal(err)
	}
	planned, resume := make(chan struct{}), make(chan struct{})
	first.beforeReserve = func() {
		close(planned)
		<-resume
	}
	result := make(chan error, 1)
	go func() {
		_, err := first.Claim(t.Context(), req)
		result <- err
	}()
	select {
	case <-planned:
	case err := <-result:
		t.Fatalf("attach never reached barrier: %v", err)
	}
	err = state.RecordSessionIdentity(filepath.Dir(second.Store.Path()), s.ID, "adopted", 123, "start", true)
	close(resume)
	if claimErr := <-result; err != nil || claimErr != nil {
		t.Fatalf("record identity: %v; attach: %v", err, claimErr)
	}
	rec, err := state.SessionByHarnessID(second.Store.DB(), req.Who.Harness, "adopted")
	if err != nil || rec.ID != s.ID || rec.Pair || rec.Lane != 1 {
		t.Fatalf("canonical session = %+v, %v; want attached original record", rec, err)
	}
	if all, err := state.Sessions(second.Store.DB()); err != nil || len(all) != 1 {
		t.Fatalf("alias created a second session: %+v, %v", all, err)
	}
}

// A failed claim against a warm lane restores the pool's detached tip and preserves the
// existing branch chosen by --branch as well as the human's newer grant.
func TestPairingSurvivesFailedWarmBuild(t *testing.T) {
	first, human, req := pairingFixture(t)
	g := run.In(first.WS.Owner)
	git := func(args ...string) string {
		t.Helper()
		out, err := g.Line(t.Context(), args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	base := git("rev-parse", "HEAD")
	git("switch", "-c", "aw/existing")
	if err := os.WriteFile(filepath.Join(first.WS.Owner, ".aw"), []byte("blocks the lane owner pointer"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", ".aw")
	git("-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "block lane setup")
	tip := git("rev-parse", "HEAD")
	git("switch", "main")
	git("worktree", "add", "--detach", first.Root(1), base)
	err := human.Store.Write(t.Context(), func(tx *sql.Tx) error {
		l := state.Lane{Number: 1, State: state.LanePool, Generation: 1, Created: state.Now()}
		if err := state.InsertLane(tx, l); err != nil {
			return err
		}
		return state.SetLaneRepos(tx, 1, []state.LaneRepo{{Lane: 1, Project: "root", Path: first.Root(1), BaseSHA: base}})
	})
	if err != nil {
		t.Fatal(err)
	}
	building, resume := make(chan struct{}), make(chan struct{})
	first.Progress = func(msg string) {
		if strings.HasSuffix(msg, ": creating its worktree") {
			close(building)
			<-resume
		}
	}
	req.Branch = "aw/existing"
	result := make(chan error, 1)
	go func() {
		_, err := first.Claim(t.Context(), req)
		result <- err
	}()
	select {
	case <-building:
	case err := <-result:
		t.Fatalf("warm build never reached barrier: %v", err)
	}
	grantPairForTest(t, human.Store, req.Who)
	close(resume)
	if err := <-result; err == nil {
		t.Fatal("expected materialization to fail")
	}
	checkPaired(t, human.Store, req.Who)
	l, err := state.LaneByNumber(human.Store.DB(), 1)
	if err != nil || l.State != state.LanePool || l.Generation != 2 {
		t.Fatalf("warm reservation not returned to the pool: %+v, %v", l, err)
	}
	if got := git("-C", first.Root(1), "rev-parse", "HEAD"); got != base {
		t.Fatalf("pooled worktree is at %s; want %s", got, base)
	}
	if got := git("rev-parse", "refs/heads/aw/existing"); got != tip {
		t.Fatalf("existing branch changed to %s; want %s", got, tip)
	}
}
