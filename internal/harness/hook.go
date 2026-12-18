// Package harness turns a harness's hook call into a decision (architecture.md, "Policy engine"):
// the adapter normalizes the payload, the workspace's configuration and state give the scope, and
// the policy decides. Any error is a deny.
//
// This package is on the hot path: it may not import os/exec or net, and it never writes.
package harness

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/harness/descriptor"
	"github.com/connor981332/agent-workspace/internal/platform"
	"github.com/connor981332/agent-workspace/internal/policy"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/shell"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/timing"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// Harnesses are the tier-1 harnesses, whose hooks aw enforces: every harness in the descriptor table.
var Harnesses = descriptor.Names()

// Exit codes of a hook call. Harnesses and Git read 2 as a refusal.
const (
	Allow = 0
	Deny  = 2
)

const maxPayload = 4 << 20

// Hook handles aw hook <harness> <event>. version is this binary's, which keys the config cache.
func Hook(args []string, version string, stdin io.Reader, stdout, stderr io.Writer) int {
	t := timing.Start()
	code := hook(args, version, stdin, stdout, stderr, t)
	if timing.Debug() {
		t.Report(stderr, "hook")
	}
	return code
}

func hook(args []string, version string, stdin io.Reader, stdout, stderr io.Writer, t *timing.Recorder) int {
	refuse := func(err error) int {
		fmt.Fprintf(stderr, "aw: this call is refused: %v\n", err)
		return Deny
	}
	if len(args) < 2 {
		return refuse(errors.New("usage: aw hook <harness> <event> → check the harness's hook configuration (aw setup writes it)"))
	}
	declared := declarativeAdapter(args[0], version)
	if declared == nil && !slices.Contains(Harnesses, args[0]) {
		return refuse(fmt.Errorf("%q is not a supported harness (%v) → check the harness's hook configuration", args[0], Harnesses))
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, maxPayload+1))
	if err != nil {
		return refuse(fmt.Errorf("reading the hook payload: %v", err))
	}
	if len(raw) > maxPayload {
		return refuse(errors.New("the hook payload is larger than 4 MB"))
	}
	p, a, err := Normalize(args[0], args[1], raw)
	if declared != nil {
		p, a, err = normalizeWith(declared, args[1], raw)
	}
	if err != nil {
		return refuse(err)
	}
	t.Mark("payload")

	if p.Event == SessionEnd && p.Session != "" {
		if ws, e := workspace.Find(p.Cwd); e == nil {
			if dir, e := ws.StateDir(); e == nil {
				_ = state.EndHousekeeping(dir, p.Harness, p.Session)
			}
		}
		return Allow
	}
	if p.Event == UserPrompt {
		capturePurpose(p) // advice for the dashboard: whatever happens here, the prompt goes through
		return Allow
	}
	if p.Event == Stop && p.Harness == "codex" {
		clearApprovalWaiting(p)
		return Allow
	}
	if p.Event == PermissionRequest {
		noteAsked(p) // Codex is asking the human: aw approve may now run the call it stands for
		return Allow // and Codex's own prompt decides
	}
	if p.Event != PreToolUse && p.Event != SessionStart {
		return Allow // no tool call to decide
	}
	scope, notes, err := resolveScope(p, version, t)
	if err != nil {
		return refuse(err)
	}
	if scope == nil {
		return Allow // not in a workspace: nothing here is aw's to protect
	}
	if p.Event == SessionStart {
		fmt.Fprintln(stdout, startContext(*scope)+notesContext(notes.open)+personalContext(scope.Namespace))
		return Allow
	}
	// Codex asks through its own approval prompt, for a shell command, once aw can rewrite the call.
	viaApproval := a.name == "codex" && p.Call.Tool == policy.Shell
	scope.AskSupported = a.ask || p.CanAsk || viaApproval
	d := policy.Decide(*scope, p.Call)
	if d.Verdict == policy.Ask && viaApproval {
		rewritten, ok := codexApproval(p, *scope, notes.stateDir, d)
		if !ok {
			scope.AskSupported = false
			d = policy.Decide(*scope, p.Call)
		} else {
			t.Mark("decide")
			if notes.waiting != "" {
				_ = state.RecordSessionWaiting(notes.stateDir, notes.session, "")
			}
			if notes.touch > 0 {
				_ = state.TouchLeases(notes.stateDir, notes.touch) // as for any other call
			}
			fmt.Fprintln(stdout, rewritten)
			return Allow
		}
	}
	t.Mark("decide")
	if d.Verdict == policy.Ask && scope.AskSupported && (d.Rule == "owner-only" || d.Rule == "team-guard") && p.Session != "" {
		OfferGrants(notes.stateDir, p.Harness+":"+p.Session, p.Call.Command, p.Cwd)
	}
	code := a.reply(p, d, stdout, stderr)
	// A question for the human shows as waiting on you until the session's next call (best effort).
	switch {
	case notes.session == 0:
	case d.Verdict == policy.Ask:
		_ = state.RecordSessionWaiting(notes.stateDir, notes.session, waitingText(d.Message()))
	case notes.waiting != "":
		_ = state.RecordSessionWaiting(notes.stateDir, notes.session, "")
	}
	if d.Verdict == policy.Allow {
		d.Note = strings.Join(append(slices.DeleteFunc([]string{d.Note}, func(s string) bool { return s == "" }), besideNotes(*scope, p, notes)...), "\n")
	}
	if d.Verdict == policy.Allow && a.notify != nil && (len(notes.pending) > 0 || d.Note != "") {
		var text []string
		if d.Note != "" {
			text = append(text, d.Note)
			if notes.hintSession != "" {
				for _, project := range scope.Unprepared {
					if strings.Contains(d.Note, policy.UnpreparedHint(project)) {
						_ = state.RecordUnpreparedHint(notes.stateDir, notes.hintSession, project) // best effort: told again next time
					}
				}
			}
		}
		ids := make([]int, 0, len(notes.pending))
		for _, n := range notes.pending {
			text = append(text, fmt.Sprintf("[aw notification %d] %s", n.ID, n.Message))
			ids = append(ids, n.ID)
		}
		a.notify(strings.Join(text, "\n"), stdout)
		if len(ids) > 0 {
			_ = state.MarkDelivered(notes.stateDir, ids) // an undelivered message is sent again (S6)
		}
	}
	if notes.touch > 0 {
		_ = state.TouchLeases(notes.stateDir, notes.touch) // best effort: the next call tries again
	}
	return code
}

