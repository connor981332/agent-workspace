package state

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/connor981332/agent-workspace/internal/platform"
)

// Lane states (lifecycle.md, "States").
const (
	LaneClaiming   = "claiming" // reserved; its worktrees are being created
	LanePool       = "pool"
	LaneSettingUp  = "setting-up"
	LaneClaimed    = "claimed" // in use; what it is doing is worked out (lanes.Derive)
	LaneIncomplete = "incomplete"
	LaneParked     = "parked"
)

// Session homes: the scope a session started with, which aw detach returns it to.
const (
	HomeUnattached = "unattached"
	HomePair       = "pair"
	HomeLane       = "lane"
)

// Lane is one row of lanes.
type Lane struct {
	Number     int    `json:"number"`
	Name       string `json:"name"`
	Purpose    string `json:"purpose"`
	State      string `json:"state"`
	Generation int    `json:"generation"`
	Created    string `json:"created"`
	Claimed    string `json:"claimed,omitempty"`
	Updated    string `json:"updated"`
	Pooled     string `json:"pooled,omitempty"`
	Role       string `json:"role,omitempty"` // the team role the lane's sessions work under, if any
}

// LaneRepo is a lane's worktree of one repository. Project is "" for the workspace repository in
// a multi-repository workspace.
type LaneRepo struct {
	Lane    int    `json:"lane"`
	Project string `json:"project"`
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	BaseRef string `json:"base_ref"`
	BaseSHA string `json:"base_sha"`
	// Published is the remote branch aw push --as pushed Branch to, or "" when it has the same name.
	Published string `json:"published,omitempty"`
	// Others are the other branches the lane made in this repository.
	Others []LaneBranch `json:"other_branches,omitempty"`
}

// LaneBranch is a branch a lane made besides the one aw gave it.
type LaneBranch struct {
	Branch    string `json:"branch"`
	Published string `json:"published,omitempty"`
	// Gone is one the lane deleted or renamed. Its name is kept to recognize the renamed branch by: a
	// branch someone makes under it later is not the lane's.
	Gone bool `json:"gone,omitempty"`
}

// Owned is the repository once for each branch the lane has in it, aw's own first, with Branch and
// Published set to that branch's. A repository with no branch yet has none.
func (r LaneRepo) Owned() []LaneRepo {
	if r.Branch == "" {
		return nil
	}
	others := r.Others
	r.Others = nil
	out := []LaneRepo{r}
	for _, b := range others {
		if !b.Gone && b.Branch != r.Branch {
			one := r
			one.Branch, one.Published = b.Branch, b.Published
			out = append(out, one)
		}
	}
	return out
}

// On is the repository with Branch and Published set to the branch given, if the lane owns it.
func (r LaneRepo) On(branch string) (LaneRepo, bool) {
	for _, o := range r.Owned() {
		if o.Branch == branch {
			return o, true
		}
	}
	return LaneRepo{}, false
}

// Record is what is recorded of a branch of the lane's, one that is gone included.
func (r LaneRepo) Record(branch string) (LaneBranch, bool) {
	if branch != "" && branch == r.Branch {
		return LaneBranch{Branch: r.Branch, Published: r.Published}, true
	}
	for _, b := range r.Others {
		if b.Branch == branch {
			return b, true
		}
	}
	return LaneBranch{}, false
}

// RemoteBranch is the name the lane's branch has on the remote: what a forge knows it by.
func (r LaneRepo) RemoteBranch() string {
	if r.Published != "" {
		return r.Published
	}
	return r.Branch
}

// Session is one harness session.
type Session struct {
	ID             int    `json:"id"`
	Harness        string `json:"harness"`
	HarnessSession string `json:"harness_session"`
	Lane           int    `json:"lane,omitempty"`
	LaneGeneration int    `json:"lane_generation,omitempty"`
	Purpose        string `json:"purpose"`
	State          string `json:"state"`
	Started        string `json:"started"`
	LastActivity   string `json:"last_activity"`
	PID            int    `json:"pid,omitempty"`
	PIDStart       string `json:"pid_start,omitempty"`
	// Pair is a pair session the human granted, in the owner checkout, with no lane (R60). One that is
	// paired only by default has no mark: sessions.Paired decides.
	Pair bool `json:"pair,omitempty"`
	// Home is the scope it started with: HomeUnattached, HomePair or HomeLane.
	Home string `json:"home"`
	// Released is when it stopped holding its lane (aw detach, aw finish, a re-pair), or "".
	Released string `json:"released,omitempty"`
	// Waiting is what its last tool call asked the human, until its next one, or "".
	Waiting string `json:"waiting,omitempty"`
	// Joined are the processes that joined after it started (session_processes).
	Joined []Process `json:"joined,omitempty"`
}

