package state

import (
	"database/sql"
	"errors"
	"strings"
)

// Activation of a data block (#192): whether one generation of a lane has its data ready, and who
// is making it so. It needs no table of its own. Each fact already has a record:
//
//   - Readiness is the lane's step "data.<name>" for the generation (lane_steps). Pending covers
//     both a block waiting for its first use (deferred) and one a setup has yet to reach: which of
//     the two is configuration, not state. Running, done and failed mean what they say.
//   - Who activates is the process running the lane's setup (lane_setups), which one lane has at
//     most one of. Claiming an activation takes it, in the same transaction that starts the step.
//   - What aw must eventually clean up is lane_data, which has no generation and no status: an
//     object a provider made is the lane's until it is deleted, whether the activation that made
//     it finished, failed, was interrupted or belongs to an earlier generation.
//
// Readiness never follows from ownership, so legacy data recorded without a step for the current
// generation is owned but not ready. No operation holds a transaction while a provider runs: a
// caller claims, runs the provider, then completes.

// ErrStale says an activation no longer belongs to the caller: its lane is gone or has moved to
// another generation, or another process has taken the lane's setup. What it would have recorded
// must not be.
var ErrStale = errors.New("the lane's activation has moved on")

// Interrupted is why an activation whose process stopped before it finished failed.
const Interrupted = "interrupted: the process activating it stopped before it finished"

// ActivationUnplanned is an activation whose step the generation has not planned.
const ActivationUnplanned = ""

// Owner is a process: its ID, and its start time, which tells it from a later process with the
// same ID.
type Owner struct {
	PID   int
	Start string
}

// Activation is what one generation of a lane has of one data block.
type Activation struct {
	Lane       int
	Generation int
	Data       string
	// Status is the step's: StepPending, StepRunning, StepDone, StepFailed, or ActivationUnplanned.
	Status string
	Detail string
	// Holder is the process running the lane's setup, when one is recorded.
	Holder Owner
	// Owned is every object recorded as the lane's for the block, whatever Status says: what
	// cleanup acts on.
	Owned []string
}

// Ready reports whether the block's data may be used.
func (a Activation) Ready() bool { return a.Status == StepDone }

// DataStep is the setup step that activates data block name.
func DataStep(name string) string { return "data." + name }

// ActivationOf returns a lane's activation of one data block in one generation, for a caller
// deciding whether to claim it or waiting for its holder.
func ActivationOf(q Querier, lane, generation int, data string) (Activation, error) {
	a := Activation{Lane: lane, Generation: generation, Data: data}
	err := q.QueryRow(`SELECT status, detail FROM lane_steps WHERE lane = ? AND generation = ? AND step = ?`,
		lane, generation, DataStep(data)).Scan(&a.Status, &a.Detail)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return a, err
	}
	if s, err := LaneSetup(q, lane); err == nil && s.Generation == generation && s.PID > 0 {
		a.Holder = Owner{s.PID, s.PIDStart}
	} else if err != nil && !errors.Is(err, ErrNotFound) {
		return a, err
	}
	a.Owned, err = LaneData(q, lane, data)
	return a, err
}

// Claim is a request to activate a lane's data block.
type Claim struct {
	Lane, Generation int
	Data             string
	Owner            Owner
	// Retry runs a failed or interrupted activation again: only an explicit retry does.
	Retry bool
	// Live says whether a recorded holder is still running.
	Live func(Owner) bool
	// Log is where the attempt's output goes.
	Log string
}

