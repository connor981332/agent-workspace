package state

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

type HousekeepingGrant struct {
	Scope        string     `json:"scope"`
	Workspace    string     `json:"workspace"`
	Harness      string     `json:"harness"`
	Session      string     `json:"session"`
	Started      string     `json:"started"`
	PID          int        `json:"pid"`
	ProcessStart string     `json:"process_start"`
	Granted      time.Time  `json:"granted"`
	Expires      *time.Time `json:"expires,omitempty"`
}

func housekeepingKey(g HousekeepingGrant) string {
	if g.PID > 0 && g.ProcessStart != "" {
		return fmt.Sprintf("housekeeping:%s:process:%d:%s", g.Harness, g.PID, g.ProcessStart)
	}
	return "housekeeping:" + g.Harness + ":session:" + g.Session
}
func SaveHousekeeping(tx *sql.Tx, g HousekeepingGrant) error {
	b, err := json.Marshal(g)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, housekeepingKey(g), string(b))
	return err
}
func HousekeepingGrants(q Querier, s Session) []HousekeepingGrant {
	keys := []string{housekeepingKey(HousekeepingGrant{Harness: s.Harness, Session: s.HarnessSession})}
	for _, p := range s.Processes() {
		keys = append(keys, housekeepingKey(HousekeepingGrant{Harness: s.Harness, PID: p.PID, ProcessStart: p.Start}))
	}
	var out []HousekeepingGrant
	for _, k := range keys {
		var b string
		if q.QueryRow(`SELECT value FROM meta WHERE key=?`, k).Scan(&b) != nil {
			continue
		}
		var g HousekeepingGrant
		if json.Unmarshal([]byte(b), &g) == nil {
			out = append(out, g)
		}
	}
	return out
}
func RevokeHousekeeping(tx *sql.Tx, s Session) error {
	keys := []string{housekeepingKey(HousekeepingGrant{Harness: s.Harness, Session: s.HarnessSession})}
	for _, p := range s.Processes() {
		keys = append(keys, housekeepingKey(HousekeepingGrant{Harness: s.Harness, PID: p.PID, ProcessStart: p.Start}))
	}
	for _, k := range keys {
		if _, err := tx.Exec(`DELETE FROM meta WHERE key=?`, k); err != nil {
			return err
		}
	}
	return nil
}
