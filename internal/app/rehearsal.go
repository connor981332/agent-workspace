package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/config"
	gitrun "github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/harness/descriptor"
	"github.com/connor981332/agent-workspace/internal/inspect"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/lifecycle"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/subprocess"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// Rehearse creates two lanes at once, sets them up and starts their servers, checks that they do not
// collide and that nothing was written into the owner checkout, recycles one through the warm pool
// and tears both down. It returns the collisions it found; an error is a rehearsal that could not
// finish.
func Rehearse(ctx context.Context, ws *workspace.Workspace, c *config.Config, out, errOut io.Writer) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	r := &rehearsal{exe: exe, owner: ws.Owner, projects: c.Projects, repos: OwnerRepos(ws, c), progress: errOut, lanes: map[string]string{}}
	repos := r.repos
	snapshot := func() []string { return ownerStatus(ctx, repos) }
	before := snapshot()
	projects, err := ScanProjects(ws, c)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		for _, f := range p.Findings {
			if f.Kind == "hardcoded-port" || f.Kind == "fixed-database" || f.Kind == "fixed-redis" {
				r.collide("%s %s:%d: %s", f.Project, f.File, f.Line, f.Message)
			}
		}
	}
	names := []string{"rehearse first", "rehearse second"}
	done := make(chan laneRun, 2)
	for _, purpose := range names {
		go func() {
			text, err := r.aw(ctx, ws.Owner, "attach", purpose, "--json")
			var claim struct {
				Dir  string `json:"lane"`
				Name string `json:"name"`
			}
			if err == nil {
				err = json.Unmarshal([]byte(text), &claim)
			}
			done <- laneRun{claim.Name, claim.Dir, err}
		}()
	}
	var lanesMade []laneRun
	var failed error
	for range names {
		l := <-done
		if l.err != nil {
			failed = l.err
			continue
		}
		if slices.ContainsFunc(lanesMade, func(m laneRun) bool { return m.dir == l.dir || m.name == l.name }) {
			failed = problem.Errorf("both claims returned lane %s, so the two lanes could not be compared", ui.Clean(l.name)).WithFix("run aw rehearse from a terminal that is not an agent session, and report this as a bug in aw")
			continue
		}
		lanesMade = append(lanesMade, l)
	}
	err = failed
	if err == nil {
		err = r.exercise(ctx, ws, c, lanesMade, out)
	}
	if err == nil {
		r.checkoutHookTimes(ws, c, lanesMade, out)
		// A lane is recycled and claimed again, as the warm pool does, so that what only
		// recycling runs (switching each worktree, the reset hooks, the checkout hooks
		// in a reused lane) is tried before a real lane meets it.
		var warm laneRun
		if warm, err = r.recycle(ctx, ws, lanesMade[0], out); err == nil {
			lanesMade[0] = warm
		}
	}
	fmt.Fprintln(out, "Tearing down the two lanes.")
	tctx := ctx
	if ctx.Err() != nil {
		// The time limit was reached: the lanes are still removed, within a limit of their own,
		// rather than left behind with steps cut short.
		fmt.Fprintf(errOut, "aw: the rehearsal reached its time limit (%s); removing its lanes\n", RehearsalLimit)
		var cancel context.CancelFunc
		tctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
	}
	if terr := r.teardown(tctx, ws, c, lanesMade); terr != nil {
		r.collide("left behind: %v", terr)
	}
	if changed := statusChanges(before, snapshot()); len(changed) > 0 {
		where := "the owner checkout"
		if workspace.IsRehearsal(ws.Owner) {
			where = "its throwaway copy's own checkout, not yours"
		}
		r.collide("the rehearsal wrote into %s: %s", where, strings.Join(changed, ", "))
	}
	return r.collisions, err
}

