package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/plans"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// openForRead opens the workspace for a read-only view: the configuration from the cache or the
// files, and the state read-only. It writes nothing, and works before any state exists.
func openForRead() (*lanes.Manager, func(), error) {
	a, err := app.Open(context.Background(), app.Options{Mode: app.Read, Version: frameworkVersion()})
	if err != nil {
		return nil, nil, err
	}
	return a.Lanes(), a.Close, nil
}

func statuses(cmd *cobra.Command, m *lanes.Manager, o lanes.StatusOptions) ([]*lanes.LaneStatus, error) {
	if m.Store == nil {
		return []*lanes.LaneStatus{}, nil
	}
	out, err := m.Status(cmd.Context(), o)
	if out == nil {
		out = []*lanes.LaneStatus{}
	}
	return out, err
}

// dashboard is aw with no arguments: what needs you, what is running, what is parked, and what can
// be cleaned up. It reads local state only (R81).
func dashboard(cmd *cobra.Command, asJSON bool) error {
	stdout := ui.NewOut(cmd.OutOrStdout())
	cwd, _ := os.Getwd()
	if _, err := workspace.Find(cwd); err != nil {
		var nf *workspace.NotFoundError
		if errors.As(err, &nf) && !asJSON {
			stdout.Println("Not inside an Agent Workspace. Create one with aw init, or cd into one.")
			stdout.Println()
			return cmd.Help()
		}
		return err
	}
	m, done, err := openForRead()
	if err != nil {
		return err
	}
	defer done()
	all, err := statuses(cmd, m, lanes.StatusOptions{})
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	pairs, err := pairSessions(m)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(out, dashboardJSON{Lanes: all, PairSessions: pairs})
	}
	width := ui.Width(os.Stdout)
	printSections(ui.NewOut(out), all, width, false)
	printPairs(ui.NewOut(out), m.WS.Owner, pairs, width)
	return nil
}

// pairSessions are the live pair sessions, or none before setup.
func pairSessions(m *lanes.Manager) ([]state.Session, error) {
	if m.Store == nil {
		return []state.Session{}, nil
	}
	out, err := sessions.LivePairs(m.Store.DB(), m.Cfg.User.PairByDefault())
	if out == nil {
		out = []state.Session{}
	}
	return out, err
}

// ownerBranch is the owner checkout's branch, read directly, or "".
func ownerBranch(owner string) string {
	data, err := os.ReadFile(filepath.Join(owner, ".git", "HEAD"))
	if err != nil {
		return ""
	}
	branch, _ := strings.CutPrefix(strings.TrimSpace(string(data)), "ref: refs/heads/")
	if branch == strings.TrimSpace(string(data)) {
		return "" // a detached HEAD has no name to show
	}
	return branch
}

func printPairs(out *ui.Out, owner string, pairs []state.Session, width int) {
	if len(pairs) == 0 {
		return
	}
	out.Println(ui.Fit("PAIR SESSIONS (in the owner checkout)", width))
	for _, s := range pairs {
		purpose := s.Purpose
		if purpose == "" { // no prompt seen yet: the branch says what it is working on (ux.md)
			purpose = ownerBranch(owner)
		}
		out.Println(ui.Fit(fmt.Sprintf("  %-16s started %-10s %s", ui.Clean(s.Harness), ago(s.Started), quoted(purpose)), width))
	}
}

