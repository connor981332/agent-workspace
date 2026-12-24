package state

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/connor981332/agent-workspace/internal/problem"
)

// An Approval is a call that aw's hook sent to Codex's own approval prompt (docs/spec/trust.md,
// "The human decides in place"). The hook stores the call and hands Codex `aw approve <code>`
// instead, which a Codex rule makes it ask about; Codex's PermissionRequest hook marks it asked, and
// aw approve runs the stored call only then, once.
type Approval struct {
	Harness string `json:"harness"`
	Session string `json:"session"`
	Cwd     string `json:"cwd"`
	Command string `json:"command"`
	Created string `json:"created"`
	Asked   string `json:"asked,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// ApprovalTTL is how long a stored call waits for the human's answer.
const ApprovalTTL = time.Hour

// approvalKey is a hash of the code, so that the code itself is not in the state an agent can read.
func approvalKey(code string) string {
	sum := sha256.Sum256([]byte(code))
	return "approval:" + hex.EncodeToString(sum[:])
}

func hookDB(dir string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+filepath.Join(dir, File)+"?_pragma=busy_timeout(0)")
}

// RecordApproval stores a call for the human to approve and returns its code. Like other hook writes
// it never waits; it also drops stored calls that have expired.
func RecordApproval(dir string, a Approval) (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	code := hex.EncodeToString(b)
	a.Created, a.Asked = Now(), ""
	value, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	db, err := hookDB(dir)
	if err != nil {
		return "", err
	}
	defer db.Close()
	_, _ = db.Exec(`DELETE FROM meta WHERE key LIKE 'approval:%' AND (NOT json_valid(value) OR julianday(json_extract(value,'$.created')) < julianday('now', ?))`,
		fmt.Sprintf("-%d seconds", int(ApprovalTTL.Seconds())))
	if _, err := db.Exec(`INSERT INTO meta(key,value) VALUES(?,?)`, approvalKey(code), string(value)); err != nil {
		return "", err
	}
	return code, nil
}

// MarkApprovalAsked records that the harness is asking the human about the stored call, for the
// session that stored it. Any other code or session changes nothing.
func MarkApprovalAsked(dir, harness, session, code string) error {
	db, err := hookDB(dir)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var reason sql.NullString
	err = tx.QueryRow(`UPDATE meta SET value=json_set(value,'$.asked',?) WHERE key=? AND json_valid(value)
 AND json_extract(value,'$.harness')=? AND json_extract(value,'$.session')=?
 RETURNING json_extract(value,'$.reason')`, Now(), approvalKey(code), harness, session).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if reason.String != "" {
		if _, err := tx.Exec(`UPDATE sessions SET waiting=? WHERE harness=? AND harness_session=?`, reason.String, harness, session); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClearApprovalWaiting clears the dashboard when the harness ends a turn.
func ClearApprovalWaiting(dir, harness, session string) error {
	db, err := hookDB(dir)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`UPDATE sessions SET waiting='' WHERE harness=? AND harness_session=? AND waiting!=''`, harness, session)
	return err
}

// TakeApproval removes the stored call and returns it, if the harness asked the human about it and
// it has not expired. It is used once, whatever the outcome, so the caller commits the transaction
// even when it returns a refusal; only a database error leaves the call in place.
func TakeApproval(tx *sql.Tx, code string) (Approval, error) {
	var raw string
	err := tx.QueryRow(`SELECT value FROM meta WHERE key=?`, approvalKey(code)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Approval{}, problem.New("aw has no call waiting under this code: it was used already, it expired, or it was never stored", "run the original command again, and aw asks the human about it again")
	}
	if err != nil {
		return Approval{}, err
	}
	if _, err := tx.Exec(`DELETE FROM meta WHERE key=?`, approvalKey(code)); err != nil {
		return Approval{}, err
	}
	var a Approval
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return Approval{}, problem.New("the call waiting under this code is unreadable", "run the original command again, and aw asks the human about it again")
	}
	created, err := time.Parse(time.RFC3339Nano, a.Created)
	if err != nil || time.Since(created) < 0 || time.Since(created) > ApprovalTTL {
		return Approval{}, problem.New("the call waiting under this code has expired", "run the original command again, and aw asks the human about it again")
	}
	if a.Asked == "" {
		return Approval{}, problem.New("the harness did not ask the human about this call, so aw does not run it", "have the workspace owner run aw setup to refresh the Codex rule and hooks, then restart Codex in the trusted project, review and trust aw's hooks in /hooks, and retry the original command")
	}
	return a, nil
}
