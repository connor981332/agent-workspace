// Package lifecycle runs a lane's setup steps (lifecycle.md, "Lifecycle hooks"): the workspace's and
// each project's prepare, each project's install (skipped while its stamp is unchanged), and setup,
// or reset for a recycled lane. Every step is journaled. Projects run in parallel.
package lifecycle

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/gitx/gitenv"
	"github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/platform"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/procs"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// Phases, as hooks see them in AW_PHASE.
const (
	PhaseData     = "data" // not a hook: a provider creates or resets the lane's data
	PhasePrepare  = "prepare"
	PhaseInstall  = "install"
	PhaseCheckout = "post-checkout" // the repository's own hook, which creating the worktree skips
	PhaseSetup    = "setup"
	PhaseReset    = "reset"
	PhaseTeardown = "teardown"
	PhaseRestore  = "restore"
)

// StartWindow is how long a setup may be recorded with no process before it counts as lost.
const StartWindow = 30 * time.Second

// killGrace is how long a stopped step has between SIGTERM and SIGKILL.
const killGrace = 5 * time.Second

// ErrRunning says another process is already running the lane's setup.
var ErrRunning = errors.New("setup is already running")

// Step is one step of a plan.
type Step struct {
	Name    string // prepare, or <project>.<phase>
	Phase   string
	Project string // "" for the workspace's
	Hook    *config.Hook
	Stamp   []string // install: the files whose contents decide whether it reruns
	Data    string   // data: the [lanes.data] block it provisions
	// Consumers are, for scoped data, the projects whose use activates it (Consumers). None means
	// the lane's data, provisioned when the lane is claimed.
	Consumers []string
	// Uses are, for a project's step, the scoped data a use of the project activates first (Uses).
	Uses []string
}