func printSections(out *ui.Out, all []*lanes.LaneStatus, width int, detail bool) {
	line := func(s string) { out.Println(ui.Fit(s, width)) }
	section := func(title, which string) {
		var these []*lanes.LaneStatus
		for _, ls := range all {
			if ls.Section == which {
				these = append(these, ls)
			}
		}
		line(title)
		if len(these) == 0 {
			line("  (none)")
			return
		}
		// The same problem in several lanes is reported once (plans/dogfood-0.3.md 7.4).
		byProblem := map[string][]string{}
		for _, ls := range these {
			if ls.Problem != "" {
				byProblem[ls.Problem] = append(byProblem[ls.Problem], ui.Clean(ls.Name))
			}
		}
		shown := map[string]bool{}
		for _, ls := range these {
			if names := byProblem[ls.Problem]; len(names) > 1 && !shown[ls.Problem] {
				shown[ls.Problem] = true
				line(fmt.Sprintf("  %-16s %s", fmt.Sprintf("%d lanes", len(names)), ui.Clean(ls.Problem)))
				line(fmt.Sprintf("  %-16s %s", "", strings.Join(names, ", ")))
			}
		}
		for _, ls := range these {
			if shown[ls.Problem] {
				continue
			}
			why := ls.Why
			if ls.Section == lanes.Parked {
				why = "parked " + ago(ls.Since)
			}
			summary := repoSummary(ls)
			if last := lastActivity(ls); last != "" && ls.Section == lanes.NeedsYou {
				summary = strings.TrimPrefix(summary+"  last "+last, "  ")
			}
			line(fmt.Sprintf("  %-16s %-20s %-30s %s", ui.Clean(ls.Name), why, summary, quoted(ls.Purpose)))
			if !detail {
				continue
			}
			if h := ls.Handoff; h != nil && !h.Invalid {
				limit := 0 // no known width: in full
				if width > 0 {
					limit = max(20, width-30)
				}
				note := "handoff: " + quoted(ui.Brief(h.Summary, limit))
				if h.Stale {
					note += " (stale: the work changed since)"
				}
				line("  " + strings.Repeat(" ", 17) + note)
			}
			for _, n := range ls.Notes {
				line(fmt.Sprintf("  %17snote %d: %s", "", n.ID, ui.Clean(n.Text)))
			}
			var untouched []string
			for _, r := range ls.Repos {
				if r.Error != "" {
					line(fmt.Sprintf("  %17s%s: %s", "", r.Project, r.Error))
					continue
				}
				for _, o := range r.Others {
					line(fmt.Sprintf("  %17s%s (%s) %s: %s%s", "", r.Project, ui.Clean(o.Branch), short(o.Head), pushText(o.Push, o.Published), o.Remote.Text()))
				}
				if r.Dirty == 0 && r.Ahead == 0 && r.Remote == nil {
					if len(r.Others) > 0 {
						continue
					}
					untouched = append(untouched, r.Project) // where the lane started holds none of its work
					continue
				}
				line(fmt.Sprintf("  %17s%s %s: %s%s", "", r.Project, short(r.Head), pushText(r.Push, r.Published), r.Remote.Text()))
			}
			if len(untouched) > 0 {
				line(fmt.Sprintf("  %17sno changes: %s", "", strings.Join(untouched, ", ")))
			}
		}
	}
	section("NEEDS YOU", lanes.NeedsYou)
	section("RUNNING", lanes.Running)
	section("PARKED", lanes.Parked)
	var cleanable []string
	pool := 0
	for _, ls := range all {
		switch ls.Section {
		case lanes.Cleanable:
			cleanable = append(cleanable, ui.Clean(ls.Name))
		case lanes.Pool:
			pool++
		}
	}
	line("CLEANABLE")
	switch n := len(cleanable); {
	case n == 0:
		line("  (none)")
	case detail:
		line(fmt.Sprintf("  %d lane%s proven merged → aw sweep: %s", n, ui.Plural(n), strings.Join(cleanable, ", ")))
	default:
		line(fmt.Sprintf("  %d lane%s proven merged → aw sweep", n, ui.Plural(n)))
	}
	if pool > 0 {
		line(fmt.Sprintf("WARM POOL: %d lane%s ready to claim", pool, ui.Plural(pool)))
	}
}

func pushText(push, published string) string {
	if published != "" && push == "pushed" {
		return "pushed as " + ui.Clean(published)
	}
	return push
}

