package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/policy"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// delegatedHere reports whether a maintenance delegation covers this owner-only command, for a
// session in the owner checkout. Lanes never use one.
func delegatedHere(command string, args []string) bool {
	if !policy.Delegable(command, args) {
		return false
	}
	ws, _, err := loadConfig()
	if err != nil || ws.LaneRoot != "" {
		return false
	}
	dir, err := ws.StateDir()
	if err != nil {
		return false
	}
	s, err := state.Open(dir, state.ReadOnly)
	if err != nil {
		return false
	}
	defer s.Close()
	return state.DelegationActive(s.DB())
}

var ttlWord = regexp.MustCompile(`^([1-9][0-9]{0,3})([mh])$`)

// parseTTL accepts 30m or 2h, from 5 minutes to 8 hours.
func parseTTL(text string) (time.Duration, error) {
	m := ttlWord.FindStringSubmatch(text)
	if m == nil {
		return 0, &usageError{fmt.Errorf("%q is not a time to live → write it like 30m or 2h", text)}
	}
	n, _ := strconv.Atoi(m[1])
	d := time.Duration(n) * time.Minute
	if m[2] == "h" {
		d = time.Duration(n) * time.Hour
	}
	if d < 5*time.Minute || d > state.MaxDelegation {
		return 0, &usageError{fmt.Errorf("%s is out of range → a delegation lasts from 5m to 8h", text)}
	}
	return d, nil
}

