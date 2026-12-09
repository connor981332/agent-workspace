package harness

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/connor981332/agent-workspace/internal/gitx/branches"
	"github.com/connor981332/agent-workspace/internal/gitx/gitenv"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// GitHookNames are the client-side hooks the dispatcher answers for, so a team's hook keeps running
// whichever one it is.
var GitHookNames = []string{
	"applypatch-msg", "pre-applypatch", "post-applypatch", "pre-commit", "pre-merge-commit", "prepare-commit-msg",
	"commit-msg", "post-commit", "pre-rebase", "post-checkout", "post-merge", "pre-push", "pre-auto-gc", "post-rewrite",
	"reference-transaction", "post-index-change",
}

// GitHook is the Git hooks dispatcher (owner-checkout.md, "The Git hooks dispatcher"): aw's own
// check for reference-transaction, then the team's hook of the same name. It runs in a lane only:
// in the owner checkout the dispatcher script never starts aw, so plain Git there needs no aw.
//
// Any error refuses: Git aborts a transaction whose prepared hook exits non-zero.
func GitHook(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "aw git-hook: usage: aw git-hook <hook> [arguments] → the hooks dispatcher (aw setup writes it) runs this")
		return Deny
	}
	name, rest := args[0], args[1:]
	if !slices.Contains(GitHookNames, name) {
		fmt.Fprintf(stderr, "aw git-hook: %q is not a Git hook aw dispatches, so it is refused → run aw setup again\n", name)
		return Deny
	}
	if name == "post-checkout" {
		noteForeignBranch(rest, stderr)
	}
	if name != "reference-transaction" {
		if teamHook(name) != "" {
			if project, lane := unpreparedHere(); project != "" {
				return runUnpreparedHook(name, rest, project, lane, stderr)
			}
		}
		return execTeamHook(name, rest, stderr)
	}
	if len(rest) != 1 {
		fmt.Fprintln(stderr, "aw git-hook: reference-transaction takes its state as its one argument, so this ref update is refused")
		return Deny
	}
	input, err := io.ReadAll(io.LimitReader(stdin, maxPayload+1))
	if err != nil || len(input) > maxPayload {
		fmt.Fprintf(stderr, "aw: the ref update cannot be read (%v), so it is refused\n", err)
		return Deny
	}
	// Decide at prepared only: 2.56 adds preparing, and committed or aborted cannot be refused.
	if rest[0] == "prepared" {
		if err := checkRefs(input); err != nil {
			fmt.Fprintf(stderr, "aw: %v\n", err)
			return Deny
		}
	}
	if rest[0] == "committed" || rest[0] == "aborted" {
		settleRefs(rest[0], input)
	}
	return runTeamHook(name, rest, input, stdout, stderr)
}

// worktreePrivate are refs that belong to one worktree, under refs/.
var worktreePrivate = []string{"refs/bisect/", "refs/worktree/", "refs/rewritten/"}

// laneRefs is what a ref update made from a lane is judged by.
type laneRefs struct {
	stateDir string
	lane     int
	repos    []state.LaneRepo
	here     *state.LaneRepo // the repository this is, or nil when it is none of the lane's
	git      branches.Repo
}

// readLaneRefs reads the lane this runs in. It returns nil in the owner checkout, reached with GIT_DIR
// set, and for aw's own ref updates.
func readLaneRefs() (*laneRefs, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	ws, err := workspace.Find(cwd)
	if err != nil {
		return nil, fmt.Errorf("this ref update is refused: %v", err)
	}
	if ws.LaneRoot == "" {
		return nil, nil
	}
	stateDir, err := ws.StateDir()
	if err != nil {
		return nil, err
	}
	s, err := state.Open(stateDir, state.ReadOnly)
	if err != nil {
		return nil, fmt.Errorf("the state cannot be read (%v), so this ref update is refused → run aw doctor", err)
	}
	defer s.Close()
	if tok := os.Getenv("AW_REF_TOKEN"); tok != "" && validRefToken(s, tok) {
		return nil, nil // aw's own operation
	}
	l := &laneRefs{stateDir: stateDir}
	if l.lane, err = strconv.Atoi(filepath.Base(ws.LaneRoot)); err != nil {
		return nil, fmt.Errorf("%s is not a lane directory, so this ref update is refused", ws.LaneRoot)
	}
	if l.repos, err = state.LaneRepos(s.DB(), l.lane); err != nil {
		return nil, err
	}
	if len(l.repos) == 0 {
		return nil, fmt.Errorf("lane %s has no record in the state, so this ref update is refused → run aw doctor", filepath.Base(ws.LaneRoot))
	}
	if l.git.Common, err = workspace.GitCommonDir(cwd); err != nil {
		return nil, err
	}
	l.git.Git = hookGit
	// The innermost: a project's worktree may be inside the workspace repository's.
	for i := range l.repos {
		if samePath(l.repos[i].Path, cwd) && (l.here == nil || len(l.repos[i].Path) > len(l.here.Path)) {
			l.here = &l.repos[i]
		}
	}
	return l, nil
}