// Holds reports whether the session holds lane l now: it is attached to this generation of the
// lane, has not released it, and is running (docs/spec/sessions.md, "Two separate things").
func (s Session) Holds(l Lane) bool {
	return !s.Pair && s.Lane == l.Number && s.LaneGeneration == l.Generation && s.Released == "" &&
		s.State == SessionActive && s.Alive()
}

// InLane reports whether the session's scope is lane l: it holds it, or it started there. A
// session that came to a lane from elsewhere returns to its home when it releases the lane.
func (s Session) InLane(l Lane) bool {
	return !s.Pair && s.Lane == l.Number && s.LaneGeneration == l.Generation && (s.Released == "" || s.Home == HomeLane)
}

// Process is one process of a session: its PID and start identity.
type Process struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
}

// Processes are all the session's known processes.
func (s Session) Processes() []Process {
	out := slices.Clone(s.Joined)
	if s.PID > 0 {
		out = append(out, Process{s.PID, s.PIDStart})
	}
	return out
}

// Has reports whether this exact process already belongs to the session.
func (s Session) Has(pid int, start string) bool {
	return slices.Contains(s.Processes(), Process{pid, start})
}

// Alive reports whether any of a session's processes is still running. With none recorded, or one
// that cannot be checked, it counts as alive: unknown means protected.
func (s Session) Alive() bool {
	procs := s.Processes()
	if len(procs) == 0 {
		return true
	}
	return slices.ContainsFunc(procs, func(p Process) bool { return platform.SessionAlive(p.PID, p.Start) })
}

func loadJoined(q Querier, sessions []*Session) error {
	if len(sessions) == 0 {
		return nil
	}
	byID := map[int]*Session{}
	for _, s := range sessions {
		byID[s.ID] = s
	}
	rows, err := q.Query(`SELECT session, pid, pid_start FROM session_processes ORDER BY rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var p Process
		if err := rows.Scan(&id, &p.PID, &p.Start); err != nil {
			return err
		}
		if s := byID[id]; s != nil {
			s.Joined = append(s.Joined, p)
		}
	}
	return rows.Err()
}

// JoinSession adds a process to a session and makes the session active again.
func JoinSession(tx *sql.Tx, id, pid int, start string) error {
	if err := claimProcess(tx, id, pid, start); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO session_processes (session, pid, pid_start) VALUES (?, ?, ?)`, id, pid, start); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE sessions SET state = ?, last_activity = ? WHERE id = ?`, SessionActive, now(), id)
	return err
}

// ActivateSession marks a session as running again.
func ActivateSession(tx *sql.Tx, id int) error {
	_, err := tx.Exec(`UPDATE sessions SET state = ?, last_activity = ? WHERE id = ?`, SessionActive, now(), id)
	return err
}

// InterruptSession marks a session as no longer running.
func InterruptSession(tx *sql.Tx, id int) error {
	_, err := tx.Exec(`UPDATE sessions SET state = ? WHERE id = ?`, SessionInterrupted, id)
	return err
}

// Session states.
const (
	SessionActive      = "active"
	SessionInterrupted = "interrupted"
	SessionEnded       = "ended"
)

// Querier is *sql.DB or *sql.Tx.
type Querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

const laneColumns = `number, coalesce(name, ''), purpose, state, generation, created, coalesce(claimed, ''), updated, coalesce(pooled, ''), role`

func scanLane(row interface{ Scan(...any) error }) (Lane, error) {
	var l Lane
	err := row.Scan(&l.Number, &l.Name, &l.Purpose, &l.State, &l.Generation, &l.Created, &l.Claimed, &l.Updated, &l.Pooled, &l.Role)
	return l, err
}

// Lanes returns every lane, by number.
func Lanes(q Querier) ([]Lane, error) {
	rows, err := q.Query(`SELECT ` + laneColumns + ` FROM lanes ORDER BY number`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Lane
	for rows.Next() {
		l, err := scanLane(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ErrNotFound means no such record.
var ErrNotFound = errors.New("not found")

// LaneByNumber returns one lane.
func LaneByNumber(q Querier, n int) (Lane, error) {
	l, err := scanLane(q.QueryRow(`SELECT `+laneColumns+` FROM lanes WHERE number = ?`, n))
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	return l, err
}

// LaneByName returns the lane currently called name.
func LaneByName(q Querier, name string) (Lane, error) {
	l, err := scanLane(q.QueryRow(`SELECT `+laneColumns+` FROM lanes WHERE name = ?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	return l, err
}

