package lanes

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
	"strings"
	"sync"
	"time"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/forge"
	"github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/lifecycle"
	"github.com/connor981332/agent-workspace/internal/platform"
	"github.com/connor981332/agent-workspace/internal/sandbox"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/timing"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// Manager claims and lays out lanes for one workspace.
type Manager struct {
	WS    *workspace.Workspace
	Cfg   *config.Config
	Store *state.Store
	// Seats takes resources for a lane's teardown, and returns how to give them back.
	Seats func(ctx context.Context, l state.Lane, needs []string) (func(), error)
	// Progress is told what a claim is doing, for a person waiting at a terminal. It may be nil.
	Progress func(string)
	// Diagnostics receives timing reports when AW_DEBUG asks for them. It may be nil.
	Diagnostics io.Writer

	forges        map[string]*forge.Client // by host, for one sweep
	forgeDeadline time.Time
	unrecognized  []string // hosts forge = "auto" did not recognize, in one sweep
	forgeLive     bool     // this sweep may ask the forge: --apply or --refresh, never a report (R2)
	forgeCache    map[string]forgeAnswer
	now           time.Time

	archiveRename func(string, string) error                                    // fault-injectable transfer; nil uses os.Rename
	archiveCopy   func(context.Context, string, string, []state.FileNode) error // nil uses durable copy
	refMu         sync.Mutex
	refToken      string // issued by authorizeRefs, for this Manager's Git commands
}

// Deps are what a Manager works with. Store may be nil, for the methods that only read the
// workspace and its repositories.
type Deps struct {
	WS    *workspace.Workspace
	Cfg   *config.Config
	Store *state.Store
	// Seats takes resources for a lane's teardown, and returns how to give them back.
	Seats func(ctx context.Context, l state.Lane, needs []string) (func(), error)
	// Progress is told what a long operation is doing, for a person waiting. It may be nil.
	Progress func(string)
	// Diagnostics receives timing reports when they are asked for. It may be nil.
	Diagnostics io.Writer
}

// New is a Manager. internal/app is its one caller (plans/architecture.md, phase 2), so that every
// Manager is wired the same way.
func New(d Deps) *Manager {
	return &Manager{WS: d.WS, Cfg: d.Cfg, Store: d.Store, Seats: d.Seats, Progress: d.Progress, Diagnostics: d.Diagnostics}
}

// ClaimRequest is aw attach or aw new.
type ClaimRequest struct {
	Purpose string
	Branch  string // an existing branch to start on (--branch), instead of a new one
	Who     sessions.Identity
	// StartsInLane says the session is launched in the lane (aw new), which is then its home: it
	// keeps the lane's scope after releasing it (docs/spec/sessions.md).
	StartsInLane bool
	// Projects are checked out besides the eager ones (aw new --projects); the rest wait for first
	// use (docs/spec/sessions.md, "Lazy worktrees").
	Projects []string
	// AWHooksOnly leaves other systems' hooks out of a new lane's harness files.
	AWHooksOnly bool
	// Onboarding lets the new lane's agent run aw rehearse without a permission prompt.
	Onboarding bool
}

// Claimed is the result of a claim.
type Claimed struct {
	Lane     state.Lane       `json:"lane"`
	Dir      string           `json:"dir"`
	Root     string           `json:"root"`
	Repos    []state.LaneRepo `json:"repos"`
	Reused   bool             `json:"reused"`    // the session already had this lane
	Returned bool             `json:"returned"`  // its processes had all ended, and it came back
	Joined   bool             `json:"joined"`    // this process joined the session (a resumed harness)
	FromPool bool             `json:"from_pool"` // a warm lane was claimed
	// Setup: the lane has setup steps, and the caller starts them in the background.
	Setup bool `json:"setup"`
	// Notes say how the lane's start differs from the owner checkout, for the person to see.
	Notes []string `json:"notes,omitempty"`
}

// repoPlan is one repository a lane gets a worktree of.
type repoPlan struct {
	project string // "" for the workspace repository
	owner   string // the owner's checkout of it
	rel     string // directory relative to the owner checkout ("." for the workspace repository)
	path    string // the lane's worktree
	branch  string
	baseRef string
	baseSHA string
	track   string // remote branch to track, for --branch
	// existing: --branch named a branch this repository already has locally.
	existing bool
	secrets  []string
	// localFiles are the project's declared gitignored files that are not secrets.
	localFiles []string
	// lacksBranch: --branch named a branch this repository does not have.
	lacksBranch bool
	// notes say how the lane's start differs from the owner checkout, for the person to see.
	notes []string
	// unpushed counts the owner's commits on its branch that no remote has.
	unpushed int
	current  string    // the owner checkout's branch
	fetched  time.Time // when origin's refs were last updated, or zero
}

// Root returns the lane root of lane n.
func (m *Manager) Root(n int) string {
	return filepath.Join(m.WS.Owner, ".worktrees", Dir(n, m.Cfg.Lanes.Max))
}