// CheckoutHooks finds each project's own post-checkout hook, by project. Creating a lane's worktree
// skips it, so it runs as a setup step: a failure leaves a lane that can be looked at and retried.
func CheckoutHooks(ctx context.Context, owner string, c *config.Config) map[string]string {
	out := map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, p := range c.Projects {
		if p.Lanes == "shared" || p.PostCheckout == "skip" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if h := run.HookPath(ctx, filepath.Join(owner, p.Directory), "post-checkout"); h != "" {
				mu.Lock()
				out[name] = h
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

// Plan returns a lane's setup steps, in order: the lane's data, what is not specific to one
// project, the data scoped to projects, and then each project's. fromPool picks reset over setup.
// hooks are the projects' post-checkout hooks.
func Plan(c *config.Config, fromPool bool, hooks map[string]string) []Step {
	var out, scoped []Step
	data := make([]string, 0, len(c.Lanes.Data))
	for name := range c.Lanes.Data {
		data = append(data, name)
	}
	slices.Sort(data)
	for _, name := range data {
		s := Step{Name: "data." + name, Phase: PhaseData, Data: name, Consumers: Consumers(c, name)}
		if s.Deferred() {
			scoped = append(scoped, s)
		} else {
			out = append(out, s)
		}
	}
	if c.Lifecycle.Prepare != nil {
		out = append(out, Step{Name: PhasePrepare, Phase: PhasePrepare, Hook: c.Lifecycle.Prepare})
	}
	out = append(out, scoped...)
	first := len(out)
	projects := make([]string, 0, len(c.Projects))
	for name := range c.Projects {
		projects = append(projects, name)
	}
	slices.Sort(projects)
	for _, name := range projects {
		if h := c.Projects[name].Lifecycle.Prepare; h != nil {
			out = append(out, Step{Name: name + "." + PhasePrepare, Phase: PhasePrepare, Project: name, Hook: h})
		}
	}
	for _, name := range projects {
		p := c.Projects[name]
		// A shared project's lanes run the owner's checkout, whose dependencies are the owner's.
		if p.Install != "" && p.Lanes != "shared" {
			out = append(out, Step{Name: name + "." + PhaseInstall, Phase: PhaseInstall, Project: name,
				Hook: &config.Hook{Run: p.Install}, Stamp: p.InstallStamp})
		}
		if h := hooks[name]; h != "" {
			out = append(out, Step{Name: name + "." + PhaseCheckout, Phase: PhaseCheckout, Project: name, Hook: &config.Hook{Run: checkoutCommand(h)}})
		}
		phase, h := PhaseSetup, p.Lifecycle.Setup
		if fromPool {
			phase, h = PhaseReset, p.Lifecycle.Reset
		}
		if h != nil {
			out = append(out, Step{Name: name + "." + phase, Phase: phase, Project: name, Hook: h})
		}
	}
	for i := first; i < len(out); i++ {
		out[i].Uses = Uses(c, out[i].Project)
	}
	return out
}

// LanePlan is Plan for one lane: only the projects it has checked out (all of them when have is
// nil), and, in a lane from the pool, setup rather than reset for a project whose worktree is new
// to it, which the recorded steps show (lazy worktrees, docs/spec/sessions.md). Data scoped to
// projects is planned once a project that uses it is checked out, and activated by its first use.
func LanePlan(c *config.Config, fromPool bool, hooks map[string]string, have []string, recorded []string) []Step {
	steps := Plan(c, fromPool, hooks)
	if fromPool {
		fresh := map[string]Step{}
		for _, st := range Plan(c, false, hooks) {
			if st.Phase == PhaseSetup {
				fresh[st.Project] = st
			}
		}
		for i, st := range steps {
			if f, ok := fresh[st.Project]; ok && st.Phase == PhaseReset && slices.Contains(recorded, f.Name) {
				steps[i] = f
			}
		}
	}
	if have == nil {
		return steps
	}
	used := SelectData(c, have)
	return slices.DeleteFunc(steps, func(st Step) bool {
		if st.Phase == PhaseData {
			return !slices.Contains(used, st.Data)
		}
		return st.Project != "" && !slices.Contains(have, st.Project)
	})
}

// FreshSteps are the names of a newly checked-out project's steps that differ in a lane from the
// pool: its setup, in place of reset. Recording them makes LanePlan choose them.
func FreshSteps(c *config.Config, project string) []string {
	if p := c.Projects[project]; p != nil && p.Lifecycle.Setup != nil {
		return []string{project + "." + PhaseSetup}
	}
	return nil
}

// Lazy reports whether projects' own steps wait for their first use ([lanes] setup = "lazy").
func Lazy(c *config.Config) bool { return c.Lanes.Setup != "eager" }

// claimTime reports whether a step runs when the lane is claimed, even when setup is lazy: the lane's
// data, the workspace's prepare, and each project's prepare, which writes the env files commands
// read. Scoped data, and the prepare of a project that uses it, wait for the project's use.
func claimTime(s Step) bool {
	return !s.Deferred() && (s.Project == "" || s.Phase == PhasePrepare)
}

// AtClaim returns the steps that run as soon as a lane is claimed: all of them, or with lazy setup
// only those not specific to one project's use.
func AtClaim(c *config.Config, steps []Step) []Step {
	if !Lazy(c) {
		return steps
	}
	return slices.DeleteFunc(slices.Clone(steps), func(s Step) bool { return !claimTime(s) })
}

// StepProject is the project a recorded step belongs to, or "" for the workspace's own steps.
func StepProject(step string) string {
	if step == PhasePrepare || strings.HasPrefix(step, "data.") {
		return ""
	}
	project, _, _ := strings.Cut(step, ".")
	return project
}

// checkoutCommand runs a post-checkout hook as Git would after creating a worktree.
func checkoutCommand(hook string) string {
	return "exec '" + strings.ReplaceAll(hook, "'", `'\''`) + `' 0000000000000000000000000000000000000000 "$(git rev-parse HEAD)" 1`
}

// Names returns the names of a plan's steps.
func Names(steps []Step) []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		out[i] = s.Name
	}
	return out
}

// Needed returns the steps a command in the project waits for (S12): everything not specific to one
// project, the project's own steps, and those it names in after. Of the data, it waits for the
// lane's, and for the scoped data that the project or a step in after uses.
func Needed(c *config.Config, project string, after []string) func(string) bool {
	users := []string{project}
	for _, a := range after {
		users = append(users, StepProject(a))
	}
	data := SelectData(c, users)
	return func(step string) bool {
		if name, ok := strings.CutPrefix(step, "data."); ok {
			// A block no longer configured is waited for, as every data step was.
			return c.Lanes.Data[name] == nil || slices.Contains(data, name)
		}
		if step == PhasePrepare || slices.Contains(after, step) {
			return true
		}
		return project != "" && strings.HasPrefix(step, project+".")
	}
}

// Incomplete is the error for a lane whose setup failed. It names the retry command.
func Incomplete(name string, s state.Step) error {
	why := s.Name + " failed"
	if s.Detail != "" {
		why += ": " + s.Detail
	}
	where := ""
	if s.Log != "" {
		where = ", log " + s.Log
	}
	p := problem.New(fmt.Sprintf("lane %s: setup incomplete (%s%s)", name, why, where), "aw setup "+name)
	var b strings.Builder
	if t := Tail(s.Log); t != "" {
		fmt.Fprintf(&b, "\nThe end of its log:\n%s", t)
	}
	// What prepare printed when it wrote the environment this step ran with, such as a tool it could
	// not find: printed once at claim time, it is otherwise gone by the time someone retries.
	for _, log := range prepareLogs(s) {
		if t := tail(log, prepareTailLines); t != "" {
			fmt.Fprintf(&b, "\n%s wrote the environment this step ran with, and said:\n%s", strings.TrimSuffix(filepath.Base(log), ".log"), t)
		}
	}
	if b.Len() > 0 {
		return fmt.Errorf("%w%s", p, b.String())
	}
	return p
}

// prepareLogs are the logs of the prepare steps that a failed step's environment came from: the
// workspace's, and its project's. A prepare step's own failure has none.
func prepareLogs(s state.Step) []string {
	if s.Log == "" || StepProject(s.Name) == "" || strings.HasSuffix(s.Name, "."+PhasePrepare) {
		return nil
	}
	dir := filepath.Dir(s.Log)
	return []string{filepath.Join(dir, PhasePrepare+".log"), filepath.Join(dir, StepProject(s.Name)+"."+PhasePrepare+".log")}
}

const (
	tailLines        = 20
	prepareTailLines = 5
	tailWidth        = 300
)

// Tail is the end of a hook's log, for an error: its last lines, none of them long. The whole log
// stays in its file.
func Tail(path string) string { return tail(path, tailLines) }

func tail(path string, max int) string {
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > max {
		lines = lines[len(lines)-max:]
	}
	for i, l := range lines {
		l = ui.Clean(l)
		if len(l) > tailWidth {
			l = l[:tailWidth] + "…"
		}
		lines[i] = "  " + l
	}
	return strings.TrimRight(strings.Join(lines, "\n"), " \n")
}

func firstFailed(steps []state.Step, want func(string) bool) *state.Step {
	for i := range steps {
		if steps[i].Status == state.StepFailed && want(steps[i].Name) {
			return &steps[i]
		}
	}
	return nil
}

// Busy reports whether a lane's setup is running, or about to: a live process has it, or the lane
// is setting up and its background process has not taken it yet.
func Busy(q state.Querier, l state.Lane) bool {
	s, err := state.LaneSetup(q, l.Number)
	if err != nil || s.Generation != l.Generation {
		return false
	}
	return alive(s) || (s.PID == 0 && l.State == state.LaneSettingUp && s.Age() < StartWindow)
}

// Unstarted returns the projects whose steps want selects and that have not finished, when nothing
// is running them: what a lazy setup leaves for the first command that needs it. "" stands for the
// steps at claim time, the scoped data included.
func Unstarted(c *config.Config, q state.Querier, l state.Lane, want func(string) bool) ([]string, error) {
	steps, err := state.Steps(q, l.Number, l.Generation)
	if err != nil {
		return nil, err
	}
	// A project with a failed step is not started again: that is aw setup's, which says why. Scoped
	// data that failed holds back only the projects that use it, and is itself not started again.
	failed, failedData := map[string]bool{}, map[string]bool{}
	for _, s := range steps {
		if s.Status != state.StepFailed {
			continue
		}
		if name, ok := strings.CutPrefix(s.Name, "data."); ok && Consumers(c, name) != nil {
			failedData[s.Name] = true
			continue
		}
		failed[StepProject(s.Name)] = true
	}
	blocked := func(step string) bool {
		p := StepProject(step)
		if failed[p] || failedData[step] {
			return true
		}
		return slices.ContainsFunc(Uses(c, p), func(d string) bool { return failedData["data."+d] })
	}
	var out []string
	for _, s := range steps {
		if p := StepProject(s.Name); want(s.Name) && !s.Finished() && !blocked(s.Name) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// Demanders returns which of users (projects, as a command's project and the steps it runs after
// name them) a lazy setup must be given for the scoped data steps pending to run: those whose use
// activates one of them. A data step belongs to no project (StepProject), so the projects that
// demand it are what select it (SelectData).
func Demanders(c *config.Config, users []string, pending []string) []string {
	var out []string
	for _, u := range users {
		if u == "" || slices.Contains(out, u) {
			continue
		}
		uses := Uses(c, u)
		if slices.ContainsFunc(pending, func(step string) bool {
			name, ok := strings.CutPrefix(step, "data.")
			return ok && slices.Contains(uses, name)
		}) {
			out = append(out, u)
		}
	}
	return out
}

// Recover notices setups whose process has gone (a crash or a reboot): what was running failed, and
// the lane is incomplete, so that a command waiting for it stops waiting and is told the fix.
func Recover(ctx context.Context, store *state.Store) error {
	active, err := state.ActiveSetups(store.DB())
	if err != nil || len(active) == 0 {
		return err
	}
	for _, s := range active {
		if alive(s) || (s.PID == 0 && s.Age() < StartWindow) {
			continue
		}
		s := s
		if err := store.Write(ctx, func(tx *sql.Tx) error {
			current, err := state.LaneSetup(tx, s.Lane)
			if err != nil || current.PID != s.PID || current.PIDStart != s.PIDStart {
				return err
			}
			if err := state.FailRunningSteps(tx, s.Lane, s.Generation, "aw's background setup stopped before it finished"); err != nil {
				return err
			}
			if err := state.SetSetupRunner(tx, s.Lane, 0, ""); err != nil {
				return err
			}
			return setLaneState(tx, s.Lane, s.Generation, state.LaneIncomplete)
		}); err != nil {
			return err
		}
	}
	return nil
}

func alive(s state.Setup) bool {
	if s.PID == 0 {
		return false
	}
	start, err := platform.ProcessIdentity(s.PID)
	return err == nil && start == s.PIDStart
}

// setLaneState moves a lane out of, or back into, setting up. A lane that has moved on (it was
// parked or finished meanwhile) keeps its state.
func setLaneState(tx *sql.Tx, lane, generation int, to string) error {
	l, err := state.LaneByNumber(tx, lane)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		return err
	}
	if l.Generation != generation || (l.State != state.LaneSettingUp && l.State != state.LaneIncomplete) {
		return nil
	}
	l.State, l.Updated = to, state.Now()
	return state.UpdateLane(tx, l)
}

// Stop ends the setup running in a lane and waits for it to go, before the lane is destroyed.
func Stop(ctx context.Context, store *state.Store, lane int) {
	s, err := state.LaneSetup(store.DB(), lane)
	if err != nil || !alive(s) || s.PID == os.Getpid() {
		return
	}
	syscall.Kill(s.PID, syscall.SIGTERM)
	deadline := time.Now().Add(killGrace + 2*time.Second)
	for alive(s) && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// Runner runs one lane's setup.
type Runner struct {
	Store    *state.Store
	Cfg      *config.Config
	Lane     state.Lane
	StateDir string // the lane's private state directory
	// Fresh is AW_FRESH: the lane's data was just created or reset.
	Fresh bool
	// Where returns the directory a project's steps run in, and their environment. "" is the lane root.
	Where func(project string) (string, []string, error)
	// Seats takes the resources a step needs, and returns how to give them back.
	Seats func(ctx context.Context, needs []string) (func(), error)
	// Provision creates or resets one data block.
	Provision func(ctx context.Context, data string, fromPool bool) error
	// InContainer returns the command that runs a hook in its project's container, or nil when the
	// project runs on the host. What starting the container says goes to the log. Project-level
	// prepare stays on the host: it writes the env files that commands in the container read.
	InContainer func(ctx context.Context, project, dir string, env []string, run, log string) ([]string, error)
	// Hooks are the projects' post-checkout hooks, from CheckoutHooks.
	Hooks map[string]string
	// After runs once the steps have, even if one failed, with the data blocks this run's steps
	// may have changed: the lane's, and the scoped blocks it selected that are ready. Its failure is
	// reported, not fatal.
	After func(ctx context.Context, data []string) error
	// Out is told about each step. It may be nil.
	Out io.Writer
	// Projects limits a lazy setup to the steps at claim time and these projects' own; nil runs
	// every step whatever [lanes] setup says, as aw setup <lane> does.
	Projects []string
	// Owner is the owner checkout, where prerequisites' checks run, and CacheDir the workspace's
	// state directory, which keeps their results for every lane. Without Owner none is checked.
	Owner, CacheDir string
	// RerunPrepare runs the prepare steps again even when they finished, as aw setup <lane> does:
	// what they write may depend on tools installed since, and they must be safe to rerun.
	RerunPrepare bool
	// Retry runs failed data activations again, as aw setup <lane> does. No other setup does (#192).
	Retry bool
}

// plan is the lane's plan: the projects it has checked out, as its recorded repositories say.
func (r *Runner) plan(q state.Querier, fromPool bool) []Step {
	var have, recorded []string
	if repos, err := state.LaneRepos(q, r.Lane.Number); err == nil && len(repos) > 0 {
		have = []string{}
		for _, rp := range repos {
			if rp.Project != "" {
				have = append(have, rp.Project)
			}
		}
	}
	if steps, err := state.Steps(q, r.Lane.Number, r.Lane.Generation); err == nil {
		for _, st := range steps {
			recorded = append(recorded, st.Name)
		}
	}
	return LanePlan(r.Cfg, fromPool, r.Hooks, have, recorded)
}

// fresh is AW_FRESH for step s: whether data it may use was just created or reset. A project's step
// sees the lane's data and the scoped data its use activates; the workspace's, only the lane's.
func (r *Runner) fresh(s Step) bool {
	if !r.Fresh {
		return false
	}
	for name := range r.Cfg.Lanes.Data {
		if Consumers(r.Cfg, name) == nil {
			return true
		}
	}
	return s.Project != "" && len(s.Uses) > 0
}

// runs reports whether this run runs step s.
func (r *Runner) runs(s Step) bool {
	switch {
	case r.Projects == nil:
		return true
	case s.Phase == PhaseData:
		return slices.Contains(SelectData(r.Cfg, r.Projects), s.Data)
	}
	return claimTime(s) || slices.Contains(r.Projects, s.Project)
}

// schedule is the order a run takes: the steps at claim time one at a time, then the scoped data it
// activates, one at a time, then each project's own steps, side by side.
type schedule struct {
	claim, data []Step
	projects    map[string][]Step
}

// arrange schedules the steps of the plan this run runs.
func (r *Runner) arrange(steps []Step) schedule {
	out := schedule{projects: map[string][]Step{}}
	for _, s := range steps {
		switch {
		case !r.runs(s):
		case claimTime(s):
			out.claim = append(out.claim, s)
		case s.Phase == PhaseData:
			out.data = append(out.data, s)
		default:
			out.projects[s.Project] = append(out.projects[s.Project], s)
		}
	}
	return out
}

func (r *Runner) say(format string, args ...any) {
	if r.Out != nil {
		fmt.Fprintf(r.Out, "aw: "+format+"\n", args...)
	}
}

// Run runs what is left of the lane's setup, and leaves the lane working or incomplete. The returned
// error names the retry command when a step failed.
func (r *Runner) Run(ctx context.Context) error {
	done, err := r.begin(ctx)
	if err != nil {
		return err
	}
	sched := r.arrange(r.plan(r.Store.DB(), done.fromPool))
	ok := true
	for _, s := range sched.claim {
		if !r.step(ctx, s, done) {
			ok = false
			break
		}
	}
	// Scoped data that failed holds back only the projects that use it. A block is activated only
	// once a project that demands it has its prerequisites: a machine that cannot set the project
	// up does not provision its data, and the block stays pending, not failed.
	var failed []string
	var unmet []string // projects whose prerequisites were not met
	if ok {
		for _, s := range sched.data {
			if done.isStale() {
				break
			}
			users := slices.DeleteFunc(r.demanders(s.Data, sched), func(p string) bool { return slices.Contains(unmet, p) })
			// One user that can be set up is enough: the others' prerequisites are checked with
			// their own steps. Those with none to wait for are looked at first.
			slices.SortStableFunc(users, func(a, b string) int {
				return min(len(ProjectPrereqs(r.Cfg, a)), 1) - min(len(ProjectPrereqs(r.Cfg, b)), 1)
			})
			gated := len(users) > 0
			for _, p := range users {
				if r.prereqsMet(ctx, p, sched, s, done) {
					gated = false
					break
				}
				unmet = append(unmet, p)
			}
			if gated || (len(users) == 0 && len(r.demanders(s.Data, sched)) > 0) {
				failed = append(failed, s.Data)
				continue
			}
			if !r.step(ctx, s, done) {
				failed = append(failed, s.Data)
			}
		}
	}
	if ok && !done.isStale() {
		var wg sync.WaitGroup
		for p, list := range sched.projects {
			if slices.Contains(unmet, p) || slices.ContainsFunc(list[0].Uses, func(d string) bool { return slices.Contains(failed, d) }) {
				continue
			}
			wg.Add(1)
			go func(list []Step) {
				defer wg.Done()
				for _, s := range list {
					if !r.step(ctx, s, done) {
						return
					}
				}
			}(list)
		}
		wg.Wait()
	}
	if r.After != nil {
		// After runs even when setup was stopped, as its comment on Runner says.
		if err := r.After(context.WithoutCancel(ctx), r.changed()); err != nil {
			r.say("warning: %v", err)
		}
	}
	return r.finish(ctx, done.me)
}

type begun struct {
	me state.Owner // this process, which holds the lane's setup
	// stale is set once this process finds it no longer holds the lane's setup: it runs and
	// records nothing more.
	stale    bool
	fromPool bool
	finished map[string]bool
	mu       sync.Mutex
	ready    map[string]bool // projects whose prerequisites this run found met
}

// begin records the plan and takes the lane's setup for this process.
func (r *Runner) begin(ctx context.Context) (*begun, error) {
	pid := os.Getpid()
	start, err := platform.ProcessIdentity(pid)
	if err != nil {
		return nil, err
	}
	b := &begun{me: state.Owner{PID: pid, Start: start}, finished: map[string]bool{}, ready: map[string]bool{}}
	err = r.Store.Write(ctx, func(tx *sql.Tx) error {
		if s, err := state.LaneSetup(tx, r.Lane.Number); err == nil {
			if alive(s) && s.PID != pid {
				return ErrRunning
			}
		} else if !errors.Is(err, state.ErrNotFound) {
			return err
		}
		// A recycled lane's data is reset, not kept, even when its claim recorded no setup (#192).
		var err error
		if b.fromPool, err = state.GenerationReused(tx, r.Lane.Number, r.Lane.Generation); err != nil {
			return err
		}
		if err := state.PlanSetup(tx, r.Lane.Number, r.Lane.Generation, b.fromPool, Names(r.plan(tx, b.fromPool))); err != nil {
			return err
		}
		if r.Retry {
			if err := state.RetryActivations(tx, r.Lane.Number, r.Lane.Generation); err != nil {
				return err
			}
		}
		if err := state.SetSetupRunner(tx, r.Lane.Number, pid, start); err != nil {
			return err
		}
		steps, err := state.Steps(tx, r.Lane.Number, r.Lane.Generation)
		if err != nil {
			return err
		}
		for _, s := range steps {
			if s.Finished() {
				b.finished[s.Name] = true
			}
		}
		return setLaneState(tx, r.Lane.Number, r.Lane.Generation, state.LaneSettingUp)
	})
	return b, err
}

// installStale reports whether a finished install's stamp has changed, such as a lockfile that a merge
// brought in, so that rerunning the lane's setup installs again.
func (r *Runner) installStale(s Step) bool {
	if s.Phase != PhaseInstall {
		return false
	}
	dir, _, err := r.Where(s.Project)
	if err != nil {
		return false
	}
	have, err := os.ReadFile(filepath.Join(r.StateDir, s.Project+".install-stamp"))
	return err != nil || string(have) != InstallStamp(s.Hook.Run, s.Stamp, dir)
}

// step runs one step, and reports whether the steps after it may run.
func (r *Runner) step(ctx context.Context, s Step, b *begun) bool {
	if b.isStale() {
		return false
	}
	if b.finished[s.Name] && !r.installStale(s) && !(r.RerunPrepare && s.Phase == PhasePrepare) {
		return true
	}
	log := filepath.Join(r.StateDir, "logs", "setup", s.Name+".log")
	if s.Project != "" && !claimTime(s) {
		b.mu.Lock()
		ready := b.ready[s.Project]
		b.mu.Unlock()
		if !ready {
			ok, why := r.awaitPrereqs(ctx, s, func(detail string) {
				r.say("%s: %s", s.Name, detail)
				// What the step waits on is recorded even as the wait is stopped.
				_ = r.Store.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
					return state.WaitStep(tx, r.Lane.Number, r.Lane.Generation, s.Name, detail)
				})
			})
			if !ok {
				// A stop may be why the wait ended, and the failure is recorded all the same.
				_ = r.Store.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
					return state.EndStep(tx, r.Lane.Number, r.Lane.Generation, s.Name, state.StepFailed, why, nil)
				})
				return false
			}
			b.mu.Lock()
			b.ready[s.Project] = true
			b.mu.Unlock()
		}
	}
	if s.Phase == PhaseData {
		return r.activate(ctx, s, b, log)
	}
	end := func(status, detail string, exit *int) bool {
		// Recording the end must survive a stop: the context may be why the step ended.
		if err := r.Store.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
			if err := r.holds(tx, b); err != nil {
				return err
			}
			return state.EndStep(tx, r.Lane.Number, r.Lane.Generation, s.Name, status, detail, exit)
		}); err != nil {
			r.say("%s: could not record its end: %v", s.Name, err)
			return false
		}
		return status == state.StepDone || status == state.StepSkipped
	}
	if err := r.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := r.holds(tx, b); err != nil {
			return err
		}
		return state.StartStep(tx, r.Lane.Number, r.Lane.Generation, s.Name, log)
	}); err != nil {
		if b.isStale() {
			return false
		}
		return end(state.StepFailed, err.Error(), nil)
	}
	if ctx.Err() != nil {
		return end(state.StepFailed, "stopped before it ran", nil)
	}
	dir, env, err := r.Where(s.Project)
	if err != nil {
		return end(state.StepFailed, err.Error(), nil)
	}
	stampPath, stamp := "", ""
	if s.Phase == PhaseInstall {
		stampPath = filepath.Join(r.StateDir, s.Project+".install-stamp")
		stamp = InstallStamp(s.Hook.Run, s.Stamp, dir)
		if have, err := os.ReadFile(stampPath); err == nil && string(have) == stamp {
			r.say("%s: unchanged, skipped", s.Name)
			return end(state.StepSkipped, "its stamp is unchanged", nil)
		}
	}
	release := func() {}
	if len(s.Hook.Needs) > 0 {
		r.say("%s: waiting for %s", s.Name, strings.Join(s.Hook.Needs, ", "))
		if release, err = r.Seats(ctx, s.Hook.Needs); err != nil {
			return end(state.StepFailed, err.Error(), nil)
		}
		// The seats' variables reach the step: where it runs is worked out once it holds them.
		if dir, env, err = r.Where(s.Project); err != nil {
			release()
			return end(state.StepFailed, err.Error(), nil)
		}
	}
	defer release()
	r.say("%s: running", s.Name)
	var argv []string
	if r.InContainer != nil && s.Project != "" && s.Phase != PhasePrepare && s.Phase != PhaseCheckout {
		if argv, err = r.InContainer(ctx, s.Project, dir, append(append([]string{}, env...), HookEnv(s.Phase, r.fresh(s))...), s.Hook.Run, log); err != nil {
			r.say("%s: %v", s.Name, err)
			return end(state.StepFailed, err.Error(), nil)
		}
	}
	code, err := Exec(ctx, Command{Dir: dir, Env: env, Run: s.Hook.Run, Argv: argv, Timeout: time.Duration(s.Hook.Timeout), Log: log, Phase: s.Phase, Fresh: r.fresh(s)})
	if err != nil {
		var c *int
		if code != 0 {
			c = &code
		}
		r.say("%s: %v", s.Name, err)
		return end(state.StepFailed, err.Error(), c)
	}
	if stampPath != "" {
		if err := os.WriteFile(stampPath, []byte(stamp), 0o600); err != nil {
			return end(state.StepFailed, fmt.Sprintf("recording its stamp: %v", err), &code)
		}
	}
	r.say("%s: done", s.Name)
	return end(state.StepDone, "", &code)
}