// InsertLane adds a lane.
func InsertLane(tx *sql.Tx, l Lane) error {
	_, err := tx.Exec(`INSERT INTO lanes (number, name, purpose, state, generation, created, claimed, updated, pooled)
		VALUES (?, nullif(?, ''), ?, ?, ?, ?, nullif(?, ''), ?, nullif(?, ''))`,
		l.Number, l.Name, l.Purpose, l.State, l.Generation, l.Created, l.Claimed, l.Updated, l.Pooled)
	return err
}

// UpdateLane writes every column of a lane.
func UpdateLane(tx *sql.Tx, l Lane) error {
	res, err := tx.Exec(`UPDATE lanes SET name = nullif(?, ''), purpose = ?, state = ?, generation = ?, claimed = nullif(?, ''),
		updated = ?, pooled = nullif(?, '') WHERE number = ?`,
		l.Name, l.Purpose, l.State, l.Generation, l.Claimed, l.Updated, l.Pooled, l.Number)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("lane %02d: %w", l.Number, ErrNotFound)
	}
	return nil
}

// DeleteLane removes a lane and its repositories.
func DeleteLane(tx *sql.Tx, n int) error {
	_, err := tx.Exec(`DELETE FROM lanes WHERE number = ?`, n)
	return err
}

// LaneRepos returns a lane's repositories, the workspace repository first.
func LaneRepos(q Querier, lane int) ([]LaneRepo, error) {
	// One statement, since the hook reads this on every call: a row for each other branch, or one without.
	rows, err := q.Query(`SELECT r.lane, r.project, r.path, r.branch, r.base_ref, r.base_sha, r.published, coalesce(b.branch, ''), coalesce(b.published, ''), coalesce(b.gone, 0)
		FROM lane_repos r LEFT JOIN lane_branches b ON b.lane = r.lane AND b.project = r.project WHERE r.lane = ? ORDER BY r.project, b.branch`, lane)
	if err != nil && strings.Contains(err.Error(), "no such table: lane_branches") {
		// A state from before schema 17, which the hook reads until a command migrates it.
		rows, err = q.Query(`SELECT lane, project, path, branch, base_ref, base_sha, published, '', '', 0 FROM lane_repos WHERE lane = ? ORDER BY project`, lane)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LaneRepo
	for rows.Next() {
		var r LaneRepo
		var b LaneBranch
		if err := rows.Scan(&r.Lane, &r.Project, &r.Path, &r.Branch, &r.BaseRef, &r.BaseSHA, &r.Published, &b.Branch, &b.Published, &b.Gone); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].Project != r.Project {
			out = append(out, r)
		}
		if b.Branch != "" {
			last := &out[len(out)-1]
			last.Others = append(last.Others, b)
		}
	}
	return out, rows.Err()
}

// SetPublished records the remote branch that a branch of a lane's was pushed under.
func SetPublished(tx *sql.Tx, lane int, project, branch, name string) error {
	res, err := tx.Exec(`UPDATE lane_repos SET published = ? WHERE lane = ? AND project = ? AND branch = ?`, name, lane, project, branch)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return AddLaneBranch(tx, lane, project, LaneBranch{Branch: branch, Published: name})
}