// Claim claims a lane for the request: the session's own lane if it has one, else a warm lane from
// the pool, else a new one. Git work happens outside any lock: the lane is reserved in one
// transaction, built, then recorded in another.
func (m *Manager) Claim(ctx context.Context, req ClaimRequest) (*Claimed, error) {
	t := timing.Start()
	if timing.Debug() && m.Diagnostics != nil {
		defer t.Report(m.Diagnostics, "claim")
	}
	ctx, err := m.authorizeRefs(ctx)
	if err != nil {
		return nil, err
	}
	t.Mark("authorize")
	purpose := strings.TrimSpace(req.Purpose)
	if purpose == "" {
		return nil, errors.New(`a lane needs a purpose → say what the work is, e.g. aw attach "fix checkout tax rounding"`)
	}
	if err := m.checkProjects(req.Projects); err != nil {
		return nil, fmt.Errorf("no lane was created: %w", err)
	}
	if req.Who.Known() {
		c, err := m.existing(ctx, req.Who, purpose)
		if err == nil && c != nil && len(req.Projects) > 0 {
			// Attaching again with --projects checks them out in the lane it already has.
			if _, err := m.Use(ctx, c.Lane.Number, req.Projects); err != nil {
				return nil, err
			}
		}
		if err != nil || c != nil {
			return c, err
		}
	}
	// Every lane in use: first recycle those the human's own sweep would, the lanes nobody holds
	// whose work is proven merged (docs/spec/sessions.md, "Capacity").
	var recycled []string
	if Full(m.Store.DB(), m.Cfg.Lanes.Max, purpose) != nil {
		m.say("every lane is in use: recycling those proven merged")
		rep, err := m.Sweep(ctx, SweepOptions{Apply: true, Caller: m.CallerLane()})
		if err != nil {
			return nil, err
		}
		for _, d := range rep.Lanes {
			if (d.Action == ActionRecycle || d.Action == ActionDestroy) && d.Result == "done" && d.lane.State != state.LanePool {
				recycled = append(recycled, d.Name)
			}
		}
		t.Mark("recycle")
	}
	// Everything that can refuse runs before anything is reserved or created.
	plans, err := m.plan(ctx, req)
	if err != nil {
		return nil, err
	}
	t.Mark("plan")

	var lane state.Lane
	var fromPool, reused bool
	err = m.Store.Write(ctx, func(tx *sql.Tx) error {
		if req.Who.Known() {
			s, err := state.SessionByHarnessID(tx, req.Who.Harness, req.Who.Session)
			if err == nil && s.Lane > 0 && s.State != state.SessionEnded {
				if l, err := state.LaneByNumber(tx, s.Lane); err == nil && keepsLane(s, l, purpose) {
					lane, reused = l, true
					return state.HoldSession(tx, s.ID)
				}
			}
		}
		lanes, err := state.Lanes(tx)
		if err != nil {
			return err
		}
		taken := func(n string) bool {
			return slices.ContainsFunc(lanes, func(l state.Lane) bool { return l.Name == n })
		}
		name := Unique(Name(purpose), taken)
		now := state.Now()
		for _, l := range lanes {
			if l.State == state.LanePool {
				lane, fromPool = l, true
				break
			}
		}
		if fromPool {
			lane.Name, lane.Purpose, lane.State = name, purpose, state.LaneClaiming
			lane.Generation++
			lane.Claimed, lane.Updated, lane.Pooled = now, now, ""
			if err := state.UpdateLane(tx, lane); err != nil {
				return err
			}
		} else {
			if len(lanes) >= m.Cfg.Lanes.Max {
				return maxLanesError(tx, m.Cfg.Lanes.Max, lanes)
			}
			n := 1
			for slices.ContainsFunc(lanes, func(l state.Lane) bool { return l.Number == n }) {
				n++
			}
			lane = state.Lane{Number: n, Name: name, Purpose: purpose, State: state.LaneClaiming, Generation: 1,
				Created: now, Claimed: now, Updated: now}
			if err := state.InsertLane(tx, lane); err != nil {
				return err
			}
		}
		return m.attach(tx, req.Who, lane, purpose, req.StartsInLane)
	})
	if err != nil {
		return nil, err
	}
	if reused {
		return m.waitBuilt(ctx, lane.Number, true)
	}

	t.Mark("reserve")
	found := make(chan map[string]string, 1)
	go func() { found <- lifecycle.CheckoutHooks(ctx, m.WS.Owner, m.Cfg) }() // alongside the build, which is the wait
	var repos []state.LaneRepo
	var buildErr error
	if fromPool {
		var present []repoPlan
		if present, buildErr = m.presentPlans(ctx, lane, plans, req.Branch); buildErr == nil {
			plans = append(plans, present...)
		}
	}
	if buildErr == nil {
		repos, buildErr = m.build(ctx, lane, plans, fromPool, req)
	}
	hooks := <-found
	t.Mark("build")
	if buildErr != nil {
		if rbErr := m.rollback(ctx, lane, repos, fromPool, req.Who); rbErr != nil {
			return nil, fmt.Errorf("%w; undoing it also failed (%v), so lane %s is left incomplete and protected → fix the cause, then run aw discard %s",
				buildErr, rbErr, Dir(lane.Number, m.Cfg.Lanes.Max), lane.Name)
		}
		return nil, buildErr
	}
	err = m.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := state.SetLaneRepos(tx, lane.Number, repos); err != nil {
			return err
		}
		lane.State, lane.Updated = state.LaneClaimed, state.Now()
		have := []string{}
		for _, r := range repos {
			if r.Project != "" {
				have = append(have, r.Project)
			}
		}
		if steps := lifecycle.LanePlan(m.Cfg, fromPool, hooks, have, nil); len(steps) > 0 {
			// Every step is recorded; with lazy setup a project's own wait for its first use.
			if err := state.PlanSetup(tx, lane.Number, lane.Generation, fromPool, lifecycle.Names(steps)); err != nil {
				return err
			}
			if len(lifecycle.AtClaim(m.Cfg, steps)) > 0 {
				lane.State = state.LaneSettingUp
			}
		}
		return state.UpdateLane(tx, lane)
	})
	if err != nil {
		return nil, err
	}
	t.Mark("record")
	c := &Claimed{Lane: lane, Dir: Dir(lane.Number, m.Cfg.Lanes.Max), Root: m.Root(lane.Number), Repos: repos, FromPool: fromPool,
		Setup: lane.State == state.LaneSettingUp, Notes: notes(plans)}
	for _, name := range recycled {
		c.Notes = append(c.Notes, fmt.Sprintf("every lane was in use, so lane %s, which nobody held and whose work is proven merged, was recycled to make room", name))
	}
	return c, nil
}