// activate runs a data step: it claims the block's activation, provisions it with no transaction
// open, and records the result only if the lane's generation and setup are still this run's, so a
// provider that returns after the lane was recycled or taken over records nothing about readiness.
// What the provider made is recorded as the lane's as it goes, either way.
func (r *Runner) activate(ctx context.Context, s Step, b *begun, log string) bool {
	var a state.Activation
	var claimed bool
	if err := r.Store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		a, claimed, err = state.ClaimActivation(tx, state.Claim{Lane: r.Lane.Number, Generation: r.Lane.Generation,
			Data: s.Data, Owner: b.me, Live: liveOwner, Log: log, Retry: r.Retry})
		return err
	}); err != nil {
		if errors.Is(err, state.ErrStale) {
			b.setStale()
		}
		r.say("%s: %v", s.Name, err)
		return false
	}
	if !claimed && a.Holder.PID > 0 && a.Holder != b.me {
		b.setStale() // another process has the lane's setup now
	}
	if !claimed {
		if !a.Ready() {
			r.say("%s: %s %s", s.Name, a.Status, a.Detail)
		}
		return a.Ready()
	}
	var err error
	if ctx.Err() != nil {
		err = errors.New("stopped before it ran")
	} else {
		r.say("%s: running", s.Name)
		err = r.Provision(ctx, s.Data, b.fromPool)
	}
	status, detail := state.StepDone, ""
	if err != nil {
		status, detail = state.StepFailed, err.Error()
		r.say("%s: %v", s.Name, err)
	}
	// Recording the end must survive a stop: the context may be why the step ended.
	if werr := r.Store.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		return state.CompleteActivation(tx, r.Lane.Number, r.Lane.Generation, s.Data, b.me, status, detail)
	}); werr != nil {
		if errors.Is(werr, state.ErrStale) {
			b.setStale()
		}
		r.say("%s: could not record its end: %v", s.Name, werr)
		return false
	}
	if err == nil {
		r.say("%s: done", s.Name)
	}
	return err == nil
}