// AddLaneBranch records a branch a lane made, or renamed one of its own to.
func AddLaneBranch(tx *sql.Tx, lane int, project string, b LaneBranch) error {
	_, err := tx.Exec(`INSERT INTO lane_branches (lane, project, branch, published, gone) VALUES (?, ?, ?, ?, 0)
		ON CONFLICT (lane, project, branch) DO UPDATE SET published = excluded.published, gone = 0`, lane, project, b.Branch, b.Published)
	return err
}

// LaneBranchGone records that a branch the lane made is no longer there.
func LaneBranchGone(tx *sql.Tx, lane int, project, branch string) error {
	_, err := tx.Exec(`UPDATE lane_branches SET gone = 1 WHERE lane = ? AND project = ? AND branch = ?`, lane, project, branch)
	return err
}

// ForgetLaneBranches drops the branches a lane made in a repository, once they are removed.
func ForgetLaneBranches(tx *sql.Tx, lane int, project string) error {
	_, err := tx.Exec(`DELETE FROM lane_branches WHERE lane = ? AND project = ?`, lane, project)
	return err
}

// SetLaneRepos replaces a lane's repositories. The other branches it made are recorded by themselves
// (AddLaneBranch), so that writing this back cannot lose one made meanwhile.
func SetLaneRepos(tx *sql.Tx, lane int, repos []LaneRepo) error {
	if _, err := tx.Exec(`DELETE FROM lane_repos WHERE lane = ?`, lane); err != nil {
		return err
	}
	for _, r := range repos {
		if _, err := tx.Exec(`INSERT INTO lane_repos (lane, project, path, branch, base_ref, base_sha, published) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			lane, r.Project, r.Path, r.Branch, r.BaseRef, r.BaseSHA, r.Published); err != nil {
			return err
		}
	}
	return nil
}

const sessionColumns = `id, harness, harness_session, coalesce(lane, 0), coalesce(lane_generation, 0), purpose, state, started, last_activity, coalesce(pid, 0), coalesce(pid_start, ''), pair, home, released, waiting`

func scanSession(row interface{ Scan(...any) error }) (Session, error) {
	var s Session
	err := row.Scan(&s.ID, &s.Harness, &s.HarnessSession, &s.Lane, &s.LaneGeneration, &s.Purpose, &s.State, &s.Started, &s.LastActivity, &s.PID, &s.PIDStart, &s.Pair, &s.Home, &s.Released, &s.Waiting)
	return s, err
}

// SessionByHarnessID returns the session a harness knows by id.
func SessionByHarnessID(q Querier, harness, id string) (Session, error) {
	s, err := scanSession(q.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE harness = ?1 AND (harness_session = ?2 OR (?2 != '' AND issued_session = ?2))`, harness, id))
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	if err != nil {
		return s, err
	}
	err = loadJoined(q, []*Session{&s})
	return s, err
}