// RehearseLane rehearses lane l's proposal, as the lane has it now, in a throwaway copy of the
// workspace, and removes the copy. failed is a rehearsal that ran and did not pass; err is one that
// could not run.
func RehearseLane(ctx context.Context, m *lanes.Manager, l state.Lane, out, errOut io.Writer) (failed, err error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(out, "Rehearsing lane %s in a throwaway copy of the workspace. Your checkout and containers are not touched.\n", ui.Clean(l.Name))
	copied, err := m.BuildRehearsal(ctx, l, RandomHex(4), func(line string) { fmt.Fprintln(errOut, "aw: "+line) })
	if copied != nil {
		defer func() {
			// The copy is removed even when the rehearsal was interrupted, within a limit of its own.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
			defer cancel()
			if err := destroyRehearsal(cleanup, copied, errOut); err != nil {
				fmt.Fprintf(errOut, "aw: warning: the throwaway copy was not fully removed: %v\n", err)
			}
		}()
	}
	if err != nil {
		return nil, err
	}
	realRepos := OwnerRepos(m.WS, m.Cfg)
	realBefore := ownerStatus(ctx, realRepos)
	copied.Started = true
	env := rehearsalEnv(exe, copied.Owner)
	infra := InfraOf(&workspace.Workspace{Owner: copied.Owner}, copied.Cfg)
	if infra.Configured() {
		c := subprocess.Cmd{Argv: []string{exe, "infra", "up"}, Dir: copied.Owner, Environ: env, Stdout: errOut, Stderr: errOut}
		if err := c.Run(ctx); err != nil {
			return nil, fmt.Errorf("the proposal's shared infrastructure did not start: %w", subprocess.Reason(err))
		}
	}
	c := subprocess.Cmd{Argv: []string{exe, "rehearse"}, Dir: copied.Owner, Environ: env, Stdout: out, Stderr: errOut}
	ran := subprocess.Reason(c.Run(ctx))
	if changed := statusChanges(realBefore, ownerStatus(ctx, realRepos)); len(changed) > 0 {
		fmt.Fprintf(errOut, "aw: warning: your real checkout changed during the rehearsal (you may have changed it yourself): %s\n", ui.Clean(strings.Join(changed, ", ")))
	}
	if ran != nil {
		return fmt.Errorf("the rehearsal of lane %s failed: %w", l.Name, ran), nil
	}
	return nil, nil
}

// collisionKey matches the variables that must differ between two lanes.
var collisionKey = regexp.MustCompile(`^AW_HOSTNAME$|^AW_PORT_|DATABASE|_DB_|REDIS|BUCKET|^PORT$|_URL$`)

type rehearsal struct {
	exe, owner string
	collisions []string
	projects   map[string]*config.Project // the workspace's projects
	repos      []string                   // the owner checkout's repositories
	// progress is where a step that waits on the human says so while the rehearsal runs, and
	// lanes names each lane's root, for those lines.
	progress io.Writer
	lanes    map[string]string
	mu       sync.Mutex
}

func (r *rehearsal) aw(ctx context.Context, dir string, args ...string) (string, error) {
	// The rehearsal's lanes are nobody's session: with the caller's identity, attach would return
	// the caller's lane for both claims, and the hook would move the caller onto it.
	var buf, errBuf bytes.Buffer
	c := subprocess.Cmd{Argv: append([]string{r.exe}, args...), Dir: dir, Environ: rehearsalEnv(r.exe, dir), Stdout: &buf, Stderr: &errBuf}
	if r.progress != nil {
		// A setup waiting on the human, such as for a prerequisite, says so at once (#110): the
		// rest of what the step prints is only shown if it fails.
		w := &waitingLines{r: r, lane: r.lanes[dir]}
		if w.lane == "" {
			w.lane = filepath.Base(dir)
		}
		c.Stderr = io.MultiWriter(&errBuf, w)
	}
	if err := c.Run(ctx); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return buf.String(), fmt.Errorf("%s: stopped by the rehearsal's time limit (%s), so its own output may be cut short", strings.Join(args, " "), RehearsalLimit)
		}
		return buf.String(), &awError{text: fmt.Sprintf("%s: %s", strings.Join(args, " "), strings.TrimSpace(errBuf.String())), code: exitCode(err)}
	}
	return buf.String(), nil
}

// awError is an aw command the rehearsal ran that failed: what it said, and its exit status, so
// that a decision reads the status rather than the text.
type awError struct {
	text string
	code int
}

