// Package branches answers, without starting Git where it can, whether a branch exists and what it
// was called before. A lane owns the branches it creates, and Git's reference-transaction hook never
// sees the new name of a renamed one: only the branch's own reflog says where it came from.
package branches

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/connor981332/agent-workspace/internal/state"
)

const heads = "refs/heads/"

// Repo is one repository.
type Repo struct {
	Common string // its common Git directory
	// Git runs Git in it, for the reftable backend, which keeps no file per ref. Without it, every ref
	// there is taken to exist, and none to have been renamed.
	Git func(args ...string) (string, error)
}

func (r Repo) reftable() bool {
	_, err := os.Stat(filepath.Join(r.Common, "reftable"))
	return err == nil
}

// Exists reports whether a ref, named in full, exists, loose or packed.
func (r Repo) Exists(ref string) bool {
	if r.reftable() {
		if r.Git == nil {
			return true
		}
		_, err := r.Git("rev-parse", "--verify", "--quiet", ref)
		return err == nil
	}
	return Loose(r.Common, ref) != "" || Packed(r.Common, ref) != ""
}

// Loose is a ref's value in its own file, or "".
func Loose(common, ref string) string {
	data, err := os.ReadFile(filepath.Join(common, filepath.FromSlash(ref)))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// Packed is a ref's value in packed-refs, or "".
func Packed(common, ref string) string {
	data, err := os.ReadFile(filepath.Join(common, "packed-refs"))
	if err != nil {
		return ""
	}
	suffix := []byte(" " + ref)
	for _, line := range bytes.Split(data, []byte("\n")) {
		if bytes.HasSuffix(line, suffix) && !bytes.HasPrefix(line, []byte("#")) && !bytes.HasPrefix(line, []byte("^")) {
			return string(line[:len(line)-len(suffix)])
		}
	}
	return ""
}

// renameLog is where Git keeps a branch's reflog while it renames the branch.
var renameLog = filepath.Join("logs", "refs", ".tmp-renamed-log")

// Renaming is the commit a branch was at when Git began the rename that is under way, or "".
func (r Repo) Renaming() string {
	path := filepath.Join(r.Common, renameLog)
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	// Renaming keeps the log's own time, and a rename that stopped leaves the file there: the directory
	// says when it was put there.
	if dir, err := os.Stat(filepath.Dir(path)); err != nil || time.Since(dir.ModTime()) > time.Minute || !info.Mode().IsRegular() {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if f := strings.Fields(lines[len(lines)-1]); len(f) > 1 {
		return f[1]
	}
	return ""
}

// formerNames are the names a branch had before, latest first, from the renames in its reflog. A copy
// carries the original's reflog with it, so nothing before a copy counts.
func (r Repo) formerNames(branch string) []string {
	var messages []string // latest first
	if r.reftable() {
		if r.Git == nil {
			return nil
		}
		out, err := r.Git("reflog", "show", "--format=%gs", heads+branch, "--")
		if err != nil {
			return nil
		}
		messages = strings.Split(strings.TrimSpace(out), "\n")
	} else {
		data, err := os.ReadFile(filepath.Join(r.Common, "logs", "refs", "heads", filepath.FromSlash(branch)))
		if err != nil {
			// While Git renames the branch again, it keeps the log here, and asks the ref hook about the
			// name it is leaving. Whose log it is, the names in it say.
			if data, err = os.ReadFile(filepath.Join(r.Common, renameLog)); err != nil {
				return nil
			}
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			_, message, _ := strings.Cut(line, "\t")
			messages = append(messages, message)
		}
		slices.Reverse(messages)
	}
	var out []string
	name := branch
	for _, message := range messages {
		if strings.HasPrefix(message, "Branch: copied ") {
			break
		}
		rest, ok := strings.CutPrefix(message, "Branch: renamed "+heads)
		if !ok {
			continue
		}
		if from, to, ok := strings.Cut(rest, " to "+heads); ok && to == name {
			out, name = append(out, from), from
		}
	}
	return out
}

// Renamed is the record for branch when it is one of the lane's own in lr under a new name: its reflog
// leads back to a branch the lane owned, which is no longer there. The base's name is never a lane's.
func (r Repo) Renamed(lr state.LaneRepo, branch string) (state.LaneBranch, bool) {
	if branch == BaseName(lr) {
		return state.LaneBranch{}, false
	}
	for _, from := range r.formerNames(branch) {
		old, ok := lr.Record(from)
		if !ok || r.Exists(heads+from) {
			continue
		}
		b := state.LaneBranch{Branch: branch, Published: old.Published}
		// Pushed under its old name, it is still that branch on the remote.
		if b.Published == "" && r.Exists("refs/remotes/origin/"+from) {
			b.Published = from
		}
		if b.Published == branch {
			b.Published = ""
		}
		return b, true
	}
	return state.LaneBranch{}, false
}

// BaseName is the name of the branch the lane's work is merged into.
func BaseName(lr state.LaneRepo) string {
	if rest, ok := strings.CutPrefix(lr.BaseRef, "refs/remotes/"); ok {
		_, name, _ := strings.Cut(rest, "/")
		return name
	}
	return strings.TrimPrefix(lr.BaseRef, heads)
}