// own are the refs the lane may change: aw's branches for it, and those it made in this repository.
func (l *laneRefs) own() []string {
	var out []string
	if l.here != nil {
		for _, r := range l.here.Owned() {
			out = append(out, headsPrefix+r.Branch)
		}
	}
	for _, r := range l.repos {
		if r.Branch != "" && !slices.Contains(out, headsPrefix+r.Branch) {
			out = append(out, headsPrefix+r.Branch)
		}
	}
	return out
}

const headsPrefix = "refs/heads/"

// claims decides a ref update that is not of a branch recorded as the lane's: a branch that does not
// exist yet becomes the lane's, and so does one of the lane's under a new name, since Git never shows
// this hook the new name of a rename. It returns the record to make.
func (l *laneRefs) claims(new, ref string) (state.LaneBranch, bool) {
	name, ok := strings.CutPrefix(ref, headsPrefix)
	if !ok || l.here == nil || l.here.Branch == "" || name == branches.BaseName(*l.here) {
		return state.LaneBranch{}, false
	}
	if l.git.Exists(ref) {
		return l.git.Renamed(*l.here, name)
	}
	return state.LaneBranch{Branch: name}, !isZero(new)
}

func checkRefs(input []byte) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	if os.Getenv("GIT_DIR") == "." {
		// git receive-pack: a push into this repository, such as git push . HEAD:main from a lane. It
		// runs in the Git directory, so nothing here says which checkout it came from.
		refused, err := refusedLines(input, nil, cwd)
		if err != nil || len(refused) == 0 {
			return err
		}
		return fmt.Errorf("a push into this repository cannot be traced to a checkout, so it is refused: %s → update the branch from the owner checkout, with git merge or git branch", strings.Join(refNames(refused), ", "))
	}
	l, err := readLaneRefs()
	if err != nil || l == nil {
		return err
	}
	lines, err := refusedLines(input, l.own(), l.git.Common)
	if err != nil {
		return err
	}
	var made []state.LaneBranch
	var refused []string
	for _, u := range lines {
		if isZero(u.new) && strings.HasPrefix(u.ref, headsPrefix) && !l.git.Exists(u.ref) {
			// Deleting what is not there changes nothing. Older Git (2.34 and 2.39 do) deletes a packed branch in
			// two transactions, and after the first the branch is no longer recorded as the lane's.
			continue
		}
		if b, ok := l.claims(u.new, u.ref); ok {
			made = append(made, b)
		} else {
			refused = append(refused, u.ref)
		}
	}
	if len(refused) > 0 {
		return l.refusal(refused)
	}
	if len(made) == 0 {
		return nil
	}
	// Recorded before Git commits it, so that no branch of a lane's exists that aw does not know of.
	err = l.write(func(tx *sql.Tx) error {
		for _, b := range made {
			if err := state.AddLaneBranch(tx, l.lane, l.here.Project, b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return problem.Errorf("the lane's new branch %s could not be recorded (%w), so this ref update is refused", made[0].Branch, err).WithFix("try again")
	}
	return nil
}

func (l *laneRefs) write(fn func(*sql.Tx) error) error {
	s, err := state.Open(l.stateDir, state.ReadWrite)
	if err != nil {
		return err
	}
	defer s.Close()
	return s.Write(context.Background(), fn)
}

// settleRefs runs after a transaction. A branch the lane made that is no longer there, deleted,
// renamed or never made after all, stops being the lane's, so that one made later under its name is
// not taken for it. Nothing can be refused here, and a record left behind only protects.
func settleRefs(phase string, input []byte) {
	updates, err := refUpdates(input)
	if err != nil {
		return
	}
	updates = slices.DeleteFunc(updates, func(u refUpdate) bool {
		return !strings.HasPrefix(u.ref, headsPrefix) || (phase == "committed" && !isZero(u.new))
	})
	if len(updates) == 0 || os.Getenv("GIT_DIR") == "." {
		return
	}
	l, err := readLaneRefs()
	if err != nil || l == nil || l.here == nil {
		return
	}
	var gone []string
	for _, u := range updates {
		name := strings.TrimPrefix(u.ref, headsPrefix)
		if slices.ContainsFunc(l.here.Others, func(b state.LaneBranch) bool { return b.Branch == name && !b.Gone }) && !l.git.Exists(u.ref) {
			gone = append(gone, name)
		}
	}
	if len(gone) == 0 {
		return
	}
	_ = l.write(func(tx *sql.Tx) error {
		for _, name := range gone {
			if err := state.LaneBranchGone(tx, l.lane, l.here.Project, name); err != nil {
				return err
			}
		}
		return nil
	})
}

// noteForeignBranch says, after a checkout in a lane, that the branch is not one of the lane's: looking
// at it is fine, and a commit on it would be refused.
func noteForeignBranch(args []string, stderr io.Writer) {
	if len(args) != 3 || args[2] != "1" || os.Getenv("AW_REF_TOKEN") != "" {
		return
	}
	head, err := os.ReadFile(filepath.Join(os.Getenv("GIT_DIR"), "HEAD"))
	ref, ok := strings.CutPrefix(strings.TrimSpace(string(head)), "ref: ")
	if err != nil || !ok || ref == headsPrefix+".invalid" { // the reftable backend's placeholder
		return
	}
	l, err := readLaneRefs()
	if err != nil || l == nil || l.here == nil || slices.Contains(l.own(), ref) {
		return
	}
	name := strings.TrimPrefix(ref, headsPrefix)
	if _, ok := l.git.Renamed(*l.here, name); ok {
		return
	}
	fmt.Fprintf(stderr, "aw: note: %s is not a branch this lane made, so it can be read here but not committed to. To work from it: git switch -c <new-name>\n", name)
}

// refUpdate is one line of a transaction.
type refUpdate struct{ old, new, ref string }

func refUpdates(input []byte) ([]refUpdate, error) {
	var out []refUpdate
	for _, line := range strings.Split(strings.TrimSpace(string(input)), "\n") {
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 3 {
			return nil, fmt.Errorf("the ref update %q cannot be read, so it is refused", line)
		}
		out = append(out, refUpdate{f[0], f[1], f[2]})
	}
	return out, nil
}

func refNames(updates []refUpdate) []string {
	var out []string
	for _, u := range updates {
		out = append(out, u.ref)
	}
	return out
}

// refusedLines are the updates of a transaction that the rule does not allow.
func refusedLines(input []byte, own []string, common string) ([]refUpdate, error) {
	updates, err := refUpdates(input)
	return slices.DeleteFunc(updates, func(u refUpdate) bool { return refAllowed(u.old, u.new, u.ref, own, common) }), err
}

func (l *laneRefs) refusal(refs []string) error {
	hint := "git switch -c <new-name> starts a branch of the lane's own from here"
	if l.here != nil && l.here.Branch != "" {
		branch := l.here.Branch
		// Refusing the second half of git branch -M, replacing someone else's branch, makes Git stop with
		// the first half done: the lane's branch is gone, and only the log it set aside says where it was.
		if at := l.git.Renaming(); at != "" {
			for _, r := range l.here.Owned() {
				if !l.git.Exists(headsPrefix + r.Branch) {
					return problem.Errorf("a lane may change only its own branches, so replacing %s is refused, and Git stopped halfway through the rename", strings.Join(refs, ", ")).
						WithFix(fmt.Sprintf("git branch %s %s brings the lane's branch back as it was; then rename it to a name that is free", r.Branch, at))
				}
			}
		}
		if base := branches.BaseName(*l.here); slices.Contains(refs, headsPrefix+base) && !l.git.Exists(headsPrefix+base) {
			hint = fmt.Sprintf("%s is the branch lanes are merged into, so choose another name; to look at it, git switch --detach %s", base, strings.TrimPrefix(l.here.BaseRef, "refs/remotes/"))
		} else if len(l.here.Owned()) == 1 && !l.git.Exists(headsPrefix+branch) {
			// Renamed, most likely, with no reflog to tell by.
			return fmt.Errorf("a lane may change only its own branches, so this ref update is refused: %s. The lane's branch, %s, does not exist (renamed?) → git branch %s HEAD && git switch %s; to publish under another name, run bin/aw push --as <name>",
				strings.Join(refs, ", "), branch, branch, branch)
		}
	}
	if slices.Contains(refs, "refs/stash") {
		hint = "the stash is shared by every worktree, so commit to the lane's branch instead"
	} else if !slices.ContainsFunc(refs, func(r string) bool { return strings.HasPrefix(r, headsPrefix) }) {
		hint = "leave them to the human: they are shared with the owner checkout and every lane"
	}
	return fmt.Errorf("a lane may change only its own branches, so this ref update is refused: %s → %s", strings.Join(refs, ", "), hint)
}

// hookGit runs Git where the hook runs, for a repository whose refs aw cannot read itself.
func hookGit(args ...string) (string, error) {
	path := ""
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if info, err := os.Stat(filepath.Join(dir, "git")); err == nil && filepath.IsAbs(dir) && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			path = filepath.Join(dir, "git")
			break
		}
	}
	if path == "" {
		return "", errors.New("git is not on PATH")
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	defer null.Close()
	r, w, err := os.Pipe()
	if err != nil {
		return "", err
	}
	defer r.Close()
	proc, err := os.StartProcess(path, append([]string{"git"}, args...), &os.ProcAttr{Files: []*os.File{null, w, null}, Env: os.Environ()})
	w.Close()
	if err != nil {
		return "", err
	}
	out, readErr := io.ReadAll(r)
	st, err := proc.Wait()
	if err != nil {
		return "", err
	}
	if !st.Success() {
		return "", fmt.Errorf("git %s: %s", args[0], st)
	}
	return string(out), readErr
}

// refAllowed is the rule for a ref update made from a lane (S3 and docs/dev/spikes.md).
func refAllowed(old, new, ref string, own []string, common string) bool {
	// Unchanged. Zero to zero is not: git branch -D reports a deletion that way, because an old value
	// of zero only means the caller did not check it.
	if old == new && !isZero(new) {
		return true
	}
	if !strings.Contains(ref, "/") || strings.HasPrefix(ref, "refs/remotes/") || slices.Contains(own, ref) {
		return true // HEAD and the other pseudo-refs are private to the worktree
	}
	for _, p := range worktreePrivate {
		if strings.HasPrefix(ref, p) {
			return true
		}
	}
	return unchangedByPacking(old, new, ref, common)
}

// unchangedByPacking recognizes git pack-refs (and so git gc), which touches every ref in two
// transactions: writing its current value to packed-refs (zero → value), then removing the loose
// copy (value → zero). Neither changes what the ref resolves to. A real deletion of a packed ref
// has no loose copy, and -f to a new value does not match the current one.
func unchangedByPacking(old, new, ref, common string) bool {
	loose := branches.Loose(common, ref)
	switch {
	case isZero(old) && !isZero(new):
		return new == loose || (loose == "" && new == branches.Packed(common, ref))
	case !isZero(old) && isZero(new):
		return loose == old && branches.Packed(common, ref) == old
	}
	return false
}

var zeroOID = regexp.MustCompile(`^0+$`)

func isZero(oid string) bool { return zeroOID.MatchString(oid) }

// validRefToken checks a token aw recorded in state for its own ref updates (S3).
func validRefToken(s *state.Store, token string) bool {
	expires, err := s.Meta(state.RefTokenKey(token))
	if err != nil || expires == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, expires)
	return err == nil && time.Now().Before(t)
}