func newDelegateCmd() *cobra.Command {
	var scope, ttl, session string
	var status, revoke, asJSON bool
	cmd := &cobra.Command{
		Use:   "delegate [--scope maintenance|housekeeping] [--session H:ID] [--ttl 1h] | --status | --revoke",
		Short: "Grant maintenance or session-bound housekeeping authority",
		Long: `Maintenance covers owner sessions for 1h (5m to 8h), including setup, park, unpark,
sweep --apply and containers up. Housekeeping covers one existing owner session: ordinary
proof-based sweep without archive pruning, sweep --refresh, sweep --clean-ignored apply (which
archives first), archives --files --restore, park and unpark. It never covers raw deletion,
product edits, --pushed, discard, setup, upgrade, generated declarations or grants. A verified running process may hold
housekeeping for its session lifetime; otherwise --ttl is required. Only the human grants it.
Team guards and enabled safeguards still apply. Status and self-revocation work with broken config.`,
		Args: cobra.NoArgs,
		RunE: run2(func(cmd *cobra.Command) error {
			if scope != state.ScopeMaintenance && scope != sessions.Housekeeping {
				return &usageError{fmt.Errorf("--scope must be maintenance or housekeeping")}
			}
			if status && revoke {
				return &usageError{fmt.Errorf("choose --status or --revoke")}
			}
			var w *app.App
			var err error
			if status || revoke {
				w, err = app.OpenAuthority(revoke)
			} else {
				w, err = openForWrite()
			}
			if err != nil {
				return err
			}
			defer w.Close()
			ctx, out := cmd.Context(), ui.NewOut(cmd.OutOrStdout())
			if scope == sessions.Housekeeping {
				if session == "" {
					ids, e := sessions.IssuedBy(os.Getenv)
					if e != nil {
						return e
					}
					if len(ids) == 1 {
						session = ids[0].Harness + ":" + ids[0].ID
					}
				}
				h, id, ok := strings.Cut(session, ":")
				if !ok || id == "" {
					return &usageError{fmt.Errorf("housekeeping needs --session <harness>:<id>")}
				}
				rec, err := state.SessionByHarnessID(w.Store.DB(), h, id)
				if err != nil {
					return problem.Errorf("session %s is not recorded", session).WithFix("start it in this workspace first")
				}
				if revoke && agentContext() != "" {
					ids, e := sessions.IssuedBy(os.Getenv)
					if e != nil || len(ids) != 1 || ids[0].Harness != h || ids[0].ID != id {
						return problem.New("self-revocation only", "ask the human to revoke another session")
					}
				}
				switch {
				case revoke:
					err = w.Store.Write(ctx, func(tx *sql.Tx) error { return sessions.RevokeGrant(tx, rec) })
				case status:
				default:
					var d time.Duration
					if cmd.Flags().Changed("ttl") {
						d, err = parseTTL(ttl)
						if err != nil {
							return err
						}
					}
					if w.WS.LaneRoot != "" {
						return problem.New("grant housekeeping from the owner checkout", "cd "+w.WS.Owner)
					}
					g, e := sessions.NewGrant(w.WS.Owner, rec, d)
					if e != nil {
						return e
					}
					err = w.Store.Write(ctx, func(tx *sql.Tx) error {
						if agentContext() != "" {
							ids, e := sessions.IssuedBy(os.Getenv)
							if e != nil || len(ids) != 1 || !state.ConsumeGrantOffer(tx, ids[0].Harness+":"+ids[0].ID, os.Args[2:]) {
								return problem.New("no approved hook offer for this grant", fmt.Sprintf("ask the human to run aw delegate --scope housekeeping --session %s%s", session, func() string {
									if d > 0 {
										return " --ttl " + ttl
									}
									return ""
								}()))
							}
						}
						return sessions.SaveGrant(tx, rec, g)
					})
				}
				if err != nil {
					return err
				}
				g, active := sessions.CurrentGrant(w.Store.DB(), w.WS.Owner, rec)
				if asJSON {
					return writeJSON(out, struct {
						Delegated  bool           `json:"delegated"`
						Delegation sessions.Grant `json:"delegation"`
					}{active, g})
				}
				if !active {
					out.Println("Nothing is delegated to this session.")
					return nil
				}
				expiry := "session end or process death"
				if g.Expires != nil {
					expiry = g.Expires.Local().Format(time.RFC3339)
				}
				out.Printf("Delegated housekeeping to %s until %s.\n", session, expiry)
				return nil
			}
			if session != "" {
				return &usageError{fmt.Errorf("--session requires --scope housekeeping")}
			}
			switch {
			case revoke:
				err = w.Store.Write(ctx, state.Revoke)
			case status:
			default:
				if scope != state.ScopeMaintenance {
					return &usageError{fmt.Errorf("--scope must be maintenance or housekeeping")}
				}
				d, e := parseTTL(ttl)
				if e != nil {
					return e
				}
				err = w.Store.Write(ctx, func(tx *sql.Tx) error { _, e := state.Grant(tx, d); return e })
			}
			if err != nil {
				return err
			}
			current, active := state.CurrentDelegation(w.Store.DB())
			if asJSON {
				return writeJSON(out, delegationJSON{Delegated: active, Delegation: current, Housekeeping: currentHousekeeping(w)})
			}
			if active {
				out.Printf("Delegated %s to sessions in the owner checkout until %s.\n", current.Scope, current.Expires.Local().Format("15:04 Mon"))
			} else {
				out.Println("Nothing is delegated.")
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&scope, "scope", state.ScopeMaintenance, "maintenance or housekeeping")
	cmd.Flags().StringVar(&session, "session", "", "existing owner session as harness:id")
	cmd.Flags().StringVar(&ttl, "ttl", "1h", "earlier expiry, from 5m to 8h")
	cmd.Flags().BoolVar(&status, "status", false, "show authority")
	cmd.Flags().BoolVar(&revoke, "revoke", false, "end authority")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

// housekeepingHere resolves authority by recorded identity, wherever the command runs.
func housekeepingHere(command string, args []string) bool {
	w, err := app.Open(context.Background(), app.Options{Mode: app.Read, Version: frameworkVersion(), Lenient: true})
	if err != nil {
		return false
	}
	defer w.Close()
	ids, err := sessions.IssuedBy(os.Getenv)
	if err != nil || len(ids) != 1 || w.Store == nil {
		return false
	}
	rec, _, err := sessions.Lookup(w.Store.DB(), os.Getenv, ids[0].Harness, ids[0].ID)
	if err != nil {
		return false
	}
	if _, ok := sessions.CurrentGrant(w.Store.DB(), w.WS.Owner, rec); !ok {
		return false
	}
	retries := map[int]string{}
	entries, err := state.OpenJournal(w.Store.DB())
	if err != nil {
		return false
	}
	for _, e := range entries {
		retries[e.ID] = e.Kind
	}
	return policy.HousekeepingOperation(command, args, retries)
}

func currentHousekeeping(w *app.App) *sessions.Grant {
	ids, _ := sessions.IssuedBy(os.Getenv)
	if len(ids) != 1 {
		return nil
	}
	rec, _, err := sessions.Lookup(w.Store.DB(), os.Getenv, ids[0].Harness, ids[0].ID)
	if err != nil {
		return nil
	}
	g, ok := sessions.CurrentGrant(w.Store.DB(), w.WS.Owner, rec)
	if !ok {
		return nil
	}
	return &g
}

// run2 adapts a command that takes no arguments.
func run2(f func(cmd *cobra.Command) error) func(*cobra.Command, []string) error {
	return run(func(cmd *cobra.Command, _ []string) error { return f(cmd) })
}

func newMoveToLaneCmd() *cobra.Command {
	return &cobra.Command{
		Use:   `move-to-lane "<purpose>"`,
		Short: "Move the owner checkout's uncommitted work into a new lane",
		Long: `Commit the owner checkout's uncommitted work to a new branch in each repository that has some,
put the owner checkout back on its branch, claim a lane on the new branch, and move a live pair
session there.`,
		Args: cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			if w.WS.LaneRoot != "" {
				return fmt.Errorf("aw move-to-lane moves the owner checkout's work, and this is a lane → run it in %s", ui.Clean(w.WS.Owner))
			}
			ctx, out := cmd.Context(), ui.NewOut(cmd.OutOrStdout())
			c, branch, sessions, err := w.MoveToLane(ctx, args[0])
			if err != nil {
				return err
			}
			w.StartSetup(cmd.ErrOrStderr(), c)
			out.Printf("Moved the work to lane %s %s, on %s.\n", c.Dir, ui.Clean(c.Lane.Name), branch)
			printNotes(ui.NewOut(cmd.ErrOrStderr()), c.Notes)
			if sessions > 0 {
				out.Println("The pair session moved with it, and now works in the lane.")
			}
			return nil
		}),
	}
}

func newTryCmd() *cobra.Command {
	var back bool
	cmd := &cobra.Command{
		Use:   "try <lane> | --back",
		Short: "Check out a lane's exact heads in the owner checkout, to run them yourself",
		Long: `Check out a lane's exact heads, detached, in the owner checkout, so that you can run the work in
your own environment. aw's own uncommitted setup files are kept safe meanwhile. It refuses when the
owner checkout has any other uncommitted changes. aw try --back returns each repository to the branch
it was on, and puts those files back.`,
		Args: cobra.MaximumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			if w.WS.LaneRoot != "" {
				return fmt.Errorf("aw try changes the owner checkout, and this is a lane → run it in %s", ui.Clean(w.WS.Owner))
			}
			ctx, out := cmd.Context(), ui.NewOut(cmd.OutOrStdout())
			saved := w.Trying()
			if back {
				if saved == "" {
					return fmt.Errorf("the owner checkout is not trying a lane")
				}
				if err := w.TryBack(ctx, saved); err != nil {
					return err
				}
				out.Println("Back on your branches.")
				return nil
			}
			if len(args) != 1 {
				return &usageError{fmt.Errorf("name a lane, or pass --back")}
			}
			if saved != "" {
				return fmt.Errorf("the owner checkout is already trying a lane → run aw try --back first")
			}
			l, aside, err := w.Try(ctx, args[0])
			if err != nil {
				return err
			}
			if aside > 0 {
				out.Printf("Kept %d of aw's uncommitted setup files safe. aw try --back puts them back.\n", aside)
			}
			out.Printf("The owner checkout is on lane %s's exact heads. aw try --back returns it.\n", ui.Clean(l.Name))
			return nil
		}),
	}
	cmd.Flags().BoolVar(&back, "back", false, "return each repository to the branch it was on")
	return cmd
}

