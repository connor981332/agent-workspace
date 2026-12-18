package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// laneArg resolves the lane a command names, or the lane it runs in.
func laneArg(m *lanes.Manager, args []string) (state.Lane, error) {
	if len(args) == 1 {
		return m.Resolve(args[0])
	}
	n := m.CallerLane()
	if n == 0 {
		return state.Lane{}, errors.New("this runs in the owner checkout, not in a lane → name the lane, or run it from the lane root")
	}
	return state.LaneByNumber(m.Store.DB(), n)
}

func newSweepCmd() *cobra.Command {
	var apply, asJSON, pushed, refresh bool
	var cleanIgnored, check, project string
	var paths []string
	var retry int
	cmd := &cobra.Command{
		Use:   "sweep [lane…]",
		Short: "Show which lanes are proven merged, and with --apply recycle them",
		Long: `Show, for every lane, whether it is kept, recycled or destroyed, and why.

A lane is recycled only when every repository in it is clean and proven merged: its head is in the
base branch, or its commits are patch-equivalent to the base's, or (with forge support) the forge
reports exactly that head merged. A gone remote branch, a handoff or a quiet session proves
nothing. Recycled lanes return to the warm pool; lanes beyond [lanes] pool, or older than
[lanes] retention in it, are removed. Without --apply nothing is changed. Naming lanes limits the
report, and --apply, to them.

A kept lane says what keeps it: held (a session holds it, every one of which is named, or it is
parked or has open notes), unmerged (uncommitted work, or work not proven merged), stuck (an
earlier cleanup failed part way) or protected (something about it cannot be read). --json keeps
the action "keep" and gives this as "kept".

A lane whose work is not merged yet but is safe on the forge is reported as reclaim: every
repository is clean, and each one is proven merged or the forge reports an open change whose head
is exactly the repository's head. Plain --apply leaves it alone; --pushed --apply archives its
branches under refs/aw/archive/<name>/<time>, as aw discard does, then removes it.`,
		Args: cobra.ArbitraryArgs,
		RunE: run(func(cmd *cobra.Command, args []string) error {
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			m := w.Lanes()
			if cleanIgnored != "" || check != "" || project != "" || len(paths) > 0 {
				if cleanIgnored == "" || len(args) > 0 || pushed || retry > 0 || refresh {
					return &usageError{fmt.Errorf("--clean-ignored requires one named lane and cannot be combined with ordinary sweep flags")}
				}
				if apply != (check != "") {
					return &usageError{fmt.Errorf("preview without --apply; apply the exact preview with --apply --check <id>")}
				}
				if apply && (project != "" || len(paths) > 0) {
					return &usageError{fmt.Errorf("the manifest already selects paths; apply without --project or --path")}
				}
				return cleanIgnoredCommand(cmd, w, cleanIgnored, check, project, paths, apply, asJSON)
			}
			if retry > 0 {
				apply = true
			}
			var only []int
			for _, ref := range args {
				l, err := m.Resolve(ref)
				if err != nil {
					return err
				}
				only = append(only, l.Number)
			}
			// What --apply does, lane by lane, and a check or step that is slow, go to stderr as
			// they happen, as aw discard's do: a long sweep never looks like a hang (#125).
			app.ReportProgress(m, ui.NewOut(cmd.ErrOrStderr()), "aw: ")
			rep, err := m.Sweep(cmd.Context(), lanes.SweepOptions{Apply: apply, Refresh: refresh, Caller: m.CallerLane(), Retry: retry, Only: only, Pushed: pushed, SkipArchivePruning: housekeepingHere("sweep", os.Args[2:])})
			if err != nil {
				return err
			}
			out := ui.NewOut(cmd.OutOrStdout())
			if asJSON {
				if rep.Lanes == nil {
					rep.Lanes = []*lanes.Decision{}
				}
				if err := writeJSON(out, rep); err != nil {
					return err
				}
			} else {
				if len(rep.Lanes) == 0 {
					out.Println("No lanes.")
				}
				// One row a lane; on a narrow terminal the reason gives way (aw sweep <lane> and
				// --json have it whole), and anywhere else it is printed in full.
				o := ui.NewOut(out)
				table := [][]string{}
				for _, d := range rep.Lanes {
					name := d.Name
					if name == "" {
						name = "(pool)"
					}
					reason := d.Reason
					if d.Result != "" {
						reason += " [" + d.Result + "]"
					}
					action := d.Action
					if d.Action == lanes.ActionKeep && d.Kept != "" {
						action = d.Kept // held, unmerged, stuck or protected: what keeps it, at a glance
					}
					table = append(table, []string{d.Dir, name, action, reason})
				}
				if len(rep.Lanes) == 1 {
					o = ui.Plain(out) // one lane asked for by name: its reason, whole
				}
				o.Table(table, 3)
				for _, d := range rep.Lanes {
					if d.Error != "" {
						o.Error("%s: %s", d.Dir, ui.CleanLines(d.Error, "    "))
					}
				}
				for _, list := range []struct{ action, title string }{
					{lanes.ActionKeep, "To recycle a kept lane:"},
					{lanes.ActionReclaim, "To reclaim a lane whose work is in review:"},
				} {
					var next []*lanes.Decision
					for _, d := range rep.Lanes {
						if d.Action == list.action && len(d.Next) > 0 && d.Result == "" {
							next = append(next, d)
						}
					}
					if len(next) > 0 {
						out.Println("\n" + list.title)
						for _, d := range next {
							out.Printf("%s %s\n", d.Dir, ui.Clean(d.Name))
							for _, step := range d.Next {
								out.Printf("   %s\n", ui.Clean(step))
							}
						}
					}
				}
				// What waits on the person comes last, so it is what they read first when it ends.
				var needs []string
				for _, d := range rep.Lanes {
					if d.Result != "" {
						continue
					}
					for _, a := range d.Actions {
						if a.Authority != lanes.AuthHuman && a.Authority != lanes.AuthReview {
							continue
						}
						step := a.Command
						if step == "" {
							step = "your decision: it protects " + a.Protects
						}
						needs = append(needs, fmt.Sprintf("%s: %s", a.Target, step))
					}
				}
				if len(needs) > 0 {
					out.Println("\nNeeds you (or a reviewed change):")
					for _, n := range slices.Compact(needs) {
						out.Printf("   %s\n", ui.Clean(n))
					}
				}
				if rep.ArchivePruningSkipped {
					out.Println("Tip archives retained: housekeeping does not cover permanent archive pruning.")
				}
				if n := len(rep.PrunedArchives); n > 0 {
					out.Printf("Removed %d archived tip%s older than [lanes] archive_retention.\n", n, ui.Plural(n))
				}
				for _, f := range rep.FetchProblems {
					out.Printf("Not refreshed: %s; that base's proof is as old as before.\n", ui.Clean(f))
				}
				if len(rep.UnrecognizedForges) > 0 {
					out.Printf("\nforge = \"auto\" recognizes no forge at %s, so a squash-merged lane there cannot be proven merged → set [workspace] forge = \"gitlab\" or \"github\" in workspace.toml\n", ui.Clean(strings.Join(rep.UnrecognizedForges, ", ")))
				}
				for _, id := range rep.Closed {
					out.Printf("Closed unfinished cleanup %d: its lane no longer exists and no repository has a worktree for it. Its branches and archived tips are untouched (aw archives lists the tips).\n", id)
				}
				for _, id := range rep.ClosedFileArchives {
					out.Printf("Closed unfinished ignored-file cleanup %d: the lane generation it cleaned is gone. Its archive is retained (aw archives --files).\n", id)
				}
				for _, e := range rep.Open {
					detail := ui.Clean(journalSummary(e.Detail))
					if slices.Contains(rep.Stale, e.ID) && e.Kind == state.KindCleanIgnored {
						out.Printf("Unfinished: %s of lane %02d failed (%s); the lane generation it cleaned is gone. Next: aw sweep --apply closes it; aw archives --files keeps its archive\n", e.Kind, e.Lane, detail)
						continue
					}
					if slices.Contains(rep.Stale, e.ID) {
						out.Printf("Unfinished: %s of lane %02d failed (%s); the lane no longer exists → aw sweep --apply closes it\n", e.Kind, e.Lane, detail)
						continue
					}
					out.Printf("Unfinished: %s of lane %02d failed (%s) → fix the cause, then %s\n", e.Kind, e.Lane, detail, e.Next)
				}
				if !apply {
					n, r := 0, 0
					for _, d := range rep.Lanes {
						switch d.Action {
						case lanes.ActionRecycle, lanes.ActionDestroy:
							n++
						case lanes.ActionReclaim:
							r++
						}
					}
					switch {
					case pushed && n+r > 0:
						out.Printf("Nothing was changed. If this looks right, run aw sweep --pushed --apply to recycle or remove %d lane(s).\n", n+r)
					case n > 0:
						out.Printf("Nothing was changed. If this looks right, run aw sweep --apply to recycle or remove %d lane(s).\n", n)
					}
				}
			}
			for _, d := range rep.Lanes {
				if d.Result == "failed" {
					return &silentError{fmt.Errorf("some lanes could not be cleaned up")}
				}
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&cleanIgnored, "clean-ignored", "", "preview undeclared ignored blockers in one named lane")
	cmd.Flags().StringVar(&check, "check", "", "apply this preview manifest, with --clean-ignored and --apply")
	cmd.Flags().StringVar(&project, "project", "", "select one recorded project for ignored cleanup")
	cmd.Flags().StringArrayVar(&paths, "path", nil, "select a literal ignored blocker; repeat for several")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "fetch the lanes' bases and ask the forge, recording its answers; a report alone stays offline")
	cmd.Flags().BoolVar(&apply, "apply", false, "recycle and remove the lanes the preview lists")
	cmd.Flags().IntVar(&retry, "retry", 0, "retry the cleanup that failed with this journal id")
	cmd.Flags().BoolVar(&pushed, "pushed", false, "also remove the lanes whose work is in an open merge request at exactly their head, archiving their branches first")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the decisions as JSON")
	return cmd
}

func newDiscardCmd() *cobra.Command {
	var yes, asJSON, orphans, force bool
	cmd := &cobra.Command{
		Use:   "discard <lane> | --orphans",
		Short: "Abandon a lane's unmerged work: archive its branches, then remove it",
		Long: `Abandon a lane's unmerged work. Every branch of the lane is archived under
refs/aw/archive/<name>/<time> first, so nothing committed is lost; then the lane is removed. A lane
with uncommitted work is refused, unless --force says to lose that work: the branches are still
archived, and only the uncommitted changes are gone. It asks for confirmation on a terminal;
elsewhere it needs --yes.

With --orphans, clean up what no lane records: branches with the lane prefix and worktrees under
.worktrees that an interrupted lane left, in any project. aw doctor lists them. Each branch is
archived the same way, and a worktree with uncommitted files is left alone.`,
		RunE: run(func(cmd *cobra.Command, args []string) error {
			stdout := ui.NewOut(cmd.OutOrStdout())
			stderr := ui.NewOut(cmd.ErrOrStderr())
			if orphans != (len(args) == 0) {
				return &usageError{errors.New("name one lane, or pass --orphans")}
			}
			if orphans && force {
				return &usageError{errors.New("--force is for one lane; aw discard --orphans always leaves a worktree with uncommitted files alone")}
			}
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			m := w.Lanes()
			if orphans {
				return discardOrphans(cmd, m, yes, asJSON)
			}
			l, err := m.Resolve(args[0])
			if err != nil {
				return err
			}
			if why := unguardedAgent(); why != "" && m.CallerLane() != l.Number {
				// Nothing asked the human about this call, so what they decide is not decided.
				var self sessions.Issued
				if ids, err := sessions.IssuedBy(os.Getenv); err == nil && len(ids) == 1 {
					self = ids[0]
				}
				if s, held := sessions.HeldByAnother(w.Store.DB(), l.Name, self.Harness, self.ID); held {
					return problem.Errorf("a running session (%s) holds lane %s, and discarding it would take that work away, which is the human's decision; this looks like an agent session (%s)", ui.Clean(s.Harness), l.Name, why).WithFix("let that session finish, or ask the human")
				}
			}
			if !yes {
				// Say what would go, so the next call can decide: the lane's own commits are archived,
				// and those no remote has exist nowhere else afterwards.
				printDiscardPreview(cmd, m, l, force)
				if !ui.Interactive(os.Stdin) {
					return fmt.Errorf("aw discard removes lane %s; confirm with --yes", l.Name)
				}
				lose := ""
				if force {
					lose = " Its uncommitted changes are lost."
				}
				if !ui.Confirm(os.Stdin, stderr, fmt.Sprintf("Discard lane %s (%q)? Its branches are archived first.%s", l.Name, l.Purpose, lose)) {
					return errors.New("not discarded")
				}
			}
			app.ReportProgress(m, ui.NewOut(cmd.ErrOrStderr()), "aw: "+l.Name+": ")
			archived, err := m.Discard(cmd.Context(), l, time.Now(), force, func() error {
				return w.Broker().ReleaseLane(cmd.Context(), l.Number)
			})
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), discardJSON{Lane: l.Name, Archived: archived})
			}
			stdout.Printf("Discarded lane %s. Archived:\n", l.Name)
			for _, a := range archived {
				stdout.Printf("  %s\n", a)
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&orphans, "orphans", false, "clean up the branches and worktrees no lane records")
	cmd.Flags().BoolVar(&force, "force", false, "remove the lane even with uncommitted work, which is lost; its branches are still archived")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print what was archived as JSON")
	return cmd
}

// printDiscardPreview lists, on stderr, each repository of a lane with work of its own: how many
// commits it has, whether they are pushed, and uncommitted changes, which stop the discard unless
// force says to lose them.
func printDiscardPreview(cmd *cobra.Command, m *lanes.Manager, l state.Lane, force bool) {
	ss, err := m.Status(cmd.Context(), lanes.StatusOptions{Only: l.Number})
	if err != nil || len(ss) == 0 {
		return
	}
	errOut := ui.NewOut(cmd.ErrOrStderr())
	any := false
	heading := func() {
		if !any {
			errOut.Printf("Lane %s has work of its own; its branches would be archived under refs/aw/archive/%s/<time>:\n", l.Name, l.Name)
			any = true
		}
	}
	for _, r := range ss[0].Repos {
		for _, o := range r.Others {
			if o.Ahead > 0 {
				heading()
				errOut.Printf("  %s (%s): %d commit%s, %s\n", ui.Clean(r.Project), ui.Clean(o.Branch), o.Ahead, ui.Plural(o.Ahead), o.Push)
			}
		}
		if r.Ahead == 0 && r.Dirty == 0 {
			continue
		}
		heading()
		line := fmt.Sprintf("  %s: %d commit%s, %s", ui.Clean(r.Project), r.Ahead, ui.Plural(r.Ahead), r.Push)
		if r.Dirty > 0 {
			if force {
				line += fmt.Sprintf(", %d uncommitted (lost with --force)", r.Dirty)
			} else {
				line += fmt.Sprintf(", %d uncommitted (discard refuses until they are committed or removed, or --force loses them)", r.Dirty)
			}
		}
		errOut.Println(line)
	}
	if !any {
		errOut.Printf("Lane %s has no commits or changes of its own.\n", l.Name)
	}
}

func discardOrphans(cmd *cobra.Command, m *lanes.Manager, yes, asJSON bool) error {
	stderr := ui.NewOut(cmd.ErrOrStderr())
	if !yes {
		if !ui.Interactive(os.Stdin) {
			return errors.New("aw discard --orphans removes leftover branches and worktrees; confirm with --yes")
		}
		if !ui.Confirm(os.Stdin, stderr, "Remove the branches and worktrees no lane records? Branches are archived first.") {
			return errors.New("nothing was removed")
		}
	}
	done, err := m.DiscardOrphans(cmd.Context(), time.Now())
	if err != nil {
		return err
	}
	out := ui.NewOut(cmd.OutOrStdout())
	if asJSON {
		if done == nil {
			done = []lanes.DiscardedOrphan{}
		}
		return writeJSON(out, discardOrphansJSON{Orphans: done})
	}
	if len(done) == 0 {
		out.Println("No leftovers: every lane branch and worktree belongs to a lane.")
	}
	for _, o := range done {
		what := o.Branch
		if what == "" {
			what = o.Worktree
		}
		if o.Skipped != "" {
			stderr.Printf("aw: left %s in %s: %s\n", ui.Clean(what), o.Label, ui.CleanLines(o.Skipped, "    "))
			continue
		}
		out.Printf("Removed %s from %s. %s\n", ui.Clean(what), o.Label, o.Archive)
	}
	return nil
}

func newParkCmd(unpark bool) *cobra.Command {
	use, short := "park [lane]", "Shelve a lane: it is protected from cleanup until unparked"
	if unpark {
		use, short = "unpark [lane]", "Return a parked lane to work"
	}
	var asJSON bool
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.MaximumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			stdout := ui.NewOut(cmd.OutOrStdout())
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			m := w.Lanes()
			l, err := laneArg(m, args)
			if err != nil {
				return err
			}
			if unpark {
				l, err = m.Unpark(cmd.Context(), l)
			} else {
				var held broker.Holdings
				if l, held, err = m.Park(cmd.Context(), l); err == nil {
					// Exactly what the lane held when it was parked; a later holder of the slot keeps its own.
					if err = w.Broker().ReleaseHoldings(cmd.Context(), held); err != nil {
						err = problem.Errorf("lane %s is parked, but its seats could not be given back (%v)", l.Name, err).WithFix("run aw park again")
					}
				}
			}
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), l)
			}
			if l.State == state.LaneParked {
				stdout.Printf("Lane %s is parked.\n", l.Name)
			} else {
				stdout.Printf("Lane %s is unparked.\n", l.Name)
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the lane as JSON")
	return cmd
}