// teamHook is the team's hook of this name, if it has one. AW_TEAM_HOOKS is set by the dispatcher
// script; a relative path is relative to the worktree, where Git runs hooks.
func teamHook(name string) string {
	dir := os.Getenv("AW_TEAM_HOOKS")
	if dir == "" {
		return ""
	}
	path := filepath.Join(dir, name)
	if info, err := os.Stat(path); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		return ""
	}
	return path
}

// execTeamHook replaces this process with the team's hook, which inherits stdin and stdout.
func execTeamHook(name string, args []string, stderr io.Writer) int {
	path := teamHook(name)
	if path == "" {
		return Allow
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		fmt.Fprintf(stderr, "aw: the team's %s hook cannot be found (%v), so it is refused\n", name, err)
		return Deny
	}
	err = syscall.Exec(abs, append([]string{abs}, args...), worktreeHookEnv())
	fmt.Fprintf(stderr, "aw: the team's %s hook cannot start (%v), so it is refused\n", name, err)
	return Deny
}

// runTeamHook runs the team's hook with the input aw already read from stdin.
func runTeamHook(name string, args []string, input []byte, stdout, stderr io.Writer) int {
	path := teamHook(name)
	if path == "" {
		return Allow
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		fmt.Fprintf(stderr, "aw: the team's %s hook cannot be found (%v), so it is refused\n", name, err)
		return Deny
	}
	r, w, err := os.Pipe()
	if err != nil {
		fmt.Fprintf(stderr, "aw: %v\n", err)
		return Deny
	}
	proc, err := os.StartProcess(abs, append([]string{abs}, args...), &os.ProcAttr{Files: []*os.File{r, os.Stdout, os.Stderr}, Env: worktreeHookEnv()})
	r.Close()
	if err != nil {
		w.Close()
		fmt.Fprintf(stderr, "aw: the team's %s hook cannot start (%v), so it is refused\n", name, err)
		return Deny
	}
	go func() {
		w.Write(input) //nolint:errcheck // a hook that does not read its input is not an error
		w.Close()
	}()
	st, err := proc.Wait()
	if err != nil {
		fmt.Fprintf(stderr, "aw: the team's %s hook: %v\n", name, err)
		return Deny
	}
	if !st.Success() {
		return Deny
	}
	return Allow
}