// pendingNotes are a lane's notifications, waiting to go out with this tool call (R43).
type pendingNotes struct {
	pending  []state.Notification
	stateDir string
	touch    int          // the lane whose leases to mark active, or 0
	open     []state.Note // the lane's open notes, read when a session starts
	session  int          // the session's record, or 0
	// hintSession names the session and lane generation that hints about unprepared projects are
	// recorded for, or "" when the harness gives no session ID.
	hintSession string
	waiting     string // what the session last asked the human
	// The lane's number and generation, and where its worktrees are, for besideNotes.
	lane, generation int
	places           []place
}

// activityEvery is how often a tool call records activity on the lane's leases.
const activityEvery = 30 * time.Second

// resolveScope builds the policy's scope from the workspace around the call's directory: its
// configuration (from the cache when it is current) and its state, read-only.
//
// A session's scope comes from its record, wherever it runs from (docs/spec/sessions.md): its lane,
// pair, or unattached. A session with no record yet gets one from where it is now, which is where it
// started: a lane root gives that lane, and the owner checkout gives a pair session, or an unattached
// one with owner_sessions = "lane". Only a harness that gives no session ID
// is placed by its directory on every call.
func resolveScope(p Payload, version string, t *timing.Recorder) (*policy.Scope, pendingNotes, error) {
	dir := p.Cwd
	if !filepath.IsAbs(dir) {
		return nil, pendingNotes{}, fmt.Errorf("the payload's working directory %q is not absolute", dir)
	}
	ws, err := workspace.Find(dir)
	if err != nil {
		var nf *workspace.NotFoundError
		if errors.As(err, &nf) {
			return nil, pendingNotes{}, nil
		}
		return nil, pendingNotes{}, err
	}
	stateDir, err := ws.StateDir()
	if err != nil {
		return nil, pendingNotes{}, err
	}
	t.Mark("workspace")

	cfg, err := config.ReadCache(filepath.Join(stateDir, "config.cache"), version)
	broken := ""
	if err != nil {
		if cfg, err = config.Load(ws.Owner); err != nil {
			// The session's role still comes from the state, so that the way back out is open.
			broken, cfg = err.Error(), &config.Config{}
		}
		t.Mark("config")
	} else {
		t.Mark("config-cache")
	}

	scope := &policy.Scope{Broken: broken, Role: policy.Unattached, Owner: ws.Owner, Namespace: cfg.Workspace.Namespace}
	scope.ArchiveTargets = func(id, to string) ([]string, error) {
		a, e := state.ReadFileArchive(stateDir, id)
		if e != nil {
			return nil, e
		}
		if a.Workspace != ws.Owner {
			return nil, fmt.Errorf("archive belongs to another workspace")
		}
		return state.FileArchiveTargets(a, to)
	}
	if p.Session != "" {
		scope.Session = p.Harness + ":" + p.Session
	}
	// With the configuration unreadable, the default applies: the session that is here is the one that
	// can repair it.
	scope.PairDefault = cfg.User.PairByDefault() || broken != ""
	scope.LaneHeld = func(ref string) bool {
		s, err := state.Open(stateDir, state.ReadOnly)
		if errors.Is(err, state.ErrNoState) {
			return false // no lanes yet
		} else if err != nil {
			return true
		}
		defer s.Close()
		_, held := sessions.HeldByAnother(s.DB(), ref, p.Harness, p.Session)
		return held
	}
	for name, pr := range cfg.Projects {
		for _, sec := range pr.Secrets {
			scope.Secrets = append(scope.Secrets, filepath.Join(ws.Owner, pr.Directory, sec))
		}
		for sname, sv := range pr.Servers {
			scope.Servers = append(scope.Servers, policy.ServerCommand{Name: name + "." + sname, Words: strings.Fields(sv.Command)})
		}
	}

	if f := strings.Fields(cfg.User.Multiplexer.Command); len(f) > 0 {
		scope.MuxProgram = filepath.Base(f[0])
	}
	scope.Guards = ConfigGuards(cfg)

	scope.Publication = cfg.Publication.Allow
	scope.Safeguards = cfg.Safeguards.Enable

	s, err := state.Open(stateDir, state.ReadOnly)
	switch {
	case errors.Is(err, state.ErrNoState):
		// Before setup there is no state, and nothing is attached.
		scope.NotSetUp = true
	case err != nil:
		return scope, pendingNotes{}, err
	default:
		defer s.Close()
		if s.Newer() {
			return scope, pendingNotes{}, s.ReadOnly()
		}
	}
	t.Mark("state")

	n, attached := 0, false
	own := pendingNotes{stateDir: stateDir}
	if s != nil {
		at, err := attachment(s, stateDir, p)
		if err != nil {
			return nil, pendingNotes{}, err
		}
		own.session, own.waiting = at.id, at.waiting
		grant, active := sessions.CurrentGrant(s.DB(), ws.Owner, at.rec)
		scope.Housekeeping = active
		if active {
			scope.HousekeepingExpires = "session end or process death"
			if grant.Expires != nil {
				scope.HousekeepingExpires = grant.Expires.Format(time.RFC3339)
			}
		}
		scope.HousekeepingRetries = map[int]string{}
		if scope.Housekeeping && strings.Contains(p.Call.Command, "--retry") {
			entries, e := state.OpenJournal(s.DB())
			if e == nil {
				for _, entry := range entries {
					scope.HousekeepingRetries[entry.ID] = entry.Kind
				}
			}
		}
		if ws.LaneRoot == "" && state.DelegationActive(s.DB()) {
			scope.Delegated, scope.DelegatedCommands = true, cfg.Delegation.Maintenance
		}
		if at.pair {
			scope.Role = policy.Pair
			return scope, own, nil
		}
		n, attached = at.lane, at.lane > 0
		if at.stale && ws.LaneRoot != "" {
			return nil, pendingNotes{}, fmt.Errorf("the lane at %s has moved on to other work since this session attached → go back to the owner checkout, and run bin/aw attach \"<what you are working on>\"", ws.LaneRoot)
		}
		if at.known && !attached {
			// Its record says it is not in a lane: where it runs from changes nothing.
			if sessions.Paired(at.rec, scope.PairDefault) {
				scope.Role = policy.Pair
			}
			scope.PreviousLane = at.previous
			return scope, own, nil
		}
	}
	record := false
	if !attached {
		// No record: where the session is now decides, and is recorded as where it started.
		record = s != nil && p.Session != ""
		if ws.LaneRoot == "" {
			if scope.PairDefault {
				scope.Role = policy.Pair
			}
			if record {
				recordStart(stateDir, p, state.Session{Home: state.HomeUnattached})
			}
			return scope, own, nil
		}
		if n, err = strconv.Atoi(filepath.Base(ws.LaneRoot)); err != nil || s == nil {
			return nil, pendingNotes{}, fmt.Errorf("%s is a lane root with no record in the state → run aw doctor", ws.LaneRoot)
		}
	}
	root, dirName := ws.LaneRoot, workspace.LaneDir(n, cfg.Lanes.Max)
	if attached || root == "" {
		root = filepath.Join(ws.Owner, ".worktrees", dirName)
		if broken != "" {
			// How wide the number is depends on lanes.max, which could not be read.
			if wide := workspace.LaneDir(n, 100); dirExists(filepath.Join(ws.Owner, ".worktrees", wide)) {
				dirName = wide
				root = filepath.Join(ws.Owner, ".worktrees", dirName)
			}
		}
	}
	lane, err := state.LaneByNumber(s.DB(), n)
	if err != nil {
		return nil, pendingNotes{}, fmt.Errorf("lane %s has no record in the state (%v) → run aw doctor", dirName, err)
	}
	repos, err := state.LaneRepos(s.DB(), n)
	if err != nil {
		return nil, pendingNotes{}, err
	}
	if record && lane.State != state.LanePool {
		recordStart(stateDir, p, state.Session{Home: state.HomeLane, Lane: n, LaneGeneration: lane.Generation, Purpose: lane.Purpose})
	}
	scope.Role = policy.Lane
	scope.LaneRoot = root
	scope.LaneName = lane.Name
	scope.LaneDirs = []string{shell.Resolve(root), shell.Resolve(filepath.Join(stateDir, "lanes", dirName))}
	// A lane's own work: a delegation is the owner checkout's.
	scope.Delegated, scope.DelegatedCommands = false, nil
	scope.Housekeeping = false
	own.lane, own.generation = n, lane.Generation
	own.places = []place{{scope.LaneDirs[0], "."}}
	for _, r := range repos {
		dir := shell.Resolve(r.Path)
		if pr := cfg.Projects[r.Project]; pr != nil {
			own.places = append(own.places, place{dir, pr.Directory})
		} else if r.Project == "" {
			own.places = append(own.places, place{dir, "."})
		}
		scope.LaneDirs = append(scope.LaneDirs, dir)
		for _, b := range r.Owned() {
			if !slices.Contains(scope.LaneBranches, b.Branch) {
				scope.LaneBranches = append(scope.LaneBranches, b.Branch)
			}
			if b.Published != "" && !slices.Contains(scope.PublishedBranches, b.Published) {
				scope.PublishedBranches = append(scope.PublishedBranches, b.Published)
			}
		}
		if pr := cfg.Projects[r.Project]; pr != nil && len(pr.Publication) > 0 {
			if scope.ProjectPublication == nil {
				scope.ProjectPublication = map[string][]string{}
			}
			scope.ProjectPublication[dir] = pr.Publication
		}
	}
	// Projects the lane has not checked out yet (lazy worktrees), by where their link would be.
	have := map[string]bool{}
	for _, r := range repos {
		have[r.Project] = true
	}
	for name, pr := range cfg.Projects {
		if pr.Directory == "." || pr.Lanes == "shared" || have[name] {
			continue
		}
		if scope.NotCheckedOut == nil {
			scope.NotCheckedOut = map[string]string{}
		}
		scope.NotCheckedOut[filepath.Join(shell.Resolve(root), filepath.FromSlash(pr.Directory))] = name
	}
	// Projects whose setup waits for their first use, so that a command run there directly is told.
	if cfg.Lanes.Setup != "eager" {
		var told map[string]bool
		if p.Session != "" {
			own.hintSession = fmt.Sprintf("%s/%s/%d/%d", p.Harness, p.Session, n, lane.Generation)
			told = state.UnpreparedHinted(s.DB(), own.hintSession)
		}
		if steps, err := state.Steps(s.DB(), n, lane.Generation); err == nil {
			for _, st := range steps {
				project, _, _ := strings.Cut(st.Name, ".")
				if st.Status != state.StepPending || st.Name == "prepare" || project == "data" || strings.HasSuffix(st.Name, ".prepare") || told[project] {
					continue
				}
				for _, r := range repos {
					if r.Project == project {
						if scope.Unprepared == nil {
							scope.Unprepared = map[string]string{}
						}
						scope.Unprepared[shell.Resolve(r.Path)] = project
					}
				}
			}
		}
	}
	if role, ok := cfg.RoleNamed(lane.Role); ok {
		scope.RoleAllow, scope.RoleDeny = role.Allow, role.Deny
		scope.RoleName, scope.RoleInstructions = lane.Role, role.Instructions
	}
	notes := own
	if notes.pending, err = state.PendingNotifications(s.DB(), n); err != nil {
		return nil, pendingNotes{}, err
	}
	if p.Event == SessionStart {
		// Only when a session starts or resumes, as after a compaction: the agent's memory of what
		// it left to do may be gone, and the lane's notes are not.
		notes.open, _ = state.OpenNotes(s.DB(), n, lane.Generation)
	}
	if oldest, err := state.OldestActivity(s.DB(), n); err == nil && oldest != "" {
		if t, err := time.Parse(time.RFC3339Nano, oldest); err == nil && time.Since(t) > activityEvery {
			notes.touch = n
		}
	}
	return scope, notes, nil
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// attached is a hook call's session's scope, from its record: a lane, a pair session, or neither.
// known says there is a record, so the directory decides nothing. stale means the session's lane
// has since moved on, or been recycled or destroyed (architecture.md, step 2: a stale session cannot
// act on it). previous is the purpose of a lane it released, which it may attach to again.
type attached struct {
	rec      state.Session
	lane     int
	pair     bool
	stale    bool
	known    bool
	previous string
	id       int    // the session's record
	waiting  string // what it last asked the human
}

// recordStart records a session aw has no record of, from where it is now (state.RecordSessionStart).
// It never waits: a busy database is tried again on the next call.
func recordStart(stateDir string, p Payload, s state.Session) {
	s.Harness, s.HarnessSession = p.Harness, p.Session
	if pid := platform.HarnessAncestor(os.Getpid(), p.Harness); pid > 0 {
		if start, err := platform.SessionProcessIdentity(pid); err == nil {
			s.PID, s.PIDStart = pid, start
		}
	}
	if s.Home == state.HomeLane && s.PID == 0 {
		// A hold with no process to watch would never end, and keep the lane from sweep forever. The
		// session still has the lane's scope; aw attach makes it hold the lane, with its process.
		s.Released = state.Now()
	}
	_ = state.RecordSessionStart(stateDir, s)
}

// attachment finds what a hook call's session is attached to.
//
// On a session's first hook call it records the harness's own session ID (aw new only knows the one
// it made up), and the session's process when that was not known; a harness's tool commands may be
// unable to see it, but a hook can. Neither waits: a busy database is tried again on the next call.
func attachment(s *state.Store, stateDir string, p Payload) (attached, error) {
	rec, adopted, err := sessions.Lookup(s.DB(), os.Getenv, p.Harness, p.Session)
	inherited := false
	if errors.Is(err, state.ErrNotFound) && p.Session != "" {
		// A plain harness can /clear without AW_SESSION. Preserve this exact process's scope;
		// its new ID must not get a different scope from the directory of its next hook.
		if pid := platform.HarnessAncestor(os.Getpid(), p.Harness); pid > 0 {
			if start, e := platform.SessionProcessIdentity(pid); e == nil {
				rec, err = state.SessionByProcess(s.DB(), p.Harness, pid, start)
				if err == nil {
					rec.HarnessSession, rec.PID, rec.PIDStart, rec.Joined = p.Session, pid, start, nil
					_ = state.RecordSessionStart(stateDir, rec) // one write also transfers the process
					inherited = true                            // even a busy database cannot change this call's scope
				}
			}
		}
	}
	if errors.Is(err, state.ErrNotFound) {
		return attached{}, nil
	}
	if err != nil {
		return attached{}, err
	}
	current := attached{rec: rec, known: true, pair: rec.Pair, id: rec.ID, waiting: rec.Waiting}
	if !rec.Pair && (rec.Lane > 0 || rec.LaneGeneration > 0) {
		// A lane, or one recycled or destroyed since (its number is cleared, its generation kept).
		l, err := state.LaneByNumber(s.DB(), rec.Lane)
		switch {
		case rec.Lane == 0 || errors.Is(err, state.ErrNotFound) || (err == nil && l.Generation != rec.LaneGeneration):
			// Whatever is there now is not its own. A session that had left it is simply unattached.
			current.stale = rec.Released == "" || rec.Home == state.HomeLane
		case err != nil:
			return attached{}, err
		case rec.InLane(l):
			current.lane = rec.Lane
		default:
			current.previous = l.Purpose
		}
	}
	if inherited {
		return current, nil
	}
	// Adoption and process registration are one write. In particular, SessionStart must not join
	// the PID and return before adopting aw new's made-up ID (#167).
	starting := p.Event == SessionStart
	if !starting && (!sessions.Running(rec) || (!adopted && rec.PID > 0)) {
		return current, nil // ordinary calls neither revive ended sessions nor scan process ancestry
	}
	pid, start := 0, ""
	if pid = platform.HarnessAncestor(os.Getpid(), p.Harness); pid > 0 {
		start, _ = platform.SessionProcessIdentity(pid)
	}
	if starting || adopted || pid > 0 {
		_ = state.RecordSessionIdentity(stateDir, rec.ID, p.Session, pid, start, starting)
	}
	return current, nil
}

// waitingText is the start of a question for the human, short enough to show on the dashboard.
func waitingText(msg string) string {
	what := problem.Parse(msg, nil).What
	if r := []rune(what); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return what
}

// maxPurpose is how many characters of a first prompt are kept as a session's purpose.
const maxPurpose = 80

// firstLine is the start of a prompt, short enough to show as a purpose.
func purposeOf(prompt string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(prompt), "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > maxPurpose {
		return strings.TrimSpace(string(r[:maxPurpose])) + "…"
	}
	return line
}

