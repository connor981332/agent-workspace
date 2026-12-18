package state

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// Statuses of a setup step.
const (
	StepPending = "pending"
	StepRunning = "running"
	StepDone    = "done"
	StepSkipped = "skipped" // an install whose stamp did not change
	StepFailed  = "failed"
	StepWaiting = "waiting" // on the human: a prerequisite is not met (detail says which)
)

// Step is one setup step of a lane, as the lifecycle journal has it.
type Step struct {
	Lane       int    `json:"lane"`
	Generation int    `json:"generation"`
	Name       string `json:"step"`
	Seq        int    `json:"seq"`
	Status     string `json:"status"`
	Detail     string `json:"detail,omitempty"`
	Log        string `json:"log,omitempty"`
	Exit       *int   `json:"exit_status,omitempty"`
	Started    string `json:"started,omitempty"`
	Ended      string `json:"ended,omitempty"`
}

// Finished reports whether a step needs no more work.
func (s Step) Finished() bool { return s.Status == StepDone || s.Status == StepSkipped }

// Setup is a lane's setup: what it set up, and the process running it, when one is.
type Setup struct {
	Lane       int
	Generation int
	FromPool   bool
	PID        int
	PIDStart   string
	Created    string
}

// PlanSetup records the steps a lane's setup runs, in order. A step that finished in this generation
// stays finished, so a retry reruns from the first incomplete step; anything else is pending again.
// Steps of earlier generations, and steps the configuration no longer has, are forgotten. A data
// step that failed, or whose activation was cut short, stays failed: only RetryActivations, for an
// explicit retry, makes it pending again (#192).
func PlanSetup(tx *sql.Tx, lane, generation int, fromPool bool, names []string) error {
	if _, err := tx.Exec(`DELETE FROM lane_steps WHERE lane = ? AND generation != ?`, lane, generation); err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, n := range names {
		keep[n] = true
	}
	existing, err := Steps(tx, lane, generation)
	if err != nil {
		return err
	}
	for _, s := range existing {
		if !keep[s.Name] {
			if _, err := tx.Exec(`DELETE FROM lane_steps WHERE lane = ? AND generation = ? AND step = ?`, lane, generation, s.Name); err != nil {
				return err
			}
		}
	}
	for i, n := range names {
		if _, err := tx.Exec(`INSERT INTO lane_steps (lane, generation, step, seq, status) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (lane, generation, step) DO UPDATE SET seq = excluded.seq,
				status = CASE WHEN status IN ('done', 'skipped') THEN status
					WHEN step LIKE 'data.%' AND status IN ('failed', 'running', 'waiting') THEN 'failed' ELSE 'pending' END,
				detail = CASE WHEN step LIKE 'data.%' AND status IN ('running', 'waiting') THEN ? ELSE detail END`,
			lane, generation, n, i, StepPending, Interrupted); err != nil {
			return err
		}
	}
	pooled := 0
	if fromPool {
		pooled = 1
	}
	_, err = tx.Exec(`INSERT INTO lane_setups (lane, generation, from_pool, created) VALUES (?, ?, ?, ?)
		ON CONFLICT (lane) DO UPDATE SET generation = excluded.generation, from_pool = excluded.from_pool,
			created = CASE WHEN generation = excluded.generation THEN created ELSE excluded.created END`,
		lane, generation, pooled, now())
	return err
}

// AddSetupSteps adds the steps of names a lane's plan does not have yet, as pending, keeping every
// recorded step as it is: a project checked out later (lazy worktrees) brings its own steps, and
// the others' results stand.
func AddSetupSteps(tx *sql.Tx, lane, generation int, names []string) error {
	for i, n := range names {
		if _, err := tx.Exec(`INSERT INTO lane_steps (lane, generation, step, seq, status) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (lane, generation, step) DO NOTHING`, lane, generation, n, i, StepPending); err != nil {
			return err
		}
	}
	return nil
}

