package state

import (
	"database/sql"
	"errors"
	"path/filepath"
	"time"
)

const (
	// writeEvery is how often a session's write to the same file is recorded again.
	writeEvery = time.Minute
	// besideFor is how long after its last write a session counts as also writing in the checkout.
	besideFor = 30 * time.Minute
	// ownerWritesKept is how long writes in the owner checkout are kept. A lane's are kept as long as
	// its generation.
	ownerWritesKept = 24 * time.Hour
)

// OwnerWrite is another session's latest write in the owner checkout.
type OwnerWrite struct{ Session, Path, At string }

// LaneWrite is a file a lane in use has changed too.
type LaneWrite struct{ Path, Lane string }

// RecordWrites is the hook's record of the files a call writes, as paths from the workspace root, so
// that sessions can be told about each other's work. lane is 0 in the owner checkout. There it
// returns the other sessions that wrote there lately and have not been mentioned to this one yet, and
// the lanes that changed the files this session had not written before. Like RecordSessionWaiting it
// never waits for a lock: what it could not record or say is only advice.
func RecordWrites(dir, session string, lane, generation int, paths []string) ([]OwnerWrite, []LaneWrite, error) {
	// A lost record costs a note, so a commit need not reach the disk before the tool call goes on.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, File)+"?_pragma=busy_timeout(0)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	before := func(d time.Duration) string { return time.Now().Add(-d).UTC().Format(time.RFC3339Nano) }

	var others []OwnerWrite
	var lanes []LaneWrite
	var record []string
	for _, p := range paths {
		var at string
		err := db.QueryRow(`SELECT at FROM writes WHERE lane = ? AND path = ? AND session = ? AND generation = ?`, lane, p, session, generation).Scan(&at)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, nil, err
		}
		if at < before(writeEvery) {
			record = append(record, p)
		}
		if at != "" || lane != 0 {
			continue
		}
		rows, err := db.Query(`SELECT DISTINCT l.name FROM writes w JOIN lanes l ON l.number = w.lane AND l.generation = w.generation
			WHERE w.lane > 0 AND w.path = ? AND l.state != ? ORDER BY l.number`, p, LanePool)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			w := LaneWrite{Path: p}
			if err := rows.Scan(&w.Lane); err != nil {
				rows.Close()
				return nil, nil, err
			}
			lanes = append(lanes, w)
		}
		rows.Close()
	}
	if lane == 0 {
		rows, err := db.Query(`SELECT session, path, max(at) FROM writes w WHERE lane = 0 AND session != ?1 AND at > ?2
			AND NOT EXISTS (SELECT 1 FROM meta WHERE key = 'beside-hint:' || ?1 || ' ' || w.session) GROUP BY session ORDER BY session`, session, before(besideFor))
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var w OwnerWrite
			if err := rows.Scan(&w.Session, &w.Path, &w.At); err != nil {
				rows.Close()
				return nil, nil, err
			}
			others = append(others, w)
		}
		rows.Close()
	}
	if len(record) == 0 {
		return others, lanes, nil
	}
	tx, err := db.Begin()
	if err != nil {
		return others, lanes, err
	}
	defer tx.Rollback() //nolint:errcheck // after a commit this does nothing
	for _, p := range record {
		if _, err := tx.Exec(`INSERT INTO writes (lane, path, session, generation, at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (lane, path, session) DO UPDATE SET generation = excluded.generation, at = excluded.at`, lane, p, session, generation, now()); err != nil {
			return others, lanes, err
		}
	}
	if _, err := tx.Exec(`DELETE FROM writes WHERE (lane = 0 AND at < ?)
		OR (lane > 0 AND NOT EXISTS (SELECT 1 FROM lanes l WHERE l.number = writes.lane AND l.generation = writes.generation))`, before(ownerWritesKept)); err != nil {
		return others, lanes, err
	}
	return others, lanes, tx.Commit()
}

// RecordBesideHint records that a session was told another one writes in the owner checkout too, so
// that it is told once. It drops marks of sessions long over.
func RecordBesideHint(dir, session, other string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, File)+"?_pragma=busy_timeout(0)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO NOTHING`, "beside-hint:"+session+" "+other, now()); err != nil {
		return err
	}
	_, err = db.Exec(`DELETE FROM meta WHERE key >= 'beside-hint:' AND key < 'beside-hint;' AND value < ?`,
		time.Now().Add(-unpreparedHintsKept).UTC().Format(time.RFC3339Nano))
	return err
}