// SessionByProcess finds the scope this harness process already had before changing session ID.
// A PID without its start identity is never enough to inherit another session's scope.
func SessionByProcess(q Querier, harness string, pid int, start string) (Session, error) {
	if pid <= 0 || start == "" {
		return Session{}, ErrNotFound
	}
	s, err := scanSession(q.QueryRow(`SELECT `+sessionColumns+` FROM sessions WHERE harness = ?1
		AND ((pid = ?2 AND pid_start = ?3) OR id IN (SELECT session FROM session_processes WHERE pid = ?2 AND pid_start = ?3))
		ORDER BY id DESC LIMIT 1`, harness, pid, start))
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

// RecordSessionIdentity atomically adopts the harness ID and records its process. Only a
// SessionStart can reactivate an ended record. It never waits for a lock; the next hook retries.
func RecordSessionIdentity(dir string, id int, harnessSession string, pid int, pidStart string, starting bool) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, File)+"?_pragma=busy_timeout(0)&_txlock=immediate")
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // after a commit this does nothing
	var p any
	if pid > 0 && pidStart != "" {
		p = pid
	}
	// Keep the original launch ID across /clear: every child still inherits it in AW_SESSION.
	result, err := tx.Exec(`UPDATE sessions SET issued_session = CASE WHEN issued_session = '' AND harness_session != ?1 THEN harness_session ELSE issued_session END,
		harness_session = ?1, pid = coalesce(pid, ?2), pid_start = coalesce(pid_start, nullif(?3, ''))
		WHERE id = ?4 AND (state = ?5 OR ?6)`, harnessSession, p, pidStart, id, SessionActive, starting)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err // the session ended between the read and this write
	}
	if p != nil {
		if err := claimProcess(tx, id, pid, pidStart); err != nil {
			return err
		}
		// The first PID belongs in the primary columns, not only in session_processes.
		if _, err := tx.Exec(`INSERT OR IGNORE INTO session_processes (session, pid, pid_start)
			SELECT id, ?2, ?3 FROM sessions WHERE id = ?1 AND (pid != ?2 OR pid_start != ?3)`, id, pid, pidStart); err != nil {
			return err
		}
		if starting {
			if err := ActivateSession(tx, id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// claimProcess moves this exact process out of older records of the same harness. A /clear or
// resume can change the harness ID without changing the process; it must hold as one session.
// Other processes that resumed the old session keep their holds.
func claimProcess(tx *sql.Tx, id, pid int, start string) error {
	if pid <= 0 || start == "" {
		return nil
	}
	rows, err := tx.Query(`SELECT id FROM sessions WHERE id != ?1 AND harness = (SELECT harness FROM sessions WHERE id = ?1)
		AND ((pid = ?2 AND pid_start = ?3) OR id IN (SELECT session FROM session_processes WHERE pid = ?2 AND pid_start = ?3))`, id, pid, start)
	if err != nil {
		return err
	}
	var old []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		old = append(old, n)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, n := range old {
		if _, err := tx.Exec(`DELETE FROM session_processes WHERE session = ? AND pid = ? AND pid_start = ?`, n, pid, start); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE sessions SET pid = NULL, pid_start = NULL WHERE id = ? AND pid = ? AND pid_start = ?`, n, pid, start); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE sessions SET state = ? WHERE id = ? AND state = ? AND pid IS NULL
			AND NOT EXISTS (SELECT 1 FROM session_processes WHERE session = ?)`, SessionInterrupted, n, SessionActive, n); err != nil {
			return err
		}
	}
	return nil
}

// RecordSessionPurpose is the hook's write for a session with no purpose: its first prompt. Like
// RecordSessionIdentity it never waits for a lock.
func RecordSessionPurpose(dir string, id int, purpose string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, File)+"?_pragma=busy_timeout(0)")
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`UPDATE sessions SET purpose = ? WHERE id = ? AND purpose = ''`, purpose, id)
	return err
}

// RefTokenKey is the meta key of a ref token: aw's authorization for its own ref updates from a
// lane (S3), which the reference-transaction hook checks.
func RefTokenKey(token string) string { return "ref-token:" + token }

// InterruptIfActive marks an active session interrupted: its process has gone, so it no longer
// holds its lane. A session that is no longer active is left as it is.
func InterruptIfActive(tx *sql.Tx, id int) error {
	_, err := tx.Exec(`UPDATE sessions SET state = ? WHERE id = ? AND state = ?`, SessionInterrupted, id, SessionActive)
	return err
}

// SessionDecision identifies an explicit scope decision. Its zero value means no record existed.
type SessionDecision struct {
	ID      int
	Version int64
}

// DecisionByHarnessID reads the current decision through either the canonical ID or its launch alias.
func DecisionByHarnessID(q Querier, harness, id string) (SessionDecision, error) {
	var d SessionDecision
	err := q.QueryRow(`SELECT id, decision FROM sessions WHERE harness = ?1
		AND (harness_session = ?2 OR (?2 != '' AND issued_session = ?2))`, harness, id).Scan(&d.ID, &d.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return d, nil
	}
	return d, err
}