func repoSummary(ls *lanes.LaneStatus) string {
	var parts []string
	for _, r := range ls.Repos {
		switch {
		case r.Error != "":
			parts = append(parts, r.Project+": unreadable")
		case r.Dirty > 0 || r.Ahead > 0:
			var bits []string
			if r.Dirty > 0 {
				bits = append(bits, fmt.Sprintf("%d dirty", r.Dirty))
			}
			if r.Ahead > 0 {
				bits = append(bits, fmt.Sprintf("%d ahead", r.Ahead))
			}
			parts = append(parts, r.Project+": "+strings.Join(bits, ", "))
		}
		for _, o := range r.Others {
			if o.Ahead > 0 {
				parts = append(parts, fmt.Sprintf("%s (%s): %d ahead", r.Project, ui.Clean(o.Branch), o.Ahead))
			}
		}
	}
	return strings.Join(parts, "; ")
}

// lastActivity is when the lane's sessions were last seen, in local time: 14:02 today, or the date.
func lastActivity(ls *lanes.LaneStatus) string {
	var last time.Time
	for _, s := range ls.Sessions {
		if t, err := time.Parse(time.RFC3339Nano, s.LastActivity); err == nil && t.After(last) {
			last = t
		}
	}
	if last.IsZero() {
		return ""
	}
	last = last.Local()
	if y, m, d := time.Now().Date(); last.Year() == y && last.Month() == m && last.Day() == d {
		return last.Format("15:04")
	}
	return last.Format("Jan 2")
}

func quoted(s string) string {
	if s == "" {
		return ""
	}
	return fmt.Sprintf("%q", ui.Clean(s))
}

func short(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}

