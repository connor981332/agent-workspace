// Package workspace finds the owner checkout and the lane root from a directory, and the paths
// that hang off them. It reads files only: no Git subprocess, so it is safe on the hot path.
package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Workspace is where a command runs.
type Workspace struct {
	// Owner is the owner checkout: the human's checkout of the workspace repository.
	Owner string
	// LaneRoot is the lane root the command runs in, or "" in the owner checkout.
	LaneRoot string
}

// NotFoundError means no workspace contains the directory.
type NotFoundError struct{ Dir string }

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("%s is not inside an Agent Workspace (no workspace.toml in it or above it) → cd into a workspace, or create one with aw init", e.Dir)
}

// OwnerPointer is the gitignored file in a lane root that names the owner checkout.
const OwnerPointer = ".aw/owner"

// Find walks up from dir. A directory with .aw/owner is a lane root, and the file names the owner
// checkout. A directory with workspace.toml is the owner checkout, unless the walk came through a
// project's lane worktree, <project>/.worktrees/NN, reached by its real path rather than through
// the lane root's link: that is lane NN, when its lane root points back at this owner checkout.
func Find(dir string) (*Workspace, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	var lanes []string // NN of each <project>/.worktrees/NN passed on the way up
	for d := abs; ; d = filepath.Dir(d) {
		if filepath.Base(filepath.Dir(d)) == ".worktrees" {
			lanes = append(lanes, filepath.Base(d))
		}
		if data, err := os.ReadFile(filepath.Join(d, OwnerPointer)); err == nil {
			owner := strings.TrimSpace(string(data))
			if !filepath.IsAbs(owner) {
				return nil, fmt.Errorf("%s: %q is not an absolute path → recreate the lane, or write the owner checkout's absolute path there",
					filepath.Join(d, OwnerPointer), owner)
			}
			if _, err := os.Stat(filepath.Join(owner, "workspace.toml")); err != nil {
				return nil, fmt.Errorf("%s points at %s, which has no workspace.toml → check that the owner checkout has not moved",
					filepath.Join(d, OwnerPointer), owner)
			}
			return &Workspace{Owner: owner, LaneRoot: d}, nil
		}
		if _, err := os.Stat(filepath.Join(d, "workspace.toml")); err == nil {
			for i := len(lanes) - 1; i >= 0; i-- {
				root := filepath.Join(d, ".worktrees", lanes[i])
				data, err := os.ReadFile(filepath.Join(root, OwnerPointer))
				if err != nil {
					continue
				}
				// The pointer may name the owner by another path to it (a symlinked parent).
				pointed, err1 := os.Stat(strings.TrimSpace(string(data)))
				here, err2 := os.Stat(d)
				if err1 == nil && err2 == nil && os.SameFile(pointed, here) {
					return &Workspace{Owner: strings.TrimSpace(string(data)), LaneRoot: filepath.Join(strings.TrimSpace(string(data)), ".worktrees", lanes[i])}, nil
				}
			}
			return &Workspace{Owner: d}, nil
		}
		if parent := filepath.Dir(d); parent == d {
			return nil, &NotFoundError{Dir: abs}
		}
	}
}