// RehearsalLimit bounds a rehearsal, waits on the human included.
const RehearsalLimit = 20 * time.Minute

// waitingLines passes on, as they come, the lines of a step's output that say it waits on the human.
type waitingLines struct {
	r    *rehearsal
	lane string
	part []byte
}

func (w *waitingLines) Write(p []byte) (int, error) {
	w.part = append(w.part, p...)
	for {
		i := bytes.IndexByte(w.part, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := strings.TrimPrefix(string(w.part[:i]), "aw: ")
		w.part = w.part[i+1:]
		if strings.Contains(line, "waiting on you") {
			w.r.mu.Lock()
			fmt.Fprintf(w.r.progress, "aw: lane %s: %s\n", ui.Clean(w.lane), ui.Clean(line))
			w.r.mu.Unlock()
		}
	}
}

// serveOne starts a resource in one lane and stops it again.
func (r *rehearsal) serveOne(ctx context.Context, name string, l laneRun, root func(laneRun) string) {
	if _, err := r.aw(ctx, root(l), "serve", name); err != nil {
		r.collide("resource %s did not start in lane %s: %v", name, l.name, err)
	}
	r.aw(ctx, root(l), "stop", name)
}

func (r *rehearsal) collide(format string, args ...any) {
	r.collisions = append(r.collisions, fmt.Sprintf(format, args...))
}

func parseEnv(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			out[k] = v
		}
	}
	return out
}

// rehearsalEnv runs aw in the copy as nobody's session, with this very binary.
func rehearsalEnv(exe, dir string) []string {
	drop := []string{sessions.Var + "=", sessions.PIDVar + "=", "AW_TOOL_PATH=", "AW_LAUNCHED=", "PWD="}
	for _, d := range descriptor.All() {
		drop = append(drop, d.SessionEnv+"=")
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return slices.ContainsFunc(drop, func(p string) bool { return strings.HasPrefix(kv, p) })
	})
	return append(env, "AW_LAUNCHED=1", "AW_TOOL_PATH="+exe, "PWD="+dir)
}

// destroyRehearsal removes everything the copy made: its containers, infrastructure and files.
func destroyRehearsal(ctx context.Context, r *lanes.Rehearsal, out io.Writer) error {
	var errs []error
	ws := &workspace.Workspace{Owner: r.Owner}
	if r.Cfg != nil && r.Started {
		for _, name := range slices.Sorted(maps.Keys(r.Cfg.Projects)) {
			if !r.Cfg.Projects[name].InContainer() {
				continue
			}
			d, err := DevcontainerIn(ws, r.Cfg, name)
			if err == nil {
				err = d.Destroy(ctx)
			}
			errs = append(errs, err)
		}
		if infra := InfraOf(ws, r.Cfg); infra.Configured() {
			errs = append(errs, infra.Destroy(ctx, out))
		}
	}
	errs = append(errs, r.Remove())
	return errors.Join(errs...)
}

// ownerStatus is what is uncommitted in each repository, one entry per file.
func ownerStatus(ctx context.Context, repos []string) []string {
	var out []string
	for _, dir := range repos {
		text, _ := gitrun.In(dir).Run(ctx, append([]string{"status", "--porcelain", "-uall", "--"}, NotLanes...)...)
		for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
			if line != "" {
				out = append(out, filepath.Base(dir)+": "+line)
			}
		}
	}
	return out
}

// statusChanges lists what appeared, changed state or went away between two statuses.
func statusChanges(before, after []string) []string {
	var out []string
	for _, l := range after {
		if !slices.Contains(before, l) {
			out = append(out, l)
		}
	}
	for _, l := range before {
		if !slices.Contains(after, l) {
			out = append(out, "no longer: "+l)
		}
	}
	return out
}

type laneRun struct {
	name, dir string
	err       error
}