// ClaimActivation decides, in one write transaction, who activates a lane's data block. It reports
// claimed when the caller now holds the lane's setup and the step is running for it; the caller
// then runs the provider outside any transaction and calls CompleteActivation. Otherwise the
// returned activation says why not:
//
//   - done: the data is ready, and nothing need run;
//   - failed: an earlier attempt failed, or was interrupted (its holder is gone), and only an
//     explicit retry (Retry) runs it again;
//   - pending or running with a live Holder other than me: another process has the lane's setup,
//     and the caller waits for it and looks again.
//
// ErrStale means the lane is gone or its
// generation is not generation; ErrNotFound that the generation has no such step.
func ClaimActivation(tx *sql.Tx, c Claim) (Activation, bool, error) {
	lane, generation, data, me := c.Lane, c.Generation, c.Data, c.Owner
	if err := currentGeneration(tx, lane, generation); err != nil {
		return Activation{}, false, err
	}
	a, err := ActivationOf(tx, lane, generation, data)
	if err != nil {
		return a, false, err
	}
	if a.Status == ActivationUnplanned {
		return a, false, ErrNotFound
	}
	mine := a.Holder == me
	other := a.Holder.PID > 0 && !mine && c.Live(a.Holder)
	switch {
	case a.Status == StepDone || a.Status == StepSkipped:
		return a, false, nil
	case other:
		return a, false, nil
	case a.Status == StepRunning || a.Status == StepWaiting:
		if mine {
			return a, false, nil // already this process's
		}
		// Its holder is gone: the attempt was interrupted, and what it made stays recorded.
		a.Status, a.Detail = StepFailed, Interrupted
		if err := EndStep(tx, lane, generation, DataStep(data), a.Status, a.Detail, nil); err != nil {
			return a, false, err
		}
		if err := SetSetupRunner(tx, lane, 0, ""); err != nil {
			return a, false, err
		}
		a.Holder = Owner{}
		if !c.Retry {
			return a, false, nil
		}
	case a.Status == StepFailed && !c.Retry:
		return a, false, nil
	}
	if err := SetSetupRunner(tx, lane, me.PID, me.Start); err != nil {
		return a, false, err
	}
	if err := StartStep(tx, lane, generation, DataStep(data), c.Log); err != nil {
		return a, false, err
	}
	a.Status, a.Detail, a.Holder = StepRunning, "", me
	return a, true, nil
}

// CompleteActivation records how a claimed activation ended: StepDone, or StepFailed with why. It
// applies only while the caller still holds it, and returns ErrStale otherwise (the lane was
// recycled or destroyed, or the attempt was declared interrupted and taken over), recording
// nothing. Objects the provider recorded meanwhile stay the lane's either way.
func CompleteActivation(tx *sql.Tx, lane, generation int, data string, me Owner, status, detail string) error {
	if status != StepDone && status != StepFailed {
		return errors.New("an activation ends done or failed, not " + status)
	}
	if err := currentGeneration(tx, lane, generation); err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE lane_steps SET status = ?, detail = ?, exit_status = NULL, ended = ?
		WHERE lane = ? AND generation = ? AND step = ? AND status = ?
		AND EXISTS (SELECT 1 FROM lane_setups WHERE lane = ? AND generation = ? AND pid = ? AND pid_start = ?)`,
		status, detail, now(), lane, generation, DataStep(data), StepRunning, lane, generation, me.PID, me.Start)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		if err == nil {
			err = ErrStale
		}
		return err
	}
	return nil
}

// Activations returns every data block a lane's generation has planned, by name, and those it owns
// objects of without a plan (legacy or earlier-generation data), so that a caller accounts for
// both readiness and retained ownership.
func Activations(q Querier, lane, generation int) (map[string]Activation, error) {
	names, err := queryStrings(q, `SELECT substr(step, 6) FROM lane_steps WHERE lane = ? AND generation = ? AND step LIKE 'data.%'
		UNION SELECT data FROM lane_data WHERE lane = ?`, lane, generation, lane)
	if err != nil {
		return nil, err
	}
	out := map[string]Activation{}
	for _, n := range names {
		if strings.TrimSpace(n) == "" {
			continue
		}
		a, err := ActivationOf(q, lane, generation, n)
		if err != nil {
			return nil, err
		}
		out[n] = a
	}
	return out, nil
}

// currentGeneration returns ErrStale unless the lane exists at generation.
func currentGeneration(q Querier, lane, generation int) error {
	var g int
	err := q.QueryRow(`SELECT generation FROM lanes WHERE number = ?`, lane).Scan(&g)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && g != generation) {
		return ErrStale
	}
	return err
}

// RetryActivations makes a generation's failed data steps pending again, for an explicit retry (aw
// setup <lane>). PlanSetup keeps them failed, so that no other setup, such as a lazy first use of
// an unrelated project, restarts a failed activation.
func RetryActivations(tx *sql.Tx, lane, generation int) error {
	_, err := tx.Exec(`UPDATE lane_steps SET status = ?, detail = '' WHERE lane = ? AND generation = ? AND step LIKE 'data.%' AND status = ?`,
		StepPending, lane, generation, StepFailed)
	return err
}

// Holds returns ErrStale unless me still holds the setup of the lane's generation: a process whose
// setup was taken over, or whose lane moved to another generation, records nothing more.
func Holds(q Querier, lane, generation int, me Owner) error {
	if err := currentGeneration(q, lane, generation); err != nil {
		return err
	}
	s, err := LaneSetup(q, lane)
	if errors.Is(err, ErrNotFound) {
		return ErrStale
	}
	if err != nil {
		return err
	}
	if s.Generation != generation || s.PID != me.PID || s.PIDStart != me.Start {
		return ErrStale
	}
	return nil
}