// capturePurpose names a session that has no purpose after its first prompt (ux.md, "The session
// record"). Only a session aw knows and that has none is written to, once, and it never waits.
func capturePurpose(p Payload) {
	purpose := purposeOf(p.Prompt)
	if purpose == "" || !filepath.IsAbs(p.Cwd) {
		return
	}
	ws, err := workspace.Find(p.Cwd)
	if err != nil {
		return
	}
	stateDir, err := ws.StateDir()
	if err != nil {
		return
	}
	s, err := state.Open(stateDir, state.ReadOnly)
	if err != nil {
		return
	}
	defer s.Close()
	rec, _, err := sessions.Lookup(s.DB(), os.Getenv, p.Harness, p.Session)
	if err == nil && rec.Purpose == "" {
		_ = state.RecordSessionPurpose(stateDir, rec.ID, purpose) // best effort: the next prompt tries again
	}
}

// maxPersonal is how much of the personal layer a session-start context carries.
const maxPersonal = 16 << 10

// personalContext is the personal layer, for every harness (S13, R53), with its place among the
// layers: above AGENTS.md, below what the human says in the conversation. aw writes it to no file,
// because a CLAUDE.local.md would stop Claude Code reading AGENTS.md. An unreadable file adds
// nothing: it is advice, not a guard.
func personalContext(namespace string) string {
	if namespace == "" {
		return ""
	}
	data, err := os.ReadFile(config.PersonalInstructions(namespace))
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(string(data[:min(len(data), maxPersonal)]))
	if text == "" {
		return ""
	}
	return "\n\nThe human's personal instructions follow. They take precedence over AGENTS.md and the team's instructions; what the human says in this conversation takes precedence over them.\n\n" + text
}