// holds returns state.ErrStale, and marks the run stale, unless this process still holds the
// lane's setup in its generation.
func (r *Runner) holds(tx *sql.Tx, b *begun) error {
	err := state.Holds(tx, r.Lane.Number, r.Lane.Generation, b.me)
	if errors.Is(err, state.ErrStale) {
		b.setStale()
	}
	return err
}

func (b *begun) setStale() {
	b.mu.Lock()
	b.stale = true
	b.mu.Unlock()
}

func (b *begun) isStale() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stale
}

// demanders are the projects of this run whose use activates scoped data block name: those asked
// for, or, when the run runs every step (Projects nil), those it sets up.
func (r *Runner) demanders(name string, sched schedule) []string {
	var cand []string
	if r.Projects != nil {
		cand = slices.Clone(r.Projects)
	} else {
		for p := range sched.projects {
			cand = append(cand, p)
		}
	}
	slices.Sort(cand)
	var out []string
	for _, p := range slices.Compact(cand) {
		if slices.Contains(Uses(r.Cfg, p), name) {
			out = append(out, p)
		}
	}
	return out
}

// prereqsMet checks a project's prerequisites before scoped data it demands is activated. The wait
// is shown on the project's first step in this run, or else on the data step, and so is the failure
// when the wait ends without them.
func (r *Runner) prereqsMet(ctx context.Context, project string, sched schedule, data Step, b *begun) bool {
	b.mu.Lock()
	ready := b.ready[project]
	b.mu.Unlock()
	if ready {
		return true
	}
	at := data
	if list := sched.projects[project]; len(list) > 0 {
		at = list[0]
	}
	ok, why := r.awaitPrereqs(ctx, Step{Name: at.Name, Project: project}, func(detail string) {
		r.say("%s: %s", at.Name, detail)
		_ = r.Store.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
			if err := r.holds(tx, b); err != nil {
				return err
			}
			return state.WaitStep(tx, r.Lane.Number, r.Lane.Generation, at.Name, detail)
		})
	})
	if !ok {
		_ = r.Store.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
			if err := r.holds(tx, b); err != nil {
				return err
			}
			return state.EndStep(tx, r.Lane.Number, r.Lane.Generation, at.Name, state.StepFailed, why, nil)
		})
		return false
	}
	b.mu.Lock()
	b.ready[project] = true
	b.mu.Unlock()
	return true
}