// keepsLane reports whether a session attaching for purpose gets lane l back: the lane it is in,
// or the one it released, when it attaches for the same work again (docs/spec/sessions.md, "Scope
// changes only through commands").
func keepsLane(s state.Session, l state.Lane, purpose string) bool {
	if s.Pair || s.Lane != l.Number || s.LaneGeneration != l.Generation {
		return false
	}
	return s.InLane(l) || SamePurpose(purpose, l.Purpose)
}

// SamePurpose compares two purposes as a person would: case and spacing aside.
func SamePurpose(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

// ErrPairAttach refuses aw attach from a pair session under owner_sessions = "lane", where attaching
// would give up what the human granted.
type ErrPairAttach struct{ Purpose string }

func (e ErrPairAttach) Error() string {
	return fmt.Sprintf("this is a pair session, which works in the owner checkout with the human and does not attach, so no lane was claimed → to give this work a branch of its own, run aw move-to-lane %q; the session stays paired", e.Purpose)
}

// existing returns the lane the session already has, waiting while another call builds it, and
// makes the session hold it again.
func (m *Manager) existing(ctx context.Context, who sessions.Identity, purpose string) (*Claimed, error) {
	s, err := state.SessionByHarnessID(m.Store.DB(), who.Harness, who.Session)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Where pairing is the default, a session comes back to it after its lane, so it may take one.
	if s.Pair && sessions.Running(s) && !m.Cfg.User.PairByDefault() {
		return nil, ErrPairAttach{purpose}
	}
	if s.Lane == 0 || s.State == state.SessionEnded {
		return nil, nil
	}
	l, err := state.LaneByNumber(m.Store.DB(), s.Lane)
	if err != nil || !keepsLane(s, l, purpose) {
		return nil, nil // the lane has moved on, or the session left it for other work: a new claim
	}
	c, err := m.waitBuilt(ctx, l.Number, true)
	if err != nil {
		return nil, err
	}
	c.Returned = s.State == state.SessionInterrupted || s.Released != ""
	start := ""
	if who.PID > 0 {
		if start, err = platform.ProcessIdentity(who.PID); err != nil {
			start = ""
		}
	}
	c.Joined = start != "" && !s.Has(who.PID, start)
	if c.Joined || c.Returned {
		err = m.Store.Write(ctx, func(tx *sql.Tx) error {
			if start != "" {
				if err := state.JoinSession(tx, s.ID, who.PID, start); err != nil {
					return err
				}
			}
			return state.HoldSession(tx, s.ID)
		})
	}
	return c, err
}

// waitBuilt waits until another call has finished building lane n, then describes it.
func (m *Manager) waitBuilt(ctx context.Context, n int, reused bool) (*Claimed, error) {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		l, err := state.LaneByNumber(m.Store.DB(), n)
		if err != nil {
			return nil, fmt.Errorf("lane %s disappeared while it was being created → retry aw attach", Dir(n, m.Cfg.Lanes.Max))
		}
		if l.State != state.LaneClaiming {
			repos, err := state.LaneRepos(m.Store.DB(), n)
			if err != nil {
				return nil, err
			}
			return &Claimed{Lane: l, Dir: Dir(n, m.Cfg.Lanes.Max), Root: m.Root(n), Repos: repos, Reused: reused}, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("lane %s is still being created by another call after 2 minutes → check aw doctor, then retry", Dir(n, m.Cfg.Lanes.Max))
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// attach records the session as attached to the lane.
func (m *Manager) attach(tx *sql.Tx, who sessions.Identity, lane state.Lane, purpose string, home bool) error {
	if !who.Known() {
		return nil
	}
	now := state.Now()
	s := state.Session{Harness: who.Harness, HarnessSession: who.Session, Lane: lane.Number,
		LaneGeneration: lane.Generation, Purpose: purpose, State: state.SessionActive, Started: now, LastActivity: now, PID: who.PID}
	if home {
		s.Home = state.HomeLane
	}
	if who.PID > 0 {
		s.PIDStart, _ = platform.ProcessIdentity(who.PID)
	}
	_, err := state.SaveSession(tx, s)
	return err
}

// Full says, without changing anything, why a lane for purpose could not be claimed now because
// every lane is in use, or returns nil: when the pool has a lane, a lane already has this purpose,
// or there is room for another.
func Full(q state.Querier, max int, purpose string) error {
	lanes, err := state.Lanes(q)
	if err != nil {
		return nil // whoever claims will find out, and say why
	}
	for _, l := range lanes {
		if l.State == state.LanePool || l.Purpose == purpose {
			return nil
		}
	}
	if len(lanes) < max {
		return nil
	}
	return maxLanesError(q, max, lanes)
}

func maxLanesError(q state.Querier, max int, lanes []state.Lane) error {
	var parked, ready []string
	for _, l := range lanes {
		switch l.State {
		case state.LaneParked:
			parked = append(parked, l.Name)
		case state.LaneClaimed:
			if state.HandedOff(q, l.Number, l.Generation) {
				ready = append(ready, l.Name)
			}
		}
	}
	var hints []string
	hints = append(hints, "run aw sweep to see which lanes are proven merged, then aw sweep --apply")
	if len(ready) > 0 {
		hints = append(hints, "review the lanes ready for review ("+strings.Join(ready, ", ")+")")
	}
	if len(parked) > 0 {
		hints = append(hints, "discard parked work you no longer need ("+strings.Join(parked, ", ")+") with aw discard <name>")
	}
	hints = append(hints, "or raise [lanes] max")
	return fmt.Errorf("all %d lanes are in use → %s", max, strings.Join(hints, "; "))
}

// plan works out every worktree a new lane needs and checks what can refuse: missing repositories,
// a detached owner checkout, and lane guards. What the lane root needs and its commit lacks, such as
// a launcher nobody has committed yet, is copied in when the lane is built.
func (m *Manager) plan(ctx context.Context, req ClaimRequest) ([]repoPlan, error) {
	var plans []repoPlan
	single := false
	for _, name := range sortedKeys(m.Cfg.Projects) {
		if m.Cfg.Projects[name].Directory == "." {
			single = true
		}
	}
	if !single && workspace.IsGitRepo(m.WS.Owner) {
		switch p, err := m.planRepo(ctx, "", ".", req.Branch, nil); {
		case errors.Is(err, errNoCommit): // the lane root is a plain directory
		case err != nil:
			return nil, err
		case p.unpushed > 0:
			// The workspace repository holds the lane's hooks and configuration: a lane that quietly
			// lacked the owner's newest would run old ones.
			return nil, fmt.Errorf("no lane was created: the workspace repository has %d commit%s that no remote has, and a lane starts from %s, so it would run without %s → push %s (git push), or start the lane from your branch with --branch %s",
				p.unpushed, ui.Plural(p.unpushed), shortRef(p.baseRef), them(p.unpushed), them(p.unpushed), p.current)
		default:
			plans = append(plans, p)
		}
	}
	start := m.StartProjects(req.Projects)
	var missing []string
	for _, name := range sortedKeys(m.Cfg.Projects) {
		pr := m.Cfg.Projects[name]
		if pr.Lanes == "shared" || (pr.Directory != "." && !slices.Contains(start, name) && !hasBranch(ctx, filepath.Join(m.WS.Owner, pr.Directory), req.Branch)) {
			continue // checked out on first use, unless it has the branch the lane starts on
		}
		dir := filepath.Join(m.WS.Owner, pr.Directory)
		if _, err := workspace.GitCommonDir(dir); err != nil {
			missing = append(missing, fmt.Sprintf("%s (%s)", name, pr.Directory))
			continue
		}
		p, err := m.planRepo(ctx, name, pr.Directory, req.Branch, pr.Secrets)
		if err != nil {
			return nil, err
		}
		p.localFiles = pr.LocalFiles
		if err := checkGuards(ctx, name, p, pr.LaneGuards); err != nil {
			return nil, err
		}
		plans = append(plans, p)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("no lane was created: these projects are not cloned: %s → clone each repository into its directory (or run bin/aw setup), then attach again",
			strings.Join(missing, ", "))
	}
	if req.Branch != "" && !slices.ContainsFunc(plans, func(p repoPlan) bool { return !p.lacksBranch }) {
		return nil, fmt.Errorf("no lane was created: no repository has a branch %q, locally or on origin → fetch it first (git fetch origin %s), or check the name", req.Branch, req.Branch)
	}
	return plans, nil
}

// hasBranch reports whether the repository at dir has branch, locally or on origin. "" is none.
func hasBranch(ctx context.Context, dir, branch string) bool {
	if branch == "" {
		return false
	}
	g := run.In(dir)
	return ok(g.OK(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}")) ||
		ok(g.OK(ctx, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch+"^{commit}"))
}

func label(p repoPlan) string {
	if p.project == "" {
		return "the workspace repository"
	}
	return "project " + p.project
}

// planRepo decides a repository's branch and base: the owner's current branch, compared later
// with its upstream when it has one. With --branch, the lane starts on that branch.
func (m *Manager) planRepo(ctx context.Context, project, rel, branch string, secrets []string) (repoPlan, error) {
	owner := filepath.Join(m.WS.Owner, rel)
	g := run.In(owner)
	p := repoPlan{project: project, owner: owner, rel: rel, secrets: secrets}
	current, err := g.Line(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return p, fmt.Errorf("no lane was created: %s in %s is not on a branch (detached HEAD) → check out its main branch there", label(p), owner)
	}
	p.current = current
	p.baseRef = "refs/heads/" + current
	if up, err := g.Line(ctx, "rev-parse", "--symbolic-full-name", current+"@{upstream}"); err == nil && up != "" {
		p.baseRef = up
	}
	start := "refs/heads/" + current
	// A new lane starts from origin's default branch as last fetched, not from whatever the owner
	// checkout has: its unpushed commits and other branches are the owner's, not the lane's.
	if def := defaultBranch(ctx, g); def != "" {
		p.baseRef, start = def, def
		p.fetched = fetchedAt(owner, def)
		if branch == "" {
			ownerDrift(ctx, g, &p, def)
		}
	}
	if branch != "" {
		if ok, _ := g.OK(ctx, "check-ref-format", "--branch", branch); !ok {
			return p, fmt.Errorf("%q is not a branch name → name an existing branch", branch)
		}
		switch {
		case ok(g.OK(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}")):
			start = "refs/heads/" + branch
			p.branch, p.existing = branch, true
		case ok(g.OK(ctx, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch+"^{commit}")):
			start = "refs/remotes/origin/" + branch
			p.branch, p.track = branch, "origin/"+branch
		default:
			p.lacksBranch = true // this repository gets a new lane branch
		}
	}
	if p.baseSHA, err = g.Line(ctx, "rev-parse", "--verify", start+"^{commit}"); err != nil {
		return p, fmt.Errorf("no lane was created: %s in %s has no commit on %s, and a lane's worktree starts from one → make a first commit there%w", label(p), owner, current, errNoCommit)
	}
	return p, nil
}

func ok(b bool, _ error) bool { return b }

// errNoCommit marks a repository with no commit yet. It adds nothing to the message.
var errNoCommit = noCommit{}

type noCommit struct{}

func (noCommit) Error() string { return "" }

// checkGuards runs a project's lane guards against the commit the lane would start from, by
// reading files with git show: no project code runs.
func checkGuards(ctx context.Context, project string, p repoPlan, guards map[string]*config.LaneGuard) error {
	for _, name := range sortedKeys(guards) {
		g := guards[name]
		content, err := run.In(p.owner).Run(ctx, "show", p.baseSHA+":"+g.File)
		if err == nil && regexp.MustCompile(g.Matches).MatchString(content) {
			continue
		}
		reason := fmt.Sprintf("%s does not match %q", g.File, g.Matches)
		if err != nil {
			reason = fmt.Sprintf("%s is missing", g.File)
		}
		what := "the lane's branch"
		if p.branch != "" {
			what = "branch " + p.branch
		}
		return fmt.Errorf("no lane was created: %s of project %s fails the lane guard %s (%s): %s", what, project, name, reason, g.Message)
	}
	return nil
}

// build creates the lane's worktrees, links, owner pointer and secret links. It returns what it
// created, so that a failure can be undone.
func (m *Manager) build(ctx context.Context, lane state.Lane, plans []repoPlan, fromPool bool, req ClaimRequest) ([]state.LaneRepo, error) {
	root := m.Root(lane.Number)
	made, err := m.buildRepos(ctx, lane, plans, fromPool)
	if err != nil {
		return made, err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return made, err
	}
	if err := linkProjects(root, plans); err != nil {
		return made, err
	}
	if err := os.MkdirAll(filepath.Join(root, ".aw"), 0o755); err != nil {
		return made, err
	}
	if err := os.WriteFile(filepath.Join(root, workspace.OwnerPointer), []byte(m.WS.Owner+"\n"), 0o644); err != nil {
		return made, err
	}
	if fromPool && !workspace.IsGitRepo(root) {
		removeMaterialized(ctx, root) // the last lane's copies: this one gets the workspace's files as they are now
	}
	if err := m.materialize(ctx, root, plans, req.AWHooksOnly); err != nil {
		return made, err
	}
	if err := sandbox.Exclude(m.WS.Owner); err != nil {
		return made, err
	}
	// A harness's sandbox is the user's choice; these only say what it may write if it is on.
	if _, err := sandbox.Install(root, m.WS.Owner, m.SandboxRoots(filepath.Base(root))); err != nil {
		return made, err
	}
	// The owner checkout's settings are the ones Claude Code reads in a lane: a workspace set up by
	// an older aw gets the worktree directories here, rather than a prompt for every file. The file
	// is rewritten only when an entry is missing.
	if err := sandbox.AddClaudeDirs(m.WS.Owner, m.WorktreeDirs()); err != nil {
		return made, err
	}
	// Set or cleared every time: a warm lane may have been an onboarding lane before.
	return made, sandbox.AllowRehearse(root, req.Onboarding)
}

// buildRepos creates or reuses each planned repository's worktree in the lane, on the lane's branch,
// with its secret links and local files. made records each one as it starts, so that a failure
// part way can be undone.
func (m *Manager) buildRepos(ctx context.Context, lane state.Lane, plans []repoPlan, fromPool bool) ([]state.LaneRepo, error) {
	dir := Dir(lane.Number, m.Cfg.Lanes.Max)
	root := m.Root(lane.Number)
	var made []state.LaneRepo
	for i := range plans {
		p := &plans[i]
		p.path = filepath.Join(p.owner, ".worktrees", dir)
		if p.project == "" || p.rel == "." {
			p.path = root
		}
		if p.branch == "" {
			p.branch = m.Cfg.Lanes.BranchPrefix + lane.Name
			if ok(run.In(p.owner).OK(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+p.branch)) {
				return made, m.branchTaken(*p)
			}
		}
		g := run.In(p.owner, noHooks...)
		if p.path == root && fromPool && !workspace.IsGitRepo(root) {
			if err := m.clearPlainRoot(ctx, lane.Number); err != nil {
				return made, err
			}
		}
		m.say("%s: creating its worktree", label(*p))
		stopBeat := Beat(m.Progress, label(*p)+": still creating its worktree")
		if _, err := os.Stat(p.path); err == nil && fromPool {
			if p.rel == "." {
				removeMaterialized(ctx, p.path) // a commit since may have them, and Git must not trip over the copies
			}
			// A warm lane: its worktree is clean at the base; start the new branch there.
			args := []string{"switch", "--quiet", "--no-track", "-c", p.branch, p.baseSHA}
			if p.existing {
				args = []string{"switch", "--quiet", p.branch}
			} else if p.track != "" {
				args = []string{"switch", "--quiet", "--track", "-c", p.branch, p.track}
			}
			if _, err := run.In(p.path, noHooks...).Run(ctx, args...); err != nil {
				stopBeat()
				return made, m.gitFailure(lane, *p, err)
			}
			made = append(made, state.LaneRepo{Lane: lane.Number, Project: p.project, Path: p.path, Branch: p.branch, BaseRef: p.baseRef, BaseSHA: p.baseSHA})
		} else {
			if err := os.MkdirAll(filepath.Dir(p.path), 0o755); err != nil {
				stopBeat()
				return made, err
			}
			// Recorded first: a Git that fails partway can leave the branch and the worktree behind.
			made = append(made, state.LaneRepo{Lane: lane.Number, Project: p.project, Path: p.path, Branch: p.branch, BaseRef: p.baseRef, BaseSHA: p.baseSHA})
			args := []string{"worktree", "add", "--quiet"}
			switch {
			case p.existing:
				args = append(args, p.path, p.branch)
			case p.track != "":
				args = append(args, "--track", "-b", p.branch, p.path, p.track)
			case strings.HasPrefix(p.branch, m.Cfg.Lanes.BranchPrefix) || !ok(g.OK(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+p.branch)):
				args = append(args, "--no-track", "-b", p.branch, p.path, p.baseSHA)
			default:
				args = append(args, p.path, p.branch) // an existing local branch
			}
			created := ""
			if slices.Contains(args, "-b") {
				created = p.branch
			}
			if _, err := worktreeGit(ctx, g, created, args...); err != nil {
				stopBeat()
				return made, m.gitFailure(lane, *p, err)
			}
		}
		stopBeat()
		if err := linkSecrets(ctx, *p); err != nil {
			return made, err
		}
		if err := copyLocalFiles(ctx, *p); err != nil {
			return made, err
		}
		if p.rel != "." { // a project need not ignore the lanes aw keeps inside it
			if err := workspace.Exclude(p.owner, "/.worktrees/"); err != nil {
				return made, err
			}
		}
	}
	return made, nil
}

// linkProjects links the lane root to each project's worktree.
func linkProjects(root string, plans []repoPlan) error {
	for _, p := range plans {
		if p.project == "" || p.rel == "." {
			continue
		}
		link := filepath.Join(root, p.rel)
		target, err := filepath.Rel(filepath.Dir(link), p.path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return err
		}
		if existing, err := os.Readlink(link); err == nil && existing == target {
			continue
		}
		if err := os.Symlink(target, link); err != nil {
			return fmt.Errorf("linking %s to the project's worktree: %w", link, err)
		}
	}
	return nil
}

// WorktreeDirs are the directories that hold the projects' lane worktrees, one per project with
// lanes, created if need be. The owner checkout's Claude Code settings list them, so that a session
// in any lane reaches its projects without a prompt (sandbox.InstallWithDirs).
func (m *Manager) WorktreeDirs() []string {
	var out []string
	for _, name := range sortedKeys(m.Cfg.Projects) {
		p := m.Cfg.Projects[name]
		if p.Directory == "." || p.Lanes == "shared" {
			continue
		}
		dir := filepath.Join(m.WS.Owner, p.Directory, ".worktrees")
		if _, err := os.Stat(filepath.Join(m.WS.Owner, p.Directory)); err != nil {
			continue // not cloned yet
		}
		if err := os.MkdirAll(dir, 0o755); err == nil {
			out = append(out, dir)
		}
	}
	return out
}

// InstallOwnerSandbox writes the owner checkout's harness settings: the Git directories, and for
// Claude Code the projects' worktree directories.
func (m *Manager) InstallOwnerSandbox() ([]sandbox.Result, error) {
	return sandbox.InstallWithDirs(m.WS.Owner, m.WS.Owner, m.SandboxRoots(""), m.WorktreeDirs())
}

// SandboxRoots are the paths a harness's sandbox must allow, beyond its working directory: every
// repository's Git directory, which holds aw's state and which sandboxes keep read-only, and the
// lane's worktrees, when lane is a lane directory such as "03". For the owner checkout it is "".
func (m *Manager) SandboxRoots(lane string) []string {
	roots := []string{filepath.Join(m.WS.Owner, ".git")}
	for _, name := range sortedKeys(m.Cfg.Projects) {
		p := m.Cfg.Projects[name]
		if p.Directory != "." {
			roots = append(roots, filepath.Join(m.WS.Owner, p.Directory, ".git"))
		}
		if lane != "" && p.Lanes != "shared" {
			roots = append(roots, filepath.Join(m.WS.Owner, p.Directory, ".worktrees", lane))
		}
	}
	return roots
}

// linkSecrets links each secret file of the owner's checkout into the worktree, relatively, and
// keeps the links out of Git (R67, C2 finding F10).
func linkSecrets(ctx context.Context, p repoPlan) error {
	if len(p.secrets) == 0 {
		return nil
	}
	var excludes []string
	for _, sec := range p.secrets {
		src := filepath.Join(p.owner, sec)
		if _, err := os.Stat(src); err != nil {
			continue // the owner has no such file yet
		}
		link := filepath.Join(p.path, sec)
		if _, err := os.Lstat(link); err == nil {
			continue // the branch tracks a file there; never replace it
		}
		target, err := filepath.Rel(filepath.Dir(link), src)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(target, link); err != nil {
			return err
		}
		excludes = append(excludes, "/"+filepath.ToSlash(sec))
	}
	return workspace.Exclude(p.owner, excludes...)
}

// rollback undoes a failed build. Everything it removes was made moments ago by this claim, so a new
// worktree is forced out whatever a failed step left in it, and a new branch still points at its
// start. What never got as far as existing is skipped.
func (m *Manager) rollback(ctx context.Context, lane state.Lane, made []state.LaneRepo, fromPool bool, who sessions.Identity) error {
	var errs []string
	if !fromPool {
		for i := len(made) - 1; i >= 0; i-- {
			r := made[i]
			owner := filepath.Join(m.WS.Owner, m.relOf(r))
			g := run.In(owner, noHooks...)
			if _, err := os.Lstat(filepath.Join(r.Path, ".git")); err == nil {
				if _, err := worktreeGit(ctx, g, "", "worktree", "remove", "--force", r.Path); err != nil {
					errs = append(errs, err.Error())
					continue
				}
			} else if _, err := worktreeGit(ctx, g, "", "worktree", "prune"); err != nil {
				errs = append(errs, err.Error())
				continue
			}
			if strings.HasPrefix(r.Branch, m.Cfg.Lanes.BranchPrefix) && ok(g.OK(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+r.Branch)) {
				if _, err := g.Run(ctx, "branch", "-D", r.Branch); err != nil {
					errs = append(errs, err.Error())
				}
			}
		}
		if len(errs) == 0 {
			os.RemoveAll(m.Root(lane.Number)) // the links, the owner pointer and any copied files
		}
	}
	if fromPool {
		// A warm lane keeps its worktrees: put each back at its base, without the new branch.
		for _, r := range made {
			if _, err := run.In(r.Path, noHooks...).Run(ctx, "switch", "--quiet", "--detach", r.BaseSHA); err != nil {
				errs = append(errs, err.Error())
				continue
			}
			if strings.HasPrefix(r.Branch, m.Cfg.Lanes.BranchPrefix) {
				if _, err := run.In(r.Path).Run(ctx, "branch", "-d", r.Branch); err != nil {
					errs = append(errs, err.Error())
				}
			}
		}
	}
	if len(errs) > 0 {
		m.Store.Write(ctx, func(tx *sql.Tx) error {
			lane.State, lane.Updated = state.LaneIncomplete, state.Now()
			if err := state.SetLaneRepos(tx, lane.Number, made); err != nil {
				return err
			}
			return state.UpdateLane(tx, lane)
		})
		return errors.New(strings.Join(errs, "; "))
	}
	return m.Store.Write(ctx, func(tx *sql.Tx) error {
		if who.Known() {
			if err := state.DetachSession(tx, who.Harness, who.Session); err != nil {
				return err
			}
		}
		if fromPool {
			lane.Name, lane.Purpose, lane.State, lane.Pooled = "", "", state.LanePool, state.Now()
			return state.UpdateLane(tx, lane)
		}
		return state.DeleteLane(tx, lane.Number)
	})
}

// worktreeRetries is how many times a worktree command is tried when it meets another's half-made one.
const worktreeRetries = 6

// worktreeGit runs a git worktree command that another lane may be running at the same moment. Git
// reads every entry in .git/worktrees, and fails on one that another process has only begun to write.
// That lasts an instant, and holding a lock around a whole checkout would make lanes wait for each
// other, so the command is simply tried again. newBranch is the branch a failed attempt may have left.
func worktreeGit(ctx context.Context, g run.Git, newBranch string, args ...string) (string, error) {
	for attempt := 1; ; attempt++ {
		out, err := g.Run(ctx, args...)
		var ge *run.Error
		if err == nil || attempt == worktreeRetries || !errors.As(err, &ge) ||
			!strings.Contains(ge.Stderr, "failed to read") || !strings.Contains(ge.Stderr, "worktrees/") {
			return out, err
		}
		if newBranch != "" && ok(g.OK(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+newBranch)) {
			if _, err := g.Run(ctx, "branch", "-D", newBranch); err != nil {
				return out, err
			}
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(time.Duration(attempt) * 20 * time.Millisecond):
		}
	}
}

// noHooks keeps a repository's own hooks out of creating and undoing a lane: a failing post-checkout
// hook must not abort the worktree, and it runs afterwards as a setup step that can be retried.
var noHooks = []string{"core.hooksPath=/dev/null"}

// branchTaken says who holds a branch a new lane wanted, which is not always a lane.
func (m *Manager) branchTaken(p repoPlan) error {
	lanes, _ := state.Lanes(m.Store.DB())
	for _, l := range lanes {
		repos, _ := state.LaneRepos(m.Store.DB(), l.Number)
		if slices.ContainsFunc(repos, func(r state.LaneRepo) bool { _, owned := r.On(p.branch); return owned && r.Project == p.project }) {
			return fmt.Errorf("no lane was created: %s already has a branch %s, used by lane %s → finish or discard lane %s, or use another purpose", label(p), p.branch, l.Name, l.Name)
		}
	}
	return fmt.Errorf("no lane was created: %s has a branch %s that no lane uses, left by something that did not finish → run aw discard --orphans, which archives it, then try again", label(p), p.branch)
}

// gitFailure keeps all of what Git said in a log, and gives back a short error with its end.
func (m *Manager) gitFailure(lane state.Lane, p repoPlan, err error) error {
	var ge *run.Error
	if !errors.As(err, &ge) || m.Store == nil {
		return err
	}
	log := filepath.Join(filepath.Dir(m.Store.Path()), "logs", "lane-create", fmt.Sprintf("%s-%s.log", Dir(lane.Number, m.Cfg.Lanes.Max), strings.ReplaceAll(label(p), " ", "-")))
	if os.MkdirAll(filepath.Dir(log), 0o700) != nil || os.WriteFile(log, []byte(ge.Stderr), 0o600) != nil {
		return err
	}
	return fmt.Errorf("creating the worktree of %s failed, so the lane was rolled back: %w (full output in %s)", label(p), err, log)
}

func (m *Manager) say(format string, args ...any) {
	if m.Progress != nil {
		m.Progress(fmt.Sprintf(format, args...))
	}
}

// beatEvery is how often a slow step says it is still going.
var beatEvery = 10 * time.Second

// Beat repeats what a slow step is doing, with how long it has taken, until stop is called.
func Beat(progress func(string), what string) (stop func()) {
	if progress == nil {
		return func() {}
	}
	done := make(chan struct{})
	began := time.Now()
	go func() {
		t := time.NewTicker(beatEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				progress(fmt.Sprintf("%s (%s)", what, time.Since(began).Round(time.Second)))
			}
		}
	}()
	return func() { close(done) }
}

// relOf is a lane repository's directory in the owner checkout.
func (m *Manager) relOf(r state.LaneRepo) string {
	if r.Project == "" {
		return "."
	}
	if p, ok := m.Cfg.Projects[r.Project]; ok {
		return p.Directory
	}
	return r.Project
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