// warnOpenNotes says, at a handoff, what the lane's agent wrote down and has not done.
func warnOpenNotes(cmd *cobra.Command, w *app.App, l state.Lane) {
	stderr := ui.NewOut(cmd.ErrOrStderr())
	notes, err := state.OpenNotes(w.Store.DB(), l.Number, l.Generation)
	if err != nil || len(notes) == 0 {
		return
	}
	stderr.Printf("aw: warning: lane %s has %d open note%s → do them, or mark them done with aw note --done <n>:\n", l.Name, len(notes), ui.Plural(len(notes)))
	for _, n := range notes {
		stderr.Printf("  %d. %s\n", n.ID, ui.Clean(n.Text))
	}
}

func newFinishCmd() *cobra.Command {
	var o lanes.FinishOptions
	var asJSON bool
	cmd := &cobra.Command{
		Use:   `finish --summary "…" [--plan <path>] [lane]`,
		Short: "Hand this lane off for review: record its exact heads and a handoff note",
		Long: `Hand the lane off for review. It records the exact head of every repository and the handoff
note (the summary, and the plan if given), and releases the lane: this session no longer holds it,
and its seats and servers are given back. The lane is then ready for review, and stays protected
until its work is proven merged. A session that came to the lane from the owner checkout returns
there; one that started in the lane may go on working in it, and the lane then shows that it
changed since its handoff. It refuses, listing every problem, when a repository has uncommitted
work, is on a branch that is not the lane's, or changes while it runs.`,
		Args: cobra.MaximumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			stderr := ui.NewOut(cmd.ErrOrStderr())
			stdout := ui.NewOut(cmd.OutOrStdout())
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			m := w.Lanes()
			l, err := laneArg(m, args)
			if err != nil {
				return err
			}
			if o.Who, err = sessions.Identify(os.Getenv, "", ""); err != nil {
				return err
			}
			f, err := m.Finish(cmd.Context(), l, o)
			if err != nil {
				return err
			}
			// After the handoff is on record: a failure here loses nothing, and running aw finish again
			// retries it.
			if err := w.Broker().ReleaseHoldings(cmd.Context(), f.Holdings); err != nil {
				return fmt.Errorf("the handoff is written, but this lane's seats could not be released (%v) → run aw finish again", err)
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), f)
			}
			if f.Already {
				stdout.Printf("Lane %s was already handed off at these heads.\n", f.Lane.Name)
				return nil
			}
			if f.Incomplete {
				stderr.Printf("aw: warning: lane %s's setup had not completed; its work is handed off as committed → to work in it again, run aw setup %s\n", ui.Clean(f.Lane.Name), ui.Clean(f.Lane.Name))
			}
			stdout.Printf("Lane %s is ready for review. It stays protected until its work is proven merged.\n", f.Lane.Name)
			if f.Released {
				stdout.Println(releasedLine(w, o.Who))
			}
			warnOpenNotes(cmd, w, l)
			return nil
		}),
	}
	cmd.Flags().StringVar(&o.Summary, "summary", "", "what changed, and what the human should verify")
	cmd.Flags().StringVar(&o.Plan, "plan", "", "the plan the work followed, a file inside the lane")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the handoff as JSON")
	return cmd
}