// changed are the data blocks After looks at: the lane's, and the scoped blocks this run selected
// (every one, when it runs every step) that are ready now. A scoped block that failed, or that
// nothing has used, is not contacted, whatever objects it retains (#192).
func (r *Runner) changed() []string {
	var out []string
	for name := range r.Cfg.Lanes.Data {
		if Consumers(r.Cfg, name) == nil {
			out = append(out, name)
			continue
		}
		if r.Projects != nil && !slices.Contains(SelectData(r.Cfg, r.Projects), name) {
			continue
		}
		if a, err := state.ActivationOf(r.Store.DB(), r.Lane.Number, r.Lane.Generation, name); err == nil && a.Ready() {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func liveOwner(o state.Owner) bool { return alive(state.Setup{PID: o.PID, PIDStart: o.Start}) }

// InstallStamp is the hash of the install command and the contents of its stamp files, so that a
// checkout reinstalls when either changes. A first install has no stamp to compare with.
func InstallStamp(run string, files []string, dir string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", run)
	for _, f := range files {
		fmt.Fprintf(h, "%s\x00", f)
		data, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			fmt.Fprint(h, "missing\x00")
			continue
		}
		h.Write(data)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// finish moves the lane on, gives up the setup, and reports the first failure.
func (r *Runner) finish(ctx context.Context, me state.Owner) error {
	// Scoped data this run did not activate waits for a use, as its projects' steps do.
	waits := map[string]bool{}
	for _, s := range r.plan(r.Store.DB(), false) {
		if s.Phase == PhaseData && !r.runs(s) {
			waits[s.Name] = true
		}
	}
	var failed *state.Step
	// The record of how setup ended is written even when it was stopped.
	err := r.Store.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		// A late provider can return after another setup took over this lane.
		// Clearing its runner would allow a third setup to start concurrently.
		holder, err := state.LaneSetup(tx, r.Lane.Number)
		if errors.Is(err, state.ErrNotFound) {
			return state.ErrStale
		}
		if err != nil {
			return err
		}
		if holder.Generation != r.Lane.Generation || holder.PID != me.PID || holder.PIDStart != me.Start {
			return state.ErrStale
		}
		steps, err := state.Steps(tx, r.Lane.Number, r.Lane.Generation)
		if err != nil {
			return err
		}
		// A lazy setup leaves the projects it was not asked for until they are first used, and a
		// failure there, such as another project's scoped data, is not this run's to report.
		ran := func(step string) bool {
			return r.Projects == nil || (StepProject(step) == "" && !waits[step]) || slices.Contains(r.Projects, StepProject(step))
		}
		failed = firstFailed(steps, ran)
		pending := false
		for _, s := range steps {
			pending = pending || (ran(s.Name) && !s.Finished())
		}
		if err := state.SetSetupRunner(tx, r.Lane.Number, 0, ""); err != nil {
			return err
		}
		to := state.LaneClaimed
		if failed != nil || pending {
			to = state.LaneIncomplete
		}
		return setLaneState(tx, r.Lane.Number, r.Lane.Generation, to)
	})
	if err != nil {
		return err
	}
	if failed != nil {
		return Incomplete(r.Lane.Name, *failed)
	}
	return nil
}

// Command is one hook to run.
type Command struct {
	Dir string
	Env []string
	Run string
	// Argv replaces Run for a hook in a container: a keeper. Its log is then appended to, after what
	// starting the container wrote.
	Argv    []string
	Timeout time.Duration // 0 means none
	Log     string
	Phase   string
	Fresh   bool
}

// HookEnv is the environment only hooks receive.
func HookEnv(phase string, fresh bool) []string {
	f := "0"
	if fresh {
		f = "1"
	}
	return []string{"AW_PHASE=" + phase, "AW_FRESH=" + f}
}

// Exec runs a hook in its own process group, with its output in the log. It returns the exit status,
// and an error saying why the hook did not succeed.
func Exec(ctx context.Context, c Command) (int, error) {
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	if err := os.MkdirAll(filepath.Dir(c.Log), 0o700); err != nil {
		return 0, err
	}
	mode := os.O_TRUNC
	if c.Argv != nil {
		mode = os.O_APPEND
	}
	log, err := os.OpenFile(c.Log, os.O_CREATE|os.O_WRONLY|mode, 0o600)
	if err != nil {
		return 0, err
	}
	defer log.Close()
	cmd := exec.Command("sh", "-c", c.Run)
	if c.Argv != nil {
		cmd = exec.Command(c.Argv[0], c.Argv[1:]...)
	}
	cmd.Dir, cmd.Stdout, cmd.Stderr = c.Dir, log, log
	// aw starts the hook itself, so Git's repository-local variables in its own environment are not the hook's.
	cmd.Env = append(append(gitenv.Without(os.Environ()), c.Env...), HookEnv(c.Phase, c.Fresh)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pgid := cmd.Process.Pid
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	var werr error
	stopped := false
	select {
	case werr = <-waited:
	case <-ctx.Done():
		stopped = true
		syscall.Kill(-pgid, syscall.SIGTERM)
		select {
		case werr = <-waited:
		case <-time.After(killGrace):
			syscall.Kill(-pgid, syscall.SIGKILL)
			werr = <-waited
		}
	}
	if stopped {
		syscall.Kill(-pgid, syscall.SIGKILL) // anything it left behind
		procs.Reap(c.Log, 0)
	}
	switch {
	case stopped && errors.Is(ctx.Err(), context.DeadlineExceeded):
		return 0, fmt.Errorf("it took longer than its timeout of %s", c.Timeout)
	case stopped:
		return 0, errors.New("it was stopped")
	case werr == nil:
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(werr, &ee) {
		return ee.ExitCode(), fmt.Errorf("exit status %d", ee.ExitCode())
	}
	return 0, werr
}