// GitCommonDir returns the common Git directory of the repository whose working tree is dir,
// reading .git and commondir as Git does.
// SamePath reports whether two paths name the same place, through symbolic links: Git records a
// resolved path where aw may hold one through a link.
func SamePath(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

func GitCommonDir(dir string) (string, error) {
	dotgit := filepath.Join(dir, ".git")
	info, err := os.Lstat(dotgit)
	if err != nil {
		return "", fmt.Errorf("%s is not a Git repository (no .git) → run git init there, or clone the workspace again", dir)
	}
	if info.IsDir() {
		return dotgit, nil
	}
	data, err := os.ReadFile(dotgit)
	if err != nil {
		return "", err
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok {
		return "", fmt.Errorf("%s is not a gitdir file", dotgit)
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(dir, gitdir)
	}
	common, err := os.ReadFile(filepath.Join(gitdir, "commondir"))
	if errors.Is(err, os.ErrNotExist) {
		return filepath.Clean(gitdir), nil
	} else if err != nil {
		return "", err
	}
	c := strings.TrimSpace(string(common))
	if !filepath.IsAbs(c) {
		c = filepath.Join(gitdir, c)
	}
	return filepath.Clean(c), nil
}

// LocalStateDir is where a workspace that is not a Git repository keeps its state, relative to the
// owner checkout.
const LocalStateDir = ".aw/state"

// What aw says about a workspace that is not a Git repository: it works, and aw recommends one. aw
// init, aw doctor and aw onboard all say it in these words.
const (
	PlainAdvice = "aw works in a folder that is not a Git repository, and lanes cover the projects, which are. " +
		"But workspace.toml, the hook scripts and the agents' instructions then have no history, diff or undo, " +
		"a team cannot share them, and a change a lane makes to them has no branch: it stays in that lane until someone copies it out. " +
		"aw recommends making the workspace a Git repository. It is not required, and it can be done at any time."
	MakeRepository = `git init && bin/aw setup && git add -A && git commit -m "Add the workspace"`
)

// IsGitRepo reports whether dir has a .git of its own.
func IsGitRepo(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// ConfigDir is where this command's workspace.toml is: the lane root's copy in a lane that has one,
// since that is the change the lane proposes, and otherwise the owner checkout's. Lanes themselves
// are always configured from the owner checkout's.
func (w *Workspace) ConfigDir() string {
	if w.LaneRoot != "" {
		if _, err := os.Stat(filepath.Join(w.LaneRoot, "workspace.toml")); err == nil {
			return w.LaneRoot
		}
	}
	return w.Owner
}

// StateDir is <workspace git dir>/aw, shared by every worktree of the workspace repository. A
// workspace kept as plain files has .aw/state instead, and keeps it there if it becomes a Git
// repository later: its lanes are recorded in it.
func (w *Workspace) StateDir() (string, error) {
	local := filepath.Join(w.Owner, filepath.FromSlash(LocalStateDir))
	if !IsGitRepo(w.Owner) {
		return local, nil
	}
	common, err := GitCommonDir(w.Owner)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(common, "aw")
	if !hasState(dir) && hasState(local) {
		return local, nil
	}
	return dir, nil
}

func hasState(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, "state.db"))
	return err == nil
}

// RehearsalMarker, in a throwaway copy of a workspace that aw rehearse made, says so.
const RehearsalMarker = ".aw/rehearsal"

// RehearsalPrefix starts the name of a rehearsal copy's directory, under the real owner's .worktrees.
const RehearsalPrefix = "rehearsal-"

// IsRehearsal reports whether an owner checkout is a throwaway copy made by aw rehearse. It takes
// both the marker and the place: a marker alone could be written into a real checkout.
func IsRehearsal(owner string) bool {
	if filepath.Base(filepath.Dir(owner)) != ".worktrees" || !strings.HasPrefix(filepath.Base(owner), RehearsalPrefix) {
		return false
	}
	_, err := os.Stat(filepath.Join(owner, filepath.FromSlash(RehearsalMarker)))
	return err == nil
}

// MaterializedPath, in a lane root, lists the workspace files aw copied there because the lane's
// starting commit does not have them, each with its hash.
const MaterializedPath = ".aw/materialized"

// Materialized reads a worktree's list: file hash by path. A worktree without one has none.
func Materialized(worktree string) map[string]string {
	data, err := os.ReadFile(filepath.Join(worktree, filepath.FromSlash(MaterializedPath)))
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if hash, path, ok := strings.Cut(line, "  "); ok {
			out[path] = hash
		}
	}
	return out
}

// HashFile is the hash Materialized records, or "" for a file it cannot read.
func HashFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// UnchangedMaterialized lists the copies still as aw wrote them. A changed copy is someone's work.
func UnchangedMaterialized(worktree string) []string {
	var out []string
	for path, hash := range Materialized(worktree) {
		if HashFile(filepath.Join(worktree, filepath.FromSlash(path))) == hash {
			out = append(out, path)
		}
	}
	return out
}

// WithoutMaterialized removes from `git status --porcelain=v1 -uall` output the copies aw itself put
// in this worktree, new files or changes to tracked ones, so they do not count as uncommitted work.
func WithoutMaterialized(worktree, status string) string {
	unchanged := UnchangedMaterialized(worktree)
	if len(unchanged) == 0 || status == "" {
		return status
	}
	var kept []string
	for _, line := range strings.Split(strings.TrimRight(status, "\n"), "\n") {
		if len(line) > 3 && (line[:3] == "?? " || line[:3] == " M ") && slices.Contains(unchanged, line[3:]) {
			continue
		}
		kept = append(kept, line)
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.Join(kept, "\n") + "\n"
}

// Dir is a lane's directory name: 03, or 103 when lanes.max is over 99 (plan §9).
func LaneDir(n, max int) string {
	if max > 99 {
		return fmt.Sprintf("%03d", n)
	}
	return fmt.Sprintf("%02d", n)
}

// MatchPath matches a slash-separated path against a pattern of the same form, where each segment
// is a path.Match pattern and ** spans any number of directories, none included.
func MatchPath(pattern, p string) bool {
	return MatchSegments(strings.Split(pattern, "/"), strings.Split(p, "/"))
}

// MatchSegments is MatchPath on paths already split into segments.
func MatchSegments(pattern, p []string) bool {
	if len(pattern) == 0 {
		return len(p) == 0
	}
	if pattern[0] == "**" {
		for i := 0; i <= len(p); i++ {
			if MatchSegments(pattern[1:], p[i:]) {
				return true
			}
		}
		return false
	}
	if len(p) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], p[0])
	return ok && err == nil && MatchSegments(pattern[1:], p[1:])
}