// worktreeHookEnv is the environment a team hook gets: Git's, without what only a linked worktree
// adds (gitenv.ForWorktreeHook).
func worktreeHookEnv() []string {
	cwd, _ := os.Getwd()
	return gitenv.ForWorktreeHook(os.Environ(), cwd)
}

// unpreparedHere is the project this lane worktree belongs to, and the lane's name, when its setup
// still waits for its first use (lazy setup): its install and setup hooks have not run, so a
// repository's own hook that needs them is likely to fail. It reads the state only when the team has
// a hook to run, and "" means set up, or not known.
func unpreparedHere() (project, lane string) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", ""
	}
	ws, err := workspace.Find(cwd)
	if err != nil || ws.LaneRoot == "" {
		return "", ""
	}
	n, err := strconv.Atoi(filepath.Base(ws.LaneRoot))
	if err != nil {
		return "", ""
	}
	stateDir, err := ws.StateDir()
	if err != nil {
		return "", ""
	}
	s, err := state.Open(stateDir, state.ReadOnly)
	if err != nil {
		return "", ""
	}
	defer s.Close()
	l, err := state.LaneByNumber(s.DB(), n)
	if err != nil {
		return "", ""
	}
	repos, err := state.LaneRepos(s.DB(), n)
	if err != nil {
		return "", ""
	}
	here := ""
	for _, r := range repos {
		if r.Project != "" && samePath(r.Path, cwd) {
			here = r.Project
		}
	}
	if here == "" {
		return "", ""
	}
	steps, err := state.Steps(s.DB(), n, l.Generation)
	if err != nil {
		return "", ""
	}
	for _, st := range steps {
		p, _, _ := strings.Cut(st.Name, ".")
		if p == here && st.Status == state.StepPending && !strings.HasSuffix(st.Name, ".prepare") {
			return here, l.Name
		}
	}
	return "", ""
}