// UndoSessionClaim restores scope only if this claim still owns the attachment.
func UndoSessionClaim(tx *sql.Tx, claim SessionDecision, lane Lane, previous Session) error {
	var oldLane, oldGeneration any
	if previous.LaneGeneration > 0 {
		// A missing lane can still carry scope: the hook treats the old
		// generation as evidence that the lane moved on.
		oldGeneration = previous.LaneGeneration
	}
	if previous.Lane > 0 {
		if l, err := LaneByNumber(tx, previous.Lane); err == nil && l.Generation == previous.LaneGeneration {
			oldLane = previous.Lane
		} else if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	_, err := tx.Exec(`UPDATE sessions SET lane = ?, lane_generation = ?, pair = ?, released = ?,
		decision = decision + 1 WHERE id = ? AND decision = ? AND lane = ? AND lane_generation = ?`,
		oldLane, oldGeneration, previous.Pair, previous.Released, claim.ID, claim.Version, lane.Number, lane.Generation)
	return err
}

// DetachLaneSessions takes every session off a lane that is being recycled or destroyed. Their
// generation stays, so that each can tell its lane moved on.
func DetachLaneSessions(tx *sql.Tx, lane int) error {
	_, err := tx.Exec(`UPDATE sessions SET lane = NULL, decision = decision + 1 WHERE lane = ?`, lane)
	return err
}

// ForgetAllLaneData removes everything a destroyed lane's data providers recorded.
func ForgetAllLaneData(tx *sql.Tx, lane int) error {
	_, err := tx.Exec(`DELETE FROM lane_data WHERE lane = ?`, lane)
	return err
}

// IssueRefToken records a token valid until expires, and removes expired ones.
func IssueRefToken(tx *sql.Tx, token string, expires time.Time) error {
	at := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }
	if _, err := tx.Exec(`DELETE FROM meta WHERE key LIKE 'ref-token:%' AND value < ?`, at(time.Now())); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)`, RefTokenKey(token), at(expires))
	return err
}

// ForgetSessionProcesses clears a session's recorded processes.
func ForgetSessionProcesses(tx *sql.Tx, harness, harnessSession string) error {
	if _, err := tx.Exec(`DELETE FROM session_processes WHERE session IN (SELECT id FROM sessions WHERE harness = ? AND harness_session = ?)`, harness, harnessSession); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE sessions SET pid = NULL, pid_start = NULL WHERE harness = ? AND harness_session = ?`, harness, harnessSession)
	return err
}