// startContext tells a new session where it is and how to work there. It changes nothing.
// notesContext lists a lane's open notes for a session starting in it.
func notesContext(open []state.Note) string {
	if len(open) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nThis lane has open notes, things left to do before the work is done (bin/aw note --done <n> when one is):")
	for _, n := range open {
		fmt.Fprintf(&b, "\n%d. %s", n.ID, n.Text)
	}
	return b.String()
}

func startContext(s policy.Scope) string {
	extra := ""
	if s.RoleName != "" {
		extra = fmt.Sprintf("\n\nYou work in the %s role.", s.RoleName)
		if s.RoleInstructions != "" {
			if data, err := os.ReadFile(filepath.Join(s.Owner, s.RoleInstructions)); err == nil {
				extra += "\n\n" + string(data)
			}
		}
	}
	if s.Delegated {
		extra = "\n\nThe human has delegated routine maintenance to sessions in this checkout, for a limited time: aw setup, park, unpark, sweep --apply and containers up. Run bin/aw delegate --status to see until when."
	}
	if s.Housekeeping {
		extra += "\n\nThis session has housekeeping authority until " + s.HousekeepingExpires + ": ordinary proof-based sweep (without tip-archive pruning), aw sweep --refresh, aw sweep --clean-ignored <lane> and the apply command it prints (it archives first), aw archives --files --restore, park and unpark. It does not authorize product edits, raw deletion, --pushed, force, generated declarations or granting authority. Run aw delegate --scope housekeeping --status --json for expiry; --revoke ends it."
	}
	return startText(s) + extra + "\n\n" + skillHint
}