// samePath reports whether dir is a or inside it, through links.
func samePath(a, dir string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rd, errD := filepath.EvalSymlinks(dir)
	if errA != nil || errD != nil {
		return false
	}
	return rd == ra || strings.HasPrefix(rd, ra+string(filepath.Separator))
}

// runUnpreparedHook runs the team's hook in a project whose setup has not run yet, as a child rather
// than in aw's place, so that when it fails aw can say what is likely missing. Its status is passed
// on, as with exec.
func runUnpreparedHook(name string, args []string, project, lane string, stderr io.Writer) int {
	abs, err := filepath.Abs(teamHook(name))
	if err != nil {
		fmt.Fprintf(stderr, "aw: the team's %s hook cannot be found (%v), so it is refused\n", name, err)
		return Deny
	}
	proc, err := os.StartProcess(abs, append([]string{abs}, args...), &os.ProcAttr{Files: []*os.File{os.Stdin, os.Stdout, os.Stderr}, Env: worktreeHookEnv()})
	if err != nil {
		fmt.Fprintf(stderr, "aw: the team's %s hook cannot start (%v), so it is refused\n", name, err)
		return Deny
	}
	st, err := proc.Wait()
	if err != nil {
		fmt.Fprintf(stderr, "aw: the team's %s hook: %v\n", name, err)
		return Deny
	}
	if st.Success() {
		return Allow
	}
	fmt.Fprintf(stderr, "aw: project %s is not set up in lane %s yet, and its %s hook may need what setup installs → run bin/aw setup %s --project %s, then try again\n", project, lane, name, lane, project)
	if code := st.ExitCode(); code > 0 {
		return code
	}
	return Deny
}