func ago(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

func newLanesCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "lanes",
		Short: "List the lanes: number, name, state, purpose and where each one is",
		Long: `List the lanes. A lane is created by aw new or aw attach, and is named from the purpose you give
(aw attach "fix checkout tax rounding" gives checkout-tax). Commands that take a lane accept its name
or its number. aw recap shows each lane in full. It writes nothing.`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			m, done, err := openForRead()
			if err != nil {
				return err
			}
			defer done()
			var all []state.Lane
			if m.Store != nil {
				if all, err = state.Lanes(m.Store.DB()); err != nil {
					return err
				}
			}
			out := ui.NewOut(cmd.OutOrStdout())
			type row struct {
				Number  int    `json:"number"`
				Dir     string `json:"dir"`
				Name    string `json:"name"`
				State   string `json:"state"`
				Purpose string `json:"purpose"`
				Root    string `json:"root"`
				// Projects are the ones checked out in the lane (lazy worktrees).
				Projects []string `json:"projects"`
			}
			rows := []row{}
			var recs []state.Session
			if len(all) > 0 {
				if recs, err = state.Sessions(m.Store.DB()); err != nil {
					return err
				}
			}
			for _, l := range all {
				if l.State == state.LanePool {
					continue
				}
				st := l.State
				if st == state.LaneClaimed {
					st = lanes.QuickState(m.Store.DB(), l, recs)
				}
				projects := []string{}
				if repos, err := state.LaneRepos(m.Store.DB(), l.Number); err == nil {
					for _, r := range repos {
						if r.Project != "" {
							projects = append(projects, r.Project)
						}
					}
				}
				rows = append(rows, row{l.Number, lanes.Dir(l.Number, m.Cfg.Lanes.Max), l.Name, st, l.Purpose, m.Root(l.Number), projects})
			}
			if asJSON {
				// lanesJSON is what aw lanes --json prints.
				type lanesJSON struct {
					Lanes []row `json:"lanes"`
				}
				return writeJSON(out, lanesJSON{Lanes: rows})
			}
			if len(rows) == 0 {
				out.Println(`No lanes. aw new "<purpose>" starts one with a harness, and aw attach "<purpose>" claims one for this session.`)
				return nil
			}
			// One row a lane, cut to the terminal's width: the purpose gives way, and the lane's
			// root is its number under .worktrees (aw lanes --json has the full path).
			// With lazy worktrees, which projects each lane has checked out; the purpose still gives way.
			showProjects := lanesMayLackProjects(m.Cfg)
			head := []string{"LANE", "NAME", "STATE", "PURPOSE"}
			if showProjects {
				head = []string{"LANE", "NAME", "STATE", "PROJECTS", "PURPOSE"}
			}
			table := [][]string{head}
			for _, r := range rows {
				line := []string{r.Dir, r.Name, r.State, quoted(r.Purpose)}
				if showProjects {
					line = []string{r.Dir, r.Name, r.State, strings.Join(r.Projects, ","), quoted(r.Purpose)}
				}
				table = append(table, line)
			}
			ui.NewOut(out).Table(table, len(head)-1)
			// What to do next is for the human in the owner checkout: an agent does not start
			// sessions, and in a lane the work is already here.
			if ids, _ := sessions.IssuedBy(os.Getenv); len(ids) == 0 && m.CallerLane() == 0 && m.Store != nil {
				if err := continueHint(out, m, all); err != nil {
					return err
				}
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the lanes as JSON")
	return cmd
}

// lanesMayLackProjects reports whether lanes in this workspace may lack some of its projects: lazy worktrees, and
// more than one project with lanes of its own.
func lanesMayLackProjects(c *config.Config) bool {
	if c == nil || c.Lanes.Setup == "eager" {
		return false
	}
	n := 0
	for _, p := range c.Projects {
		if p.Directory != "." && p.Lanes != "shared" {
			n++
		}
	}
	return n > 1
}

func newRecapCmd() *cobra.Command {
	var asJSON, remote, all bool
	cmd := &cobra.Command{
		Use:   "recap [lane] [--remote]",
		Short: "Every lane in full: what needs you, what runs, each handoff (aw lanes is the short list)",
		Long: `Show every lane in full: what needs you, what is running, what is parked and what can be cleaned
up, with each lane's handoff and each repository's head and push state. In a lane it shows that
lane only, unless --all; a lane's name or number shows that one. It reads local state only; --remote
also asks the forge for each change's state, within a deadline. It writes nothing.`,
		Args: cobra.MaximumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			m, done, err := openForRead()
			if err != nil {
				return err
			}
			defer done()
			o := lanes.StatusOptions{Remote: remote}
			switch {
			case len(args) == 1:
				l, err := m.Resolve(args[0])
				if err != nil {
					return err
				}
				o.Only = l.Number
			case !all:
				o.Only = m.CallerLane()
			}
			ss, err := statuses(cmd, m, o)
			if err != nil {
				return err
			}
			var pairs []state.Session
			if o.Only == 0 { // a lane's own recap is about that lane
				if pairs, err = pairSessions(m); err != nil {
					return err
				}
			}
			out := ui.NewOut(cmd.OutOrStdout())
			if asJSON {
				data, err := json.Marshal(map[string]any{"lanes": ss, "pair_sessions": pairs, "efforts": efforts(m.WS, ss)})
				if err != nil {
					return err
				}
				_, err = out.Println(string(data))
				return err
			}
			printSections(out, ss, ui.Width(os.Stdout), true)
			printPairs(out, m.WS.Owner, pairs, ui.Width(os.Stdout))
			return nil
		}),
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the status as one line of JSON")
	cmd.Flags().BoolVar(&remote, "remote", false, "also show each change's state on the forge")
	cmd.Flags().BoolVar(&all, "all", false, "in a lane, show every lane, not only this one")
	return cmd
}

// effort is one plan's work across lanes: a plan several lanes hand off to is one line of attention.
type effort struct {
	Identity  string `json:"identity"`
	Lanes     []int  `json:"lanes"`
	State     string `json:"state"`
	NextStep  string `json:"next_step"`
	Attention string `json:"attention"`
}