// releasedLine says where a session is after it released its lane.
func releasedLine(w *app.App, who sessions.Identity) string {
	rec, err := state.SessionByHarnessID(w.Store.DB(), who.Harness, who.Session)
	if err == nil && rec.Home == state.HomeLane {
		return "This session no longer holds the lane. It started there, so it may still edit it; the lane will show that it changed since its handoff."
	}
	return fmt.Sprintf("This session no longer holds the lane, and is back in the owner checkout (%s): read-only there until it attaches again.", ui.Clean(w.WS.Owner))
}

func newDetachCmd() *cobra.Command {
	var asJSON bool
	var target string
	var lane int
	cmd := &cobra.Command{
		Use:   "detach [--session harness:id] [--lane N]",
		Short: "Release this session's lane without a handoff, and return to where it started",
		Long: `Release the lane this session holds: its seats and servers are given back, and sweep no longer
keeps the lane for it. The work stays in the lane. A session that came to the lane from the owner
checkout returns there; one that started in the lane stays in its scope, holding nothing.
aw finish does the same after writing a handoff, which is what a reviewer needs; aw detach is for
leaving without one. Attaching again for the same work takes the lane back.

With --session harness:id, release another session's hold when no recorded process proves it
alive. This is the supported recovery for an old placeholder without a PID. --lane N checks that
the named session belongs to that lane. Its work stays in the lane. A live session must detach
itself, or end first.`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, args []string) error {
			var who sessions.Identity
			var err error
			if target != "" {
				h, id, ok := strings.Cut(target, ":")
				if !ok || h == "" || id == "" {
					return &usageError{problem.New("--session needs <harness>:<session id>", "copy the harness and ID from aw sweep")}
				}
				who = sessions.Identity{Harness: h, Session: id}
			} else {
				if cmd.Flags().Changed("session") || cmd.Flags().Changed("lane") {
					return &usageError{problem.New("--lane needs --session <harness>:<session id>", "copy the session from aw sweep")}
				}
				who, err = sessions.Identify(os.Getenv, "", "")
				if err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("lane") && lane <= 0 {
				return &usageError{problem.New("--lane needs a positive lane number", "copy the number from aw sweep")}
			}
			w, err := app.Open(cmd.Context(), app.Options{Mode: app.Release, Version: frameworkVersion()})
			if err != nil {
				return err
			}
			defer w.Close()
			var d *lanes.Detached
			if target == "" {
				d, err = w.Lanes().Detach(cmd.Context(), who)
			} else {
				d, err = w.Lanes().DetachOther(cmd.Context(), who, lane)
			}
			if err != nil {
				return err
			}
			if d.Released && w.Broken == nil {
				if err := w.Broker().ReleaseHoldings(cmd.Context(), d.Holdings); err != nil {
					return fmt.Errorf("the lane is released, but its seats could not be given back (%v) → run aw detach again", err)
				}
			}
			if target != "" && d.Released {
				warning := problem.Errorf("released %s's unverified hold; its work stays in lane %02d", target, d.Lane.Number).WithFix("run aw sweep to check the lane")
				ui.NewOut(cmd.ErrOrStderr()).Printf("aw: warning: %s\n", ui.Clean(warning.Error()))
			}
			if w.Broken != nil && d.Released {
				warning := problem.New("the hold is released; resource cleanup is waiting for valid configuration", "repair workspace.toml, then run aw sweep")
				ui.NewOut(cmd.ErrOrStderr()).Printf("aw: warning: %s\n", warning)
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), d)
			}
			out := ui.NewOut(cmd.OutOrStdout())
			switch {
			case d.Released:
				out.Printf("Released lane %s; its work stays there.\n", ui.Clean(d.Lane.Name))
				if target == "" {
					out.Println(releasedLine(w, who))
				}
			case d.Home == state.HomePair:
				out.Println("This is a pair session, which holds no lane: nothing to release.")
			default:
				out.Println("This session holds no lane: nothing to release.")
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&target, "session", "", "release this recorded session's hold unless it is provably alive (<harness>:<id>)")
	cmd.Flags().IntVar(&lane, "lane", 0, "require the named session to belong to this lane number")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print what was released as JSON")
	return cmd
}

// laneHeld keeps shared seats while any other session still holds the lane. If state cannot be
// read, leave the seats for normal recovery instead of stopping another session's resources.
// journalSummary is the first line of a journal entry's detail, which can hold a hook's whole
// output: the report repeats every sweep, so it shows one line, and aw sweep --json has the rest.
func journalSummary(detail string) string {
	line, rest, _ := strings.Cut(strings.TrimSpace(detail), "\n")
	const max = 200
	if r := []rune(line); len(r) > max {
		line, rest = string(r[:max])+"…", "more"
	}
	if strings.TrimSpace(rest) != "" {
		line += "; aw sweep --json has the full detail"
	}
	return line
}

// discardJSON is what aw discard --json prints.
type discardJSON struct {
	Archived []string `json:"archived"`
	Lane     string   `json:"lane"`
}

// discardOrphansJSON is what aw discard --orphans --json prints.
type discardOrphansJSON struct {
	Orphans []lanes.DiscardedOrphan `json:"orphans"`
}