func newChangesetCmd() *cobra.Command {
	var asJSON bool
	var title string
	cmd := &cobra.Command{
		Use:   "changeset --title <title>",
		Short: "Open this lane's linked merge requests, in merge order",
		Long: `Push this lane's branch in each repository that has commits, and open a merge request for each,
linked to the others and stating the merge order: producers before consumers, from depends_on in
workspace.toml. This is outward-facing, so the publication policy applies.`,
		Args: cobra.NoArgs,
		RunE: run2(func(cmd *cobra.Command) error {
			stdout := ui.NewOut(cmd.OutOrStdout())
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			m := w.Lanes()
			n := m.CallerLane()
			if n == 0 {
				return fmt.Errorf("aw changeset opens a lane's merge requests → run it in a lane")
			}
			if title == "" {
				return &usageError{fmt.Errorf("--title is required")}
			}
			opened, err := w.Changeset(cmd.Context(), n, title)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), changesetJSON{Changes: opened})
			}
			for _, o := range opened {
				stdout.Printf("%d. %s %s\n", o.Order, ui.Clean(o.Project), ui.Clean(o.URL))
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&title, "title", "", "the title of each merge request")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return cmd
}

// delegationJSON is what aw delegate --status --json prints.
type delegationJSON struct {
	Delegated    bool             `json:"delegated"`
	Delegation   state.Delegation `json:"delegation"`
	Housekeeping *sessions.Grant  `json:"housekeeping,omitempty"`
}

// changesetJSON is what aw changeset --json prints.
type changesetJSON struct {
	Changes []app.OpenedChange `json:"changes"`
}