// Steps returns a lane's steps for one generation, in order.
func Steps(q Querier, lane, generation int) ([]Step, error) {
	rows, err := q.Query(`SELECT lane, generation, step, seq, status, detail, log, exit_status, started, ended
		FROM lane_steps WHERE lane = ? AND generation = ? ORDER BY seq`, lane, generation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Step
	for rows.Next() {
		var s Step
		var exit sql.NullInt64
		if err := rows.Scan(&s.Lane, &s.Generation, &s.Name, &s.Seq, &s.Status, &s.Detail, &s.Log, &exit, &s.Started, &s.Ended); err != nil {
			return nil, err
		}
		if exit.Valid {
			v := int(exit.Int64)
			s.Exit = &v
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// StartStep records that a step is running, and where its log is.
func StartStep(tx *sql.Tx, lane, generation int, step, log string) error {
	_, err := tx.Exec(`UPDATE lane_steps SET status = ?, log = ?, detail = '', exit_status = NULL, started = ?, ended = ''
		WHERE lane = ? AND generation = ? AND step = ?`, StepRunning, log, now(), lane, generation, step)
	return err
}

// EndStep records how a step ended. exit is its exit status, or nil when it never ran to one.
func EndStep(tx *sql.Tx, lane, generation int, step, status, detail string, exit *int) error {
	_, err := tx.Exec(`UPDATE lane_steps SET status = ?, detail = ?, exit_status = ?, ended = ?
		WHERE lane = ? AND generation = ? AND step = ?`, status, detail, exit, now(), lane, generation, step)
	return err
}

// FailRunningSteps marks a lane's running and waiting steps failed, for a setup whose process has gone.
func FailRunningSteps(tx *sql.Tx, lane, generation int, detail string) error {
	_, err := tx.Exec(`UPDATE lane_steps SET status = ?, detail = ?, ended = ? WHERE lane = ? AND generation = ? AND status IN (?, ?)`,
		StepFailed, detail, now(), lane, generation, StepRunning, StepWaiting)
	return err
}

// WaitStep records that a step waits on the human, and why.
func WaitStep(tx *sql.Tx, lane, generation int, step, detail string) error {
	_, err := tx.Exec(`UPDATE lane_steps SET status = ?, detail = ? WHERE lane = ? AND generation = ? AND step = ?`,
		StepWaiting, detail, lane, generation, step)
	return err
}

// LaneSetup returns a lane's setup, or ErrNotFound.
func LaneSetup(q Querier, lane int) (Setup, error) {
	var s Setup
	var pooled int
	err := q.QueryRow(`SELECT lane, generation, from_pool, pid, pid_start, created FROM lane_setups WHERE lane = ?`, lane).
		Scan(&s.Lane, &s.Generation, &pooled, &s.PID, &s.PIDStart, &s.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	s.FromPool = pooled == 1
	return s, err
}

// GenerationReused reports whether a lane's generation came from the pool, so that data it holds
// from an earlier generation must be reset before anyone uses it (#192). A setup recorded for an
// earlier generation, or none recorded for a generation after the first, means the lane was recycled
// since, whatever its from_pool says: a claim whose plan was empty records no setup.
func GenerationReused(q Querier, lane, generation int) (bool, error) {
	s, err := LaneSetup(q, lane)
	switch {
	case errors.Is(err, ErrNotFound):
		return generation > 1, nil
	case err != nil:
		return false, err
	case s.Generation == generation:
		return s.FromPool, nil
	}
	return s.Generation < generation, nil
}

// SetSetupRunner records the process running a lane's setup. PID 0 records that none is.
func SetSetupRunner(tx *sql.Tx, lane, pid int, start string) error {
	_, err := tx.Exec(`UPDATE lane_setups SET pid = ?, pid_start = ? WHERE lane = ?`, pid, start, lane)
	return err
}

// ForgetSetup removes a lane's setup and its steps, when the lane is destroyed.
func ForgetSetup(tx *sql.Tx, lane int) error {
	if _, err := tx.Exec(`DELETE FROM lane_steps WHERE lane = ?`, lane); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM lane_setups WHERE lane = ?`, lane)
	return err
}

// ActiveSetups returns the setups that have a process, or whose lane is still setting up.
func ActiveSetups(q Querier) ([]Setup, error) {
	rows, err := q.Query(`SELECT s.lane, s.generation, s.from_pool, s.pid, s.pid_start, s.created
		FROM lane_setups s JOIN lanes l ON l.number = s.lane WHERE s.pid > 0 OR l.state = ?`, LaneSettingUp)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Setup
	for rows.Next() {
		var s Setup
		var pooled int
		if err := rows.Scan(&s.Lane, &s.Generation, &pooled, &s.PID, &s.PIDStart, &s.Created); err != nil {
			return nil, err
		}
		s.FromPool = pooled == 1
		out = append(out, s)
	}
	return out, rows.Err()
}

// Age is how long ago the setup was recorded, for a setup whose process has not started.
func (s Setup) Age() time.Duration {
	t, err := time.Parse(time.RFC3339Nano, s.Created)
	if err != nil {
		return 0
	}
	return time.Since(t)
}

// RecordLaneData records an object as belonging to a lane.
func RecordLaneData(tx *sql.Tx, lane int, data, object string) error {
	_, err := tx.Exec(`INSERT INTO lane_data (lane, data, object) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, lane, data, object)
	return err
}

// ForgetLaneData removes an object's record, once the object has gone.
func ForgetLaneData(tx *sql.Tx, lane int, data, object string) error {
	_, err := tx.Exec(`DELETE FROM lane_data WHERE lane = ? AND data = ? AND object = ?`, lane, data, object)
	return err
}

// LaneData returns what is recorded as a lane's, for one data block.
func LaneData(q Querier, lane int, data string) ([]string, error) {
	return queryStrings(q, `SELECT object FROM lane_data WHERE lane = ? AND data = ? ORDER BY object`, lane, data)
}

// OtherLanesData returns what is recorded as any other lane's, for one data block.
func OtherLanesData(q Querier, lane int, data string) ([]string, error) {
	return queryStrings(q, `SELECT object FROM lane_data WHERE lane != ? AND data = ? ORDER BY object`, lane, data)
}

func queryStrings(q Querier, query string, args ...any) ([]string, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Snapshot is a named copy of one data block. Names are shared across the workspace.
type Snapshot struct {
	Data    string   `json:"data"`
	Name    string   `json:"name"`
	Lane    int      `json:"lane"`
	Objects []string `json:"objects"`
	Created string   `json:"created"`
	// Membership says whether the snapshot holds the block's data: SnapshotMember,
	// SnapshotAbsent, SnapshotPending or SnapshotLegacy.
	Membership string `json:"membership"`
}

const (
	// SnapshotMember is a block the snapshot copied: Objects hold its data.
	SnapshotMember = "member"
	// SnapshotAbsent is a block that was not ready in the lane when the snapshot was taken, so it
	// has no copy, and a restore leaves it as it is.
	SnapshotAbsent = "absent"
	// SnapshotPending is a block being copied, or whose copy failed and could not be removed:
	// Objects are what is known to exist. A snapshot with one is never restored.
	SnapshotPending = "pending"
	// SnapshotLegacy is a block copied before membership was recorded. It is restored as a
	// member, but which other blocks the snapshot left out is unknown.
	SnapshotLegacy = "legacy"
)

// Represented reports whether the snapshot holds a copy of the block's data.
func (s Snapshot) Represented() bool {
	return s.Membership == SnapshotMember || s.Membership == SnapshotLegacy
}

// RecordSnapshot records a snapshot's block, as a member unless Membership says otherwise.
func RecordSnapshot(tx *sql.Tx, s Snapshot) error {
	if s.Membership == "" {
		s.Membership = SnapshotMember
	}
	if s.Objects == nil {
		s.Objects = []string{}
	}
	objects, err := json.Marshal(s.Objects)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO snapshots (data, name, lane, objects, created, membership) VALUES (?, ?, ?, ?, ?, ?)`,
		s.Data, s.Name, s.Lane, string(objects), now(), s.Membership)
	return err
}

// SetSnapshot records what a snapshot holds of a block it has a record of.
func SetSnapshot(tx *sql.Tx, data, name, membership string, objects []string) error {
	if objects == nil {
		objects = []string{}
	}
	b, err := json.Marshal(objects)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE snapshots SET membership = ?, objects = ? WHERE data = ? AND name = ?`, membership, string(b), data, name)
	return err
}

// ForgetSnapshot removes a snapshot's record of a block, once its objects are gone.
func ForgetSnapshot(tx *sql.Tx, data, name string) error {
	_, err := tx.Exec(`DELETE FROM snapshots WHERE data = ? AND name = ?`, data, name)
	return err
}

// SnapshotByName returns a snapshot, or ErrNotFound.
func SnapshotByName(q Querier, data, name string) (Snapshot, error) {
	s := Snapshot{Data: data, Name: name}
	var objects string
	err := q.QueryRow(`SELECT lane, objects, created, membership FROM snapshots WHERE data = ? AND name = ?`, data, name).
		Scan(&s.Lane, &objects, &s.Created, &s.Membership)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal([]byte(objects), &s.Objects)
}

// SnapshotNamed returns every block's record of one snapshot, by data name.
func SnapshotNamed(q Querier, name string) ([]Snapshot, error) {
	all, err := Snapshots(q)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(s Snapshot) bool { return s.Name != name }), nil
}

// Snapshots lists every snapshot.
func Snapshots(q Querier) ([]Snapshot, error) {
	rows, err := q.Query(`SELECT data, name, lane, objects, created, membership FROM snapshots ORDER BY name, data`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Snapshot{}
	for rows.Next() {
		var s Snapshot
		var objects string
		if err := rows.Scan(&s.Data, &s.Name, &s.Lane, &objects, &s.Created, &s.Membership); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(objects), &s.Objects); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