// efforts groups the lanes' handoffs by the plan they name. A plan's own state says whether it is
// finished: merging its lanes does not (R82).
func efforts(ws *workspace.Workspace, ss []*lanes.LaneStatus) []effort {
	byPlan := map[string]*effort{}
	var order []string
	for _, s := range ss {
		if s.Handoff == nil || s.Handoff.Plan == "" {
			continue
		}
		id := "plan:" + s.Handoff.Plan
		e, seen := byPlan[id]
		if !seen {
			e = &effort{Identity: id}
			byPlan[id] = e
			order = append(order, id)
			for _, dir := range []string{ws.Owner, filepath.Join(ws.Owner, ".worktrees", s.Dir)} {
				if p, err := plans.Parse(filepath.Join(dir, filepath.FromSlash(s.Handoff.Plan))); err == nil {
					e.State, e.NextStep = p.Fields["State"], p.Fields["Next step"]
					break
				}
			}
			switch {
			case strings.HasPrefix(strings.ToLower(e.NextStep), "the owner"):
				e.Attention = "Your action"
			case e.State == "FULLY VERIFIED":
				e.Attention = "Done"
			default:
				e.Attention = "Verify"
			}
		}
		e.Lanes = append(e.Lanes, s.Number)
	}
	out := make([]effort, 0, len(order))
	for _, id := range order {
		out = append(out, *byPlan[id])
	}
	return out
}

// continueHint ends aw lanes with how to continue a lane that no session is running in: aw resume
// for a lane whose last session can be reopened, and aw open for any of them.
func continueHint(out *ui.Out, m *lanes.Manager, all []state.Lane) error {
	recs, err := state.Sessions(m.Store.DB())
	if err != nil {
		return err
	}
	running, last := map[int]bool{}, map[int]bool{}
	for _, s := range recs {
		if s.Pair || s.Lane == 0 {
			continue
		}
		for _, l := range all {
			if l.Number == s.Lane && l.Generation == s.LaneGeneration {
				if sessions.Running(s) {
					running[l.Number] = true
				} else {
					last[l.Number] = true
				}
			}
		}
	}
	var idle, resumable []string
	for _, l := range all {
		if l.State == state.LanePool || running[l.Number] {
			continue
		}
		idle = append(idle, l.Name)
		if last[l.Number] {
			resumable = append(resumable, ui.Clean(l.Name))
		}
	}
	if len(idle) == 0 {
		return nil
	}
	out.Println("\nContinue a lane:")
	if len(resumable) > 0 {
		out.Printf("   aw resume <lane>   reopen its last session where it stopped (%s)\n", strings.Join(resumable, ", "))
	}
	out.Println("   aw open <lane>     start a fresh session that begins with the lane's latest handoff")
	// And how to clear lanes nobody works in, which is what frees room for new ones.
	var parked, ready []string
	for _, l := range all {
		switch {
		case running[l.Number]:
		case l.State == state.LaneParked:
			parked = append(parked, ui.Clean(l.Name))
		case l.State == state.LaneClaimed && state.HandedOff(m.Store.DB(), l.Number, l.Generation):
			ready = append(ready, ui.Clean(l.Name))
		}
	}
	out.Println("\nClear lanes:")
	out.Println("   aw sweep           see which lanes are proven merged; aw sweep --apply recycles them")
	if len(ready) > 0 {
		out.Printf("   review and merge   the lanes ready for review (%s), so that sweep can recycle them\n", strings.Join(ready, ", "))
	}
	if len(parked) > 0 {
		out.Printf("   aw discard <lane>  abandon parked work you no longer need (%s); its branches are archived\n", strings.Join(parked, ", "))
	} else {
		out.Println("   aw discard <lane>  abandon a lane's work; its branches are archived first")
	}
	return nil
}

// dashboardJSON is what aw --json prints.
type dashboardJSON struct {
	Lanes        []*lanes.LaneStatus `json:"lanes"`
	PairSessions []state.Session     `json:"pair_sessions"`
}