// Sessions returns every session, newest first.
func Sessions(q Querier) ([]Session, error) {
	rows, err := q.Query(`SELECT ` + sessionColumns + ` FROM sessions ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close() // a transaction has one connection, and loadJoined needs it
	ptrs := make([]*Session, len(out))
	for i := range out {
		ptrs[i] = &out[i]
	}
	return out, loadJoined(q, ptrs)
}

// SaveSession inserts or updates a session by (harness, harness_session), and returns its id.
func SaveSession(tx *sql.Tx, s Session) (int, error) {
	var lane, gen, pid any
	if s.Lane > 0 {
		lane, gen = s.Lane, s.LaneGeneration
	}
	if s.PID > 0 {
		pid = s.PID
	}
	if s.Home == "" {
		s.Home = HomeUnattached
		if s.Pair {
			s.Home = HomePair
		}
	}
	var id int
	err := tx.QueryRow(`INSERT INTO sessions (harness, harness_session, lane, lane_generation, purpose, state, started, last_activity, pid, pid_start, pair, home, released, decision)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, nullif(?, ''), ?, ?, ?, 1)
		ON CONFLICT (harness, harness_session) DO UPDATE SET lane = excluded.lane, lane_generation = excluded.lane_generation,
			purpose = excluded.purpose, state = excluded.state, last_activity = excluded.last_activity,
			pid = coalesce(excluded.pid, sessions.pid), pid_start = coalesce(excluded.pid_start, sessions.pid_start),
			pair = excluded.pair, released = excluded.released, decision = sessions.decision + 1
		RETURNING id`,
		s.Harness, s.HarnessSession, lane, gen, s.Purpose, s.State, s.Started, s.LastActivity, pid, s.PIDStart, s.Pair, s.Home, s.Released).Scan(&id)
	return id, err
}

// ReleaseSession records that a session no longer holds its lane. Its scope stays the lane only
// if the lane is its home.
func ReleaseSession(tx *sql.Tx, id int) error {
	_, err := tx.Exec(`UPDATE sessions SET released = ?, decision = decision + 1 WHERE id = ? AND released = ''`, now(), id)
	return err
}

// HoldSession records that a session holds its lane again (aw attach from its own lane).
func HoldSession(tx *sql.Tx, id int) error {
	_, err := tx.Exec(`UPDATE sessions SET decision = decision + (released != ''), released = '', state = ?, last_activity = ? WHERE id = ?`, SessionActive, now(), id)
	return err
}

// RecordSessionWaiting is the hook's write when a tool call asks the human, and when the next call
// shows the question was answered (text ""). Like RecordSessionIdentity it never waits for a lock.
func RecordSessionWaiting(dir string, id int, text string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, File)+"?_pragma=busy_timeout(0)")
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`UPDATE sessions SET waiting = ? WHERE id = ?`, text, id)
	return err
}

// RecordSessionStart is the hook's write for a session it has no record of (docs/spec/sessions.md,
// "Scope is set when a session starts"): where the session started decides its scope, once. Like
// RecordSessionIdentity it never waits for a lock, and it never replaces a record.
func RecordSessionStart(dir string, s Session) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, File)+"?_pragma=busy_timeout(0)")
	if err != nil {
		return err
	}
	defer db.Close()
	var lane, gen, pid any
	if s.Lane > 0 {
		lane, gen = s.Lane, s.LaneGeneration
	}
	if s.PID > 0 {
		pid = s.PID
	}
	at := now()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // after a commit this does nothing
	var id int
	err = tx.QueryRow(`INSERT OR IGNORE INTO sessions (harness, harness_session, lane, lane_generation, purpose, state, started, last_activity, pid, pid_start, pair, home, released)
		VALUES (?, ?, ?, ?, '', ?, ?, ?, ?, nullif(?, ''), ?, ?, ?) RETURNING id`,
		s.Harness, s.HarnessSession, lane, gen, SessionActive, at, at, pid, s.PIDStart, s.Pair, s.Home, s.Released).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // already recorded; an ordinary call cannot reactivate it
	}
	if err != nil {
		return err
	}
	if err := claimProcess(tx, id, s.PID, s.PIDStart); err != nil {
		return err
	}
	return tx.Commit()
}

// Now is the time format stored in state: UTC, RFC 3339 with nanoseconds.
func Now() string { return now() }

// SetBaseSHA records where a lane's repository now starts, after aw reset-branch.
func SetBaseSHA(tx *sql.Tx, lane int, project, sha string) error {
	_, err := tx.Exec(`UPDATE lane_repos SET base_sha = ? WHERE lane = ? AND project = ?`, sha, lane, project)
	return err
}

// unpreparedHintKey is the meta key saying a session was told that a project is not set up yet.
// session names the harness's session and the lane's generation, so a recycled lane tells it again.
func unpreparedHintKey(session, project string) string {
	return "unprepared-hint:" + session + ":" + project
}

// UnpreparedHinted are the projects a session was already told are not set up yet, so that the hint
// comes once, not with every command.
func UnpreparedHinted(db *sql.DB, session string) map[string]bool {
	prefix := unpreparedHintKey(session, "")
	// A range on the key, which the primary key index answers: prefix ends in ':', and ';' follows it.
	rows, err := db.Query(`SELECT key FROM meta WHERE key >= ? AND key < ?`, prefix, prefix[:len(prefix)-1]+";")
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var key string
		if rows.Scan(&key) == nil {
			out[strings.TrimPrefix(key, prefix)] = true
		}
	}
	return out
}

// unpreparedHintsKept is how long a session's hint marks are kept: longer than any one session runs.
const unpreparedHintsKept = 7 * 24 * time.Hour

// RecordUnpreparedHint is the hook's write after it told a session that a project is not set up yet.
// Like RecordSessionWaiting it never waits for a lock: a hint not recorded comes once more. It also
// drops marks older than unpreparedHintsKept, so that ended sessions do not pile up.
func RecordUnpreparedHint(dir, session, project string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, File)+"?_pragma=busy_timeout(0)")
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO NOTHING`, unpreparedHintKey(session, project), now()); err != nil {
		return err
	}
	cutoff := time.Now().Add(-unpreparedHintsKept).UTC().Format(time.RFC3339Nano)
	_, err = db.Exec(`DELETE FROM meta WHERE key >= 'unprepared-hint:' AND key < 'unprepared-hint;' AND value < ?`, cutoff)
	return err
}