// exercise sets up both lanes, starts their servers, and compares what they got.
func (r *rehearsal) exercise(ctx context.Context, ws *workspace.Workspace, c *config.Config, lanesMade []laneRun, out io.Writer) error {
	fmt.Fprintf(out, "Claimed lanes %s and %s.\n", lanesMade[0].name, lanesMade[1].name)
	root := func(l laneRun) string { return filepath.Join(ws.Owner, ".worktrees", l.dir) }
	for _, l := range lanesMade {
		r.lanes[root(l)] = l.name
	}
	envs := map[string][2]map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(c.Projects)) {
		var pair [2]map[string]string
		for i, l := range lanesMade {
			text, err := r.aw(ctx, root(l), "run", name, "env")
			if err != nil {
				return fmt.Errorf("setting up lane %s: %w", l.name, err)
			}
			pair[i] = parseEnv(text)
		}
		envs[name] = pair
		if smoke := c.Projects[name].Smoke; smoke != "" {
			for _, l := range lanesMade {
				if _, err := r.aw(ctx, root(l), "run", name, "sh", "-c", smoke); err != nil {
					r.collide("%s's smoke command failed in lane %s: %v", name, l.name, err)
				}
			}
		}
	}
	rs := map[string]int{}
	for name, res := range c.Resources {
		if res.Kind == "process" {
			rs[name] = res.Capacity
		}
	}
	if c.Lanes.ServerCapacity > 0 && implicitServers(c) {
		rs["servers"] = c.Lanes.ServerCapacity
	}
	b := broker.ForConfig(c)
	for _, name := range slices.Sorted(maps.Keys(rs)) {
		free := rs[name]
		if res, err := b.Lookup(name); err == nil {
			if port, busy := b.OwnerServer(res); busy {
				free-- // the owner's own server holds a seat, as owner_counts says it should
				if free < 2 {
					fmt.Fprintf(out, "%s.\n", problem.Errorf("Skipped resource %s: your own server on port %d holds 1 of its %d seats, so the two lanes cannot both be served", name, port, rs[name]).WithFix("stop it and rerun aw rehearse to test them side by side"))
					r.serveOne(ctx, name, lanesMade[0], root)
					continue
				}
			}
		}
		if free >= 2 {
			for _, l := range lanesMade {
				if _, err := r.aw(ctx, root(l), "serve", name); err != nil {
					hint := " (a fixed port?)"
					if ae := (*awError)(nil); errors.As(err, &ae) && ae.code == exitQueued {
						hint = " (it was queued: something else holds the seats)"
					}
					r.collide("resource %s did not start in lane %s%s: %v", name, l.name, hint, err)
				}
			}
			for _, l := range lanesMade {
				r.aw(ctx, root(l), "stop", name)
			}
		} else {
			for _, l := range lanesMade {
				r.serveOne(ctx, name, l, root)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(envs)) {
		a, b := envs[name][0], envs[name][1]
		for _, key := range slices.Sorted(maps.Keys(a)) {
			// A value both inherited from this shell is not something the lanes were given.
			if collisionKey.MatchString(key) && a[key] != "" && a[key] == b[key] && a[key] != os.Getenv(key) {
				r.collide("%s: both lanes have %s=%s", name, key, a[key])
			}
		}
	}
	return nil
}

func implicitServers(c *config.Config) bool {
	claimed := map[string]bool{}
	for _, r := range c.Resources {
		for _, s := range r.Servers {
			claimed[s] = true
		}
	}
	for name, p := range c.Projects {
		for s := range p.Servers {
			if !claimed[name+"."+s] {
				return true
			}
		}
	}
	return false
}

// teardown removes the two lanes and what they made, and confirms that nothing is left. Whatever a
// lane's setup wrote in a worktree is committed first, because aw discard rightly refuses to lose
// uncommitted work.
func (r *rehearsal) teardown(ctx context.Context, ws *workspace.Workspace, c *config.Config, made []laneRun) error {
	dir, err := ws.StateDir()
	if err != nil {
		return err
	}
	var left []string
	for _, l := range made {
		root := filepath.Join(ws.Owner, ".worktrees", l.dir)
		worktrees := []string{root}
		branch := c.Lanes.BranchPrefix + l.name
		for _, name := range slices.Sorted(maps.Keys(c.Projects)) {
			p := c.Projects[name]
			if p.Directory != "." && p.Lanes != "shared" {
				worktrees = append(worktrees, filepath.Join(ws.Owner, p.Directory, ".worktrees", l.dir))
			}
		}
		for _, w := range worktrees {
			// A lane root that is a plain directory has no .git of its own, and git run there would
			// commit whatever checkout is around it: the owner's.
			if _, err := os.Lstat(filepath.Join(w, ".git")); err != nil {
				continue
			}
			g := gitrun.In(w)
			g.Run(ctx, "add", "-A")
			g.Run(ctx, "-c", "user.name=aw", "-c", "user.email=aw@localhost", "commit", "-q", "--no-verify", "-m", "rehearsal")
		}
		if _, err := r.aw(ctx, ws.Owner, "discard", l.name, "--yes"); err != nil {
			left = append(left, err.Error())
		}
		for _, w := range worktrees {
			if _, err := os.Stat(w); err == nil {
				left = append(left, w)
			}
		}
		for _, repo := range OwnerRepos(ws, c) {
			g := gitrun.In(repo)
			if ok, _ := g.OK(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); ok {
				g.Run(ctx, "branch", "-D", branch)
			}
			refs, _ := g.Run(ctx, "for-each-ref", "--format=%(refname)", "refs/aw/archive/"+l.name)
			for _, ref := range strings.Fields(refs) {
				g.Run(ctx, "update-ref", "-d", ref)
			}
		}
		s, err := state.Open(dir, state.ReadOnly)
		if err != nil {
			continue
		}
		if ls, err := state.LaneByName(s.DB(), l.name); err == nil && ls.State != state.LanePool {
			left = append(left, "lane "+l.name)
		}
		s.Close()
	}
	if len(left) > 0 {
		return errors.New(strings.Join(left, ", "))
	}
	return nil
}

// slowCheckoutHook is how long a repository's own post-checkout hook may take in a lane before the
// rehearsal points out that every new lane pays for it.
const slowCheckoutHook = 30 * time.Second

// checkoutHookTimes says how long each project's own post-checkout hook took in the lanes, since
// every lane, new or recycled, runs it.
func (r *rehearsal) checkoutHookTimes(ws *workspace.Workspace, c *config.Config, made []laneRun, out io.Writer) {
	dir, err := ws.StateDir()
	if err != nil {
		return
	}
	s, err := state.Open(dir, state.ReadOnly)
	if err != nil {
		return
	}
	defer s.Close()
	longest := map[string]time.Duration{}
	for _, l := range made {
		ls, err := state.LaneByName(s.DB(), l.name)
		if err != nil {
			continue
		}
		steps, _ := state.Steps(s.DB(), ls.Number, ls.Generation)
		for _, st := range steps {
			if !strings.HasSuffix(st.Name, "."+lifecycle.PhaseCheckout) {
				continue
			}
			began, err1 := time.Parse(time.RFC3339Nano, st.Started)
			ended, err2 := time.Parse(time.RFC3339Nano, st.Ended)
			if err1 == nil && err2 == nil && ended.Sub(began) > longest[st.Name] {
				longest[st.Name] = ended.Sub(began)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(longest)) {
		d := longest[name].Round(time.Second)
		if longest[name] < time.Second {
			d = longest[name].Round(time.Millisecond)
		}
		fmt.Fprintf(out, "%s took %s in a lane; every new or recycled lane runs it.\n", name, d)
		if longest[name] >= slowCheckoutHook {
			project, _, _ := strings.Cut(name, ".")
			fmt.Fprintf(out, "  If lanes do not need it, post_checkout = \"skip\" under [projects.%s] turns it off.\n", project)
		}
	}
}

// recycle sends a rehearsal lane through the warm pool: its branches go back to the base, aw sweep
// recycles it, and a new claim takes it from the pool and sets it up again. A lane sweep would keep
// is a finding: real lanes like it would never be recycled. It returns the lane to tear down.
func (r *rehearsal) recycle(ctx context.Context, ws *workspace.Workspace, l laneRun, out io.Writer) (laneRun, error) {
	fmt.Fprintf(out, "Recycling lane %s and claiming it again from the pool.\n", l.name)
	root := filepath.Join(ws.Owner, ".worktrees", l.dir)
	if _, err := r.aw(ctx, root, "reset-branch"); err != nil {
		r.collide("lane %s could not be reset to its base for recycling: %v", l.name, err)
		return l, nil
	}
	text, err := r.aw(ctx, ws.Owner, "sweep", "--apply", l.name, "--json")
	var rep struct {
		Lanes []struct {
			Action, Reason, Result, Error string
			Actions                       []lanes.NextAction
		} `json:"lanes"`
	}
	if jerr := json.Unmarshal([]byte(text), &rep); jerr != nil || len(rep.Lanes) != 1 {
		r.collide("recycling lane %s failed: %v", l.name, err)
		return l, nil
	}
	// With the pool full, or [lanes] pool = 0, a proven-merged lane is removed instead: that it
	// was proven is what matters, and the new claim below makes a lane from scratch.
	d := rep.Lanes[0]
	switch {
	case d.Action != lanes.ActionRecycle && d.Action != lanes.ActionDestroy:
		fix := ""
		for _, a := range d.Actions {
			if a.Blocker == "ignored" && a.Authority == lanes.AuthReview {
				fix = "; declare its build output with " + a.Command + ", reviewed like any team configuration"
			}
		}
		r.collide("a lane like %s would never be recycled: %s%s", l.name, d.Reason, fix)
		return l, nil
	case d.Result != "done":
		r.collide("recycling lane %s failed: %s", l.name, d.Error)
		return l, nil
	}
	r.dropArchives(ctx, ws, l.name)
	text, err = r.aw(ctx, ws.Owner, "attach", "rehearse warm", "--json")
	var claim struct {
		Dir      string `json:"lane"`
		Name     string `json:"name"`
		FromPool bool   `json:"from_pool"`
	}
	if err == nil {
		err = json.Unmarshal([]byte(text), &claim)
	}
	if err != nil {
		return laneRun{}, fmt.Errorf("claiming a lane from the pool after recycling: %w", err)
	}
	warm := laneRun{name: claim.Name, dir: claim.Dir}
	if d.Action == lanes.ActionRecycle && !claim.FromPool {
		r.collide("the recycled lane did not go back to the pool, so a new claim did not reuse it")
	}
	// aw run waits for the warm lane's setup, and fails if a step of it did.
	for _, name := range slices.Sorted(maps.Keys(r.projects)) {
		if _, err := r.aw(ctx, filepath.Join(ws.Owner, ".worktrees", warm.dir), "run", name, "true"); err != nil {
			r.collide("setting up a recycled lane failed: %v", err)
			break
		}
	}
	return warm, nil
}

// dropArchives removes what resetting a rehearsal lane archived: it was never anybody's work.
func (r *rehearsal) dropArchives(ctx context.Context, ws *workspace.Workspace, name string) {
	for _, repo := range r.repos {
		g := gitrun.In(repo)
		refs, _ := g.Run(ctx, "for-each-ref", "--format=%(refname)", "refs/aw/archive/"+name)
		for _, ref := range strings.Fields(refs) {
			g.Run(ctx, "update-ref", "-d", ref)
		}
	}
}

// ScanProjects inspects each project the owner checkout has.
func ScanProjects(ws *workspace.Workspace, c *config.Config) ([]*inspect.Project, error) {
	var out []*inspect.Project
	for _, name := range slices.Sorted(maps.Keys(c.Projects)) {
		dir := filepath.Join(ws.Owner, c.Projects[name].Directory)
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		pr := c.Projects[name]
		p, err := inspect.Scan(context.Background(), name, dir, pr.Directory, slices.Concat(pr.Secrets, pr.LocalFiles))
		if err != nil {
			return nil, err
		}
		p.DropAccepted(c.Projects[name].Accepted)
		out = append(out, p)
	}
	return out, nil
}

// exitQueued is the status aw serve exits with when it joined the queue (cli.ExitQueued, R93).
const exitQueued = 3

func (e *awError) Error() string { return e.text }

// exitCode is a failed run's exit status, or -1 when it did not exit on its own.
func exitCode(err error) int {
	var e *subprocess.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return -1
}
