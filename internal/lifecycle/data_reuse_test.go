package lifecycle

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"github.com/connor981332/agent-workspace/internal/state"
)

// A recycled lane resets the data an earlier generation activated, at its first use and not before
// (#192). With emptyClaim the new work needs nothing at claim, so its claim records no setup, and the
// checkout that follows plans the generation's steps as a fresh lane's: the reset must still happen.
func TestRecycledLaneResetsOnFirstUse(t *testing.T) {
	for _, emptyClaim := range []bool{false, true} {
		t.Run(map[bool]string{false: "claim plans", true: "claim plans nothing"}[emptyClaim], func(t *testing.T) {
			c := dataWorkspace(true)
			if emptyClaim {
				delete(c.Lanes.Data, "files")
			}
			f := newRunFixture(t, c)
			if emptyClaim {
				c.Lifecycle.Prepare = nil
			}
			if err := f.run([]string{}); err != nil {
				t.Fatal(err)
			}
			if err := f.await("api"); err != nil {
				t.Fatal(err)
			}
			if f.provision["db"] != 1 || !slices.Equal(f.pooled["db"], []bool{false}) {
				t.Fatalf("generation 1: provisioned %v, pooled %v", f.provision, f.pooled)
			}
			// The provider recorded db's objects. The lane goes to the pool, and a claim takes it for
			// offline documentation work, with no project checked out, as claim.go does.
			write := func(fn func(tx *sql.Tx) error) {
				t.Helper()
				if err := f.store.Write(context.Background(), fn); err != nil {
					t.Fatal(err)
				}
			}
			write(func(tx *sql.Tx) error {
				if err := state.RecordLaneData(tx, 1, "db", "one_db"); err != nil {
					return err
				}
				f.lane.Generation, f.lane.State = 2, state.LaneClaimed
				if err := state.UpdateLane(tx, f.lane); err != nil {
					return err
				}
				if steps := LanePlan(c, true, nil, []string{}, nil); len(steps) > 0 {
					return state.PlanSetup(tx, 1, 2, true, Names(steps))
				} else if !emptyClaim {
					t.Fatal("the claim planned nothing")
				}
				return nil
			})
			if err := f.run([]string{}); err != nil {
				t.Fatalf("setup of the recycled lane: %v", err)
			}
			if f.provision["db"] != 1 {
				t.Fatalf("offline work provisioned db: %v", f.provision)
			}
			// Checking out the projects adds their steps; an empty claim's lane has no setup of this
			// generation, so they are planned as a fresh lane's.
			write(func(tx *sql.Tx) error {
				return state.AddSetupSteps(tx, 1, 2, Names(LanePlan(c, !emptyClaim, nil, nil, nil)))
			})
			if a, err := state.ActivationOf(f.store.DB(), 1, 2, "db"); err != nil || a.Ready() || !slices.Equal(a.Owned, []string{"one_db"}) {
				t.Fatalf("generation 2's db before first use: %+v, %v", a, err)
			}
			if err := f.await("api"); err != nil {
				t.Fatal(err)
			}
			if f.provision["db"] != 2 || !slices.Equal(f.pooled["db"], []bool{false, true}) {
				t.Fatalf("first use in generation 2: provisioned %v, pooled %v; want one reset", f.provision, f.pooled)
			}
			if err := f.await("api"); err != nil || f.provision["db"] != 2 {
				t.Fatalf("a second use activated db again: %v, %v", err, f.provision)
			}
		})
	}
}

func TestGenerationReused(t *testing.T) {
	f := newRunFixture(t, dataWorkspace(true))
	set := func(gen int, pooled bool) {
		if err := f.store.Write(context.Background(), func(tx *sql.Tx) error {
			return state.PlanSetup(tx, 1, gen, pooled, nil)
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		setupGen   int
		pooled     bool
		generation int
		want       bool
	}{
		{1, false, 1, false}, {2, true, 2, true}, {1, false, 2, true}, {3, false, 3, false},
	} {
		set(c.setupGen, c.pooled)
		got, err := state.GenerationReused(f.store.DB(), 1, c.generation)
		if err != nil || got != c.want {
			t.Errorf("setup %d (pooled %v), lane at %d: got %v, %v", c.setupGen, c.pooled, c.generation, got, err)
		}
	}
}
