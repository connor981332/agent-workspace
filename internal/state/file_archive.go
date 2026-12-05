package state

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/connor981332/agent-workspace/internal/problem"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// FileNode inventories bytes and metadata without putting contents in diagnostic output. Byte
// slices preserve filenames and link targets that are not UTF8. Identity is device/inode plus
// metadata and digest; no symlink is followed while inventorying or removing files.
type FileNode struct {
	Name     []byte `json:"name"`
	Mode     uint32 `json:"mode"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
	Device   uint64 `json:"device"`
	Inode    uint64 `json:"inode"`
	Digest   string `json:"digest,omitempty"`
	Link     []byte `json:"link,omitempty"`
}
type FileArchiveEntry struct {
	Parents []FileNode `json:"parents"`
	Project string     `json:"project"`
	Repo    string     `json:"repo"`
	Path    []byte     `json:"path_bytes"`
	Display string     `json:"path"`
	Nodes   []FileNode `json:"inventory"`
	Files   int        `json:"files"`
	Bytes   int64      `json:"bytes"`
	Stage   string     `json:"stage"` // preview, copying, verified, removing, archived
}
type FileArchive struct {
	Heads      map[string]string  `json:"heads"`
	Version    int                `json:"version"`
	ID         string             `json:"id"`
	Workspace  string             `json:"workspace"`
	Lane       int                `json:"lane"`
	Generation int                `json:"generation"`
	Config     string             `json:"config"`
	Repos      []LaneRepo         `json:"repos"`
	Entries    []FileArchiveEntry `json:"entries"`
	Created    string             `json:"created"`
	Journal    int                `json:"journal,omitempty"`
	Complete   bool               `json:"complete"`
	Error      string             `json:"error,omitempty"`
	// Blocked are the reasons, found at preview, that apply will refuse until they are resolved.
	Blocked []string `json:"blocked,omitempty"`
	Apply   string   `json:"apply"`
	Restore string   `json:"restore"`
}

var archiveID = regexp.MustCompile(`^[a-f0-9]{32}$`)

func FileArchiveDir(stateDir, id string) (string, error) {
	if !archiveID.MatchString(id) {
		return "", problem.New("invalid file archive id", "aw archives --files lists archives")
	}
	return filepath.Join(stateDir, "file-archives", id), nil
}

// ReadFileArchive is bounded metadata I/O for hooks as well as commands. It never walks a tree,
// invokes Git or reads archived contents. A manifest is evidence, never authority.
func ReadFileArchive(stateDir, id string) (FileArchive, error) {
	var a FileArchive
	dir, err := FileArchiveDir(stateDir, id)
	if err != nil {
		return a, err
	}
	f, err := os.Open(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return a, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() > 16<<20 {
		return a, problem.New("file archive manifest is unreadable or too large", "preview a smaller selection")
	}
	if err := json.NewDecoder(f).Decode(&a); err != nil {
		return a, err
	}
	if a.Version != 1 || a.ID != id || a.Lane <= 0 || a.Generation <= 0 || len(a.Entries) == 0 {
		return a, problem.New("invalid file archive manifest", "preview the cleanup again")
	}
	return a, nil
}

// WriteFileArchive atomically replaces and syncs metadata before destructive steps may continue.
func WriteFileArchive(stateDir string, a FileArchive) error {
	dir, err := FileArchiveDir(stateDir, a.ID)
	if err != nil {
		return err
	}
	for _, p := range []string{filepath.Dir(dir), dir} {
		if err := os.Mkdir(p, 0o700); err != nil && !os.IsExist(err) {
			return err
		}
		info, err := os.Lstat(p)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive directory is not the private directory aw made")
		}
	}
	b, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".manifest-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(name, filepath.Join(dir, "manifest.json")); err != nil {
		return err
	}
	return errors.Join(SyncDir(dir), SyncDir(filepath.Dir(dir)), SyncDir(stateDir))
}
func SyncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// FileArchiveTargets exposes every inventoried write destination to team path guards. Structural
// validation rejects escaping paths even before the command revalidates against Git and state.
func FileArchiveTargets(a FileArchive, to string) ([]string, error) {
	var paths []string
	for _, e := range a.Entries {
		p := string(e.Path)
		if !SafeArchivePath(p) {
			return nil, fmt.Errorf("invalid archive path")
		}
		base := filepath.Join(e.Repo, p)
		if to != "" {
			project := e.Project
			if project == "" {
				project = "workspace"
			}
			if !SafeArchivePath(project) {
				return nil, fmt.Errorf("invalid archive project")
			}
			base = filepath.Join(to, project, p)
		}
		paths = append(paths, base)
		for _, n := range e.Nodes {
			rel := string(n.Name)
			if rel != "" && !SafeArchivePath(rel) {
				return nil, fmt.Errorf("invalid inventory path")
			}
			paths = append(paths, filepath.Join(base, rel))
		}
	}
	return paths, nil
}
func SafeArchivePath(p string) bool {
	if p == "" || p == "." || filepath.IsAbs(p) || filepath.Clean(p) != p {
		return false
	}
	for _, s := range strings.Split(filepath.ToSlash(p), "/") {
		if s == ".." || s == ".git" || s == ".worktrees" || s == ".aw" {
			return false
		}
	}
	return true
}

func BeginFileArchiveJournal(tx *sql.Tx, a FileArchive) (int, error) {
	var id int
	err := tx.QueryRow(`SELECT id FROM journal WHERE kind=? AND lane=? AND step=? AND status!='done' ORDER BY id DESC LIMIT 1`, KindCleanIgnored, a.Lane, a.ID).Scan(&id)
	if err == sql.ErrNoRows {
		return StartJournal(tx, KindCleanIgnored, a.Lane, a.ID)
	}
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(`UPDATE journal SET status='running',detail='',ended=NULL WHERE id=?`, id)
	return id, err
}

func CreateFileArchive(stateDir string, a FileArchive) error {
	dir, err := FileArchiveDir(stateDir, a.ID)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0o700); err != nil {
		return err
	} // never overwrite another preview's inventory
	return WriteFileArchive(stateDir, a)
}

// SupersedeFileArchiveJournals ends a lane's other unfinished ignored-file archives once a later one
// completes. Their manifests and payloads stay listed by aw archives --files; nothing is removed.
func SupersedeFileArchiveJournals(tx *sql.Tx, lane int, id string) error {
	_, err := tx.Exec(`UPDATE journal SET status=?, detail=detail || ' (superseded by ' || ? || '; its archive is retained)', ended=?
		WHERE kind=? AND lane=? AND step!=? AND status!=?`, JournalDone, id, now(), KindCleanIgnored, lane, id, JournalDone)
	return err
}