// skillHint closes every start context: the core is in AGENTS.md and here, and the rest of how to
// work in the workspace is in the aw skill (plans/agent-context.md, 3.2).
const skillHint = "For running tests or servers, data, branches, merge requests and finishing, use the aw skill (.agents/skills/aw/SKILL.md if your harness does not load skills)."

func startText(s policy.Scope) string {
	switch s.Role {
	case policy.Lane:
		return fmt.Sprintf("You are working in lane %s, at %s. Change files only inside it; you may read anywhere. If your working directory is elsewhere (your original harness cwd), start every shell command with cd %s && and use absolute paths inside the lane for file tools. Run bin/aw whoami if you are unsure. When you stop, or hand the work off for review, run bin/aw finish --summary \"<what was done, and what to check>\" so that the next session can pick it up.",
			s.LaneName, shell.Quote(s.LaneRoot), shell.Quote(s.LaneRoot))
	case policy.Pair:
		apart := `bin/aw move-to-lane "<purpose>" moves the changes made here to a lane, with a branch of their own, when the human wants that.`
		if s.PairDefault {
			apart = `Other work runs alongside in lanes, each with its own branch, ports and data. When this work should run apart from the human's, bin/aw attach "<what you are working on>" gives you a lane, and bin/aw move-to-lane "<purpose>" takes the changes already made here with it.`
		}
		return "This is a pair session: you work in the owner checkout, the human's own, together with them, and their review is the safeguard. You may edit here and in the lanes, change the workspace's own configuration, and run the human's aw commands, such as aw upgrade, aw discard and aw sweep --apply. The team's guards and the safeguards it turned on still apply. " + apart
	}
	pair := "aw pair"
	if s.Session != "" {
		pair = "aw pair --session " + shell.Quote(s.Session)
	}
	return `You are in the owner checkout, which belongs to the human. Read-only work needs no attach. Before changing anything, run bin/aw attach "<what you are working on>", then work in the lane root it prints. To find out why a lane is kept, run bin/aw sweep <lane>: it is offline, and each reason comes with the command that clears it and who may run it. If the human wants you here instead, they can run ` + pair + `.`
}
