package state

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"time"
)

func offerKey(session string, args []string) string {
	b, _ := json.Marshal(struct {
		Session string
		Args    []string
	}{session, args})
	sum := sha256.Sum256(b)
	return "grant-offer:" + hex.EncodeToString(sum[:])
}

// RecordGrantOffer records only that an Ask-capable hook offered this exact command. The harness
// is responsible for executing it only after approval. Like other hook writes it never waits.
func RecordGrantOffer(dir, session string, args []string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, File)+"?_pragma=busy_timeout(0)")
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, offerKey(session, args), Now())
	return err
}

func ConsumeGrantOffer(tx *sql.Tx, session string, args []string) bool {
	k := offerKey(session, args)
	var raw string
	if tx.QueryRow(`SELECT value FROM meta WHERE key=?`, k).Scan(&raw) != nil {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || time.Since(at) < 0 || time.Since(at) > 2*time.Minute {
		return false
	}
	_, err = tx.Exec(`DELETE FROM meta WHERE key=?`, k)
	return err == nil
}

// EndHousekeeping invalidates the grant when the harness ends, including a same-process new ID.
func EndHousekeeping(dir, harness, id string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, File)+"?_pragma=busy_timeout(0)")
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`DELETE FROM meta WHERE key LIKE 'housekeeping:%' AND json_valid(value)
 AND json_extract(value,'$.harness')=?1 AND (json_extract(value,'$.session')=?2 OR
 EXISTS (SELECT 1 FROM sessions s WHERE s.harness=?1 AND s.harness_session=?2
 AND s.pid=json_extract(value,'$.pid') AND s.pid_start=json_extract(value,'$.process_start')))`, harness, id)
	return err
}
