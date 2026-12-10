// Package policy decides one tool call: allow, deny with a message that names the fix, or ask
// (architecture.md, "Policy engine"). It is pure: it reads the paths it resolves and nothing else,
// runs no process and writes nothing. Any error is a deny.
//
// This package is on the hot path: it may not import os/exec or net.
package policy

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/shell"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// Tool is the kind of a tool call, as an adapter normalizes it.
type Tool int

const (
	Read  Tool = iota // reads files: Read, Grep, Glob, a viewer
	Write             // writes files: Write, Edit, a patch
	Shell             // runs a shell command
	Other             // anything else, such as a web fetch: no path decision
)

// Call is one normalized tool call.
type Call struct {
	Tool    Tool
	Cwd     string   // the session's working directory, absolute
	Paths   []string // the files a Read or Write names; relative ones are relative to Cwd
	Command string   // the shell command, for Shell
}

// Role is what the session is attached to.
type Role int

const (
	// Unattached: a session in the owner checkout with no lane. It may read; its first write is
	// refused with the attach and pair instructions (lazy claiming).
	Unattached Role = iota
	// Lane: a session attached to a lane. It is confined to the lane.
	Lane
	// Pair: a pair session in the owner checkout, the default there, or granted by the human (R60, R61).
	Pair
)

// Scope is everything a decision depends on, resolved by the caller from the configuration and
// the state.
type Scope struct {
	// PairDefault says a session started in the owner checkout is a pair session (owner_sessions).
	PairDefault bool
	// NotSetUp says this person has not run aw setup in this checkout yet: it has no state.
	NotSetUp bool
	// Broken, when set, says why the workspace's configuration could not be read. Guards cannot
	// decide without it, so only the commands that find and fix the problem are allowed.
	Broken         string
	Role           Role
	ArchiveTargets func(id, to string) ([]string, error) // bounded manifest destinations supplied by the caller; never Git or directory walking
	Owner          string                                // the owner checkout, absolute
	// start is where a shell command starts, before any cd in it.
	start shell.Dir
	// Session is the session as <harness>:<id>, so a refusal can tell the human how to grant it.
	Session string
	// Namespace is the workspace's, which names the individual layer's files.
	Namespace string
	// For a lane: its root, the physical directories it may use (the root, its project worktrees,
	// its private state directory), and its name, for messages.
	LaneRoot string
	LaneDirs []string
	LaneName string
	Home     string
	// Secrets are the secret files' absolute paths: the owner's files and each lane's read-only
	// links to them.
	Secrets []string
	// Servers are the configured server commands, which only aw serve may start.
	Servers []ServerCommand
	// MuxProgram is the program of a configured multiplexer template, which a lane may not use.
	MuxProgram string
	// Guards are the team's own guards, in name order.
	Guards []TeamGuard
	// RoleName is the lane's team role, and RoleInstructions the file its sessions receive.
	RoleName, RoleInstructions string
	// RoleAllow and RoleDeny are the capabilities of the lane's team role (R65).
	RoleAllow, RoleDeny []string
	// Publication are the pre-authorized actions, and ProjectPublication those of each project's
	// worktree in this lane, by physical directory (R72).
	Publication        []string
	ProjectPublication map[string][]string
	// LaneBranches are the branches a pre-authorized push from this lane may touch.
	LaneBranches []string
	// PublishedBranches are the remote names aw push --as gave the lane's branches.
	PublishedBranches []string
	// Delegated is whether a maintenance delegation applies to this owner-checkout session, and
	// DelegatedCommands the team's commands it covers (R64).
	Housekeeping        bool
	HousekeepingExpires string
	HousekeepingRetries map[int]string
	Delegated           bool
	DelegatedCommands   []string
	// Safeguards are the optional rule groups the team turned on. Without them aw regulates only what
	// aw creates: lanes, seats, the owner checkout's lazy claiming and its own state.
	Safeguards []string
	// AskSupported is whether the harness can ask the human; if not, an ask is a deny.
	AskSupported bool
	// LaneHeld reports whether a running session other than this one holds the lane a command names. It
	// reads the state, so only a rule that needs to know calls it.
	LaneHeld func(ref string) bool
	// PreviousLane is the purpose of the lane an unattached session released, which attaching
	// again with the same purpose takes back.
	PreviousLane string
	// Unprepared are the lane's projects whose setup waits for its first use (lazy setup), by the
	// physical directory of their worktree.
	Unprepared map[string]string
	// NotCheckedOut are the projects the lane has no worktree of yet (lazy worktrees), by the
	// physical path their link in the lane root would have.
	NotCheckedOut map[string]string
}

// notCheckedOut is the project whose missing link in the lane root a path is under: a path there
// would create a plain directory in the lane's worktree of the workspace repository, and reads find
// nothing. One Lstat, so that a project checked out since the hook read the state counts as there.
func (s Scope) notCheckedOut(abs string) string {
	if s.Role != Lane || len(s.NotCheckedOut) == 0 || abs == "" {
		return ""
	}
	for dir, project := range s.NotCheckedOut {
		if within(abs, dir) {
			if _, err := os.Lstat(dir); err == nil {
				return ""
			}
			return project
		}
	}
	return ""
}

// useRedirect refuses a path in a project the lane has not checked out, naming the command that
// checks it out (the redirect tier).
func (s Scope) useRedirect(project string) Decision {
	return deny("not-checked-out", problem.Errorf("project %s isn't checked out in lane %s yet, so it has no files there", project, s.LaneName).WithFix(fmt.Sprintf("run bin/aw use %s, which checks it out on the lane's branch, then try again", project)).Protecting("the lane's branch, which aw use checks the project out on"))
}

// safeguard reports whether the team turned on an optional group of rules.
func (s Scope) safeguard(group string) bool { return slices.Contains(s.Safeguards, group) }

// mustRead reports whether an unreadable command could matter to a rule in force: a lane's boundary,
// or a rule the team chose. Otherwise aw has no say over it, and not being able to read it is no
// reason to get in the way.
func (s Scope) mustRead() bool {
	return s.Role == Lane || len(s.Guards) > 0 || len(s.Safeguards) > 0
}

// ServerCommand is a configured server's command, as words.
type ServerCommand struct {
	Name  string // <project>.<server>
	Words []string
}

// Verdict is the decision.
type Verdict int

const (
	Allow Verdict = iota
	Deny
	Ask
)

func (v Verdict) String() string {
	return [...]string{"allow", "deny", "ask"}[v]
}

// Decision is a verdict with the rule that made it and, unless it allows, the problem: what is
// refused, what that protects, and the fix. An allowed call may carry a note for the agent, which a
// harness that can show one adds to the call.
type Decision struct {
	Verdict Verdict
	Rule    string
	Problem problem.Problem
	Note    string
	// Rewrite is set when aw asks only because it cannot read the call: how the agent can write it so
	// that aw can. It is the agent's way on where the harness cannot ask.
	Rewrite string
}

// Message is the problem as one line, as the harness shows it.
func (d Decision) Message() string { return d.Problem.Text() }

func allow() Decision { return Decision{Verdict: Allow} }

// allowWith allows the call with advice for the agent, stated as a problem with its fix.
func allowWith(p *problem.Problem) Decision { return Decision{Verdict: Allow, Note: p.Text()} }

// allowNotes allows the call with the notes other rules gave it, in order.
func allowNotes(notes []string) Decision {
	return Decision{Verdict: Allow, Note: strings.Join(notes, " ")}
}

func deny(rule string, p *problem.Problem) Decision {
	return Decision{Verdict: Deny, Rule: rule, Problem: *p}
}

func ask(rule string, p *problem.Problem) Decision {
	return Decision{Verdict: Ask, Rule: rule, Problem: *p}
}

// unreadable puts a call aw cannot read to the human, who can see it: uncertainty costs one tier
// (docs/spec/trust.md). what says what aw cannot read, and rewrite how to write it so that it can.
func unreadable(rule, what, rewrite, protects string) Decision {
	d := ask(rule, problem.New(what+", so the human decides", "approve it if you can see that it is safe; the agent can avoid the question ("+rewrite+")").Protecting(protects))
	d.Rewrite = rewrite
	return d
}

// Decide runs the rules in order (architecture.md): path boundary, owner-only commands,
// destructive Git, container management, process killing, direct server starts, secret access,
// publication. The first that does not allow decides.
func Decide(s Scope, c Call) (d Decision) {
	defer func() {
		if r := recover(); r != nil {
			d = deny("error", problem.Errorf("aw could not check this call (%v), so it is refused", r).WithFix("report this to the workspace maintainer").Protecting("everything the guards protect, since this call could not be checked"))
		}
		if d.Verdict == Ask && !s.AskSupported {
			// The guard tier asks the human in place; a harness that cannot ask refuses, and says so.
			d.Verdict = Deny
			if d.Rewrite != "" {
				d.Problem.Fix = d.Rewrite + " (this harness cannot ask the human, so aw refuses it instead)"
				return
			}
			// The question's own fix (approve it) no longer applies; the text keeps it, then says why
			// and gives the fix that does, as a second problem after the first.
			d.Problem.Fix += "; this harness cannot ask the human, so aw refuses it instead" + problem.Arrow + "ask the human in the conversation to run it themselves"
		}
	}()
	if s.Home == "" {
		s.Home = homeOf()
	}
	if !filepath.IsAbs(c.Cwd) {
		return deny("error", problem.New("the tool call has no absolute working directory, so it is refused", "").Protecting("everything the guards protect, since this call could not be checked"))
	}
	s.Owner = shell.Resolve(s.Owner)
	cwd := shell.Dir{Logical: filepath.Clean(c.Cwd), Physical: shell.Resolve(c.Cwd), Known: true}
	if s.Broken != "" {
		return decideBroken(s, c, cwd)
	}
	return decide(s, c, cwd)
}

func decide(s Scope, c Call, cwd shell.Dir) Decision {
	switch c.Tool {
	case Read, Write:
		return decideFiles(s, c, cwd)
	case Shell:
		return decideShell(s, c.Command, cwd)
	}
	return allow()
}

func decideFiles(s Scope, c Call, cwd shell.Dir) Decision {
	if s.fromOutsideLane(cwd.Physical) && c.Tool == Read {
		// A read from the owner checkout disturbs nothing: it goes through, with a note when a
		// relative path means the owner's copy rather than the lane's (the warn tier).
		for _, p := range c.Paths {
			if p != "" && !filepath.IsAbs(p) && !strings.HasPrefix(p, "~") {
				return allowWith(problem.Errorf("aw: this session belongs to lane %s, but it runs from the owner checkout, so %s is the owner's copy", s.LaneName, shell.Quote(p)).WithFix("for the lane's, use an absolute path inside it, " + shell.Quote(s.LaneRoot)))
			}
		}
		if len(c.Paths) == 0 {
			return allowWith(problem.Errorf("aw: this session belongs to lane %s, but it runs from the owner checkout, so a search without a path looks at the owner's files", s.LaneName).WithFix("pass a path inside the lane, " + shell.Quote(s.LaneRoot)))
		}
	} else if s.fromOutsideLane(cwd.Physical) {
		// A harness that keeps running from the owner checkout: a relative path would mean the
		// owner's file, so paths must be absolute, and a search must say where.
		if len(c.Paths) == 0 {
			return deny("boundary", problem.Errorf("this session belongs to lane %s, but it runs from the owner checkout", s.LaneName).WithFix(fmt.Sprintf("pass an explicit path inside the lane, %s", shell.Quote(s.LaneRoot))).Protecting("the owner's and other lanes' work"))
		}
		for _, p := range c.Paths {
			if !filepath.IsAbs(p) && !strings.HasPrefix(p, "~") {
				return deny("boundary", problem.Errorf("this session belongs to lane %s, but it runs from the owner checkout, so %s would mean the owner's file", s.LaneName, shell.Quote(p)).WithFix(fmt.Sprintf("use an absolute path inside the lane, %s", shell.Quote(s.LaneRoot))).Protecting("the owner's and other lanes' work"))
			}
		}
	}
	var notes []string
	for _, p := range c.Paths {
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "~/") || p == "~" {
			p = s.Home + p[1:]
		}
		abs, _ := absolute(p, cwd)
		if project := s.notCheckedOut(abs); project != "" {
			return s.useRedirect(project)
		}
		if !s.isSecret(abs) {
			if c.Tool == Read {
				if n := s.ownerCopyNote(abs, p); n != "" && !slices.Contains(notes, n) {
					notes = append(notes, n)
				}
			} else if d := s.boundary(abs, p); d.Verdict != Allow {
				return d
			}
		} else {
			// A secret is still somewhere: an unattached session may not write the owner's copy,
			// and team guards still apply, whether or not the secrets safeguard is on.
			if c.Tool == Write {
				if d := s.unattachedWrite(abs); d.Verdict != Allow {
					return d
				}
			}
			if !s.safeguard("secrets") && (c.Tool == Read || s.Role != Lane) {
				if c.Tool == Write {
					if d := s.guardsOnPath(abs); d.Verdict != Allow {
						return d
					}
				}
				continue
			}
			if c.Tool == Write {
				return ask("secrets", problem.Errorf("%s is a secret file, the owner's, linked read-only into the lane, so the human decides", shell.Quote(p)).WithFix("approve it if you asked for this change").Protecting("the workspace's secrets"))
			}
			return ask("secrets", problem.Errorf("%s is a secret file, which agents do not read unless the human says so", shell.Quote(p)).WithFix("approve it if you asked for this; otherwise tools that need it read it themselves (aw run sets up the environment)").Protecting("the workspace's secrets"))
		}
		if c.Tool == Write {
			if d := s.unattachedWrite(abs); d.Verdict != Allow {
				return d
			}
			if d := s.guardsOnPath(abs); d.Verdict != Allow {
				return d
			}
		}
	}
	return allowNotes(notes)
}

func decideShell(s Scope, src string, cwd shell.Dir) Decision {
	p, err := shell.Parse(src, cwd, &shell.Env{Home: s.Home})
	if err != nil {
		if s.mustRead() {
			return unreadable("parse", err.Error(), "write it as plain commands, without the construct", "everything the guards protect, since aw cannot read this command")
		}
		if s.Role == Unattached {
			return ask("attach", problem.Errorf("%v, so aw cannot tell whether this changes the owner checkout, and the human decides", err).WithFix("approve it if it only reads").Protecting("the owner checkout, which belongs to the human"))
		}
		return allow()
	}
	s.start = cwd
	var asks []Decision
	var notes []string
	rules := []func(Scope, shell.Command) Decision{
		computedRule, pathsRule, archiveTargetsRule, generatedConfigRule, ownerOnlyRule, gitRule, containerRule, killRule, serverRule, secretRule, muxRule, unattachedRule, publicationRule, teamGuardRule, unpreparedRule,
	}
	if s.Role == Pair {
		rules = pairRules
	}
	for _, c := range p.Commands {
		for _, rule := range rules {
			switch d := rule(s, c); d.Verdict {
			case Deny:
				return d
			case Ask:
				asks = append(asks, d)
			default:
				if d.Note != "" && !slices.Contains(notes, d.Note) {
					notes = append(notes, d.Note)
				}
			}
		}
	}
	if len(asks) > 0 {
		// One question is shown: what a command is known to do says more than what aw could not read.
		for _, d := range asks {
			if d.Rewrite == "" {
				return d
			}
		}
		return asks[0]
	}
	return allowNotes(notes)
}

// pairRules are the rules for a pair session: only those the team chose, the opt-in safeguards and
// its own guards. aw's own rules (the lane boundary, the owner-only commands, direct server starts,
// changes to the workspace's own configuration) protect the human's checkout from agents the human
// did not invite; a pair session is one the human invited, so they do not apply (R61, as decided
// in plans/agent-feedback.md). What it is still asked about is another session's lane (pairDiscardRule). gitRule, containerRule, killRule, secretRule and publicationRule act
// only through their safeguards outside a lane, and computedRule only while a rule in force needs
// to read the command.
var pairRules = []func(Scope, shell.Command) Decision{
	computedRule, archiveTargetsRule, generatedConfigRule, housekeepingGrantRule, pairDiscardRule, gitRule, containerRule, killRule, secretRule, publicationRule, teamGuardRule,
}

// fromOutsideLane reports whether a lane session is working from elsewhere in the owner's
// workspace: a harness that keeps its first directory runs from the owner checkout after attaching.
func (s Scope) fromOutsideLane(p string) bool {
	return s.Role == Lane && !s.inLane(p) && within(p, s.Owner)
}

func (s Scope) inLane(p string) bool {
	return slices.ContainsFunc(s.LaneDirs, func(d string) bool { return within(p, d) })
}

// boundary refuses a lane session a path in the owner's workspace outside its lane: the owner
// checkout, another lane, another lane's state. Paths elsewhere, such as /tmp, are not the
// boundary's concern.
func (s Scope) boundary(abs, given string) Decision {
	if s.Role != Lane || abs == "" {
		return allow()
	}
	if within(abs, s.Owner) && !s.inLane(abs) {
		if lane := s.laneCopy(abs); lane != "" {
			return deny("boundary", problem.Errorf("%s is outside lane %s: it is the owner checkout's copy, and a lane changes only its own", shell.Quote(given), s.LaneName).WithFix(fmt.Sprintf("change this lane's copy, %s", shell.Quote(lane))).Protecting("the owner's and other lanes' work"))
		}
		return deny("boundary", problem.Errorf("%s is outside lane %s (it resolves to %s): that is the owner's or another lane's work, which this lane does not change", shell.Quote(given), s.LaneName, shell.Quote(abs)).WithFix(fmt.Sprintf("work inside the lane, under %s", shell.Quote(s.LaneRoot))).Protecting("the owner's and other lanes' work"))
	}
	return allow()
}

// laneCopy is this lane's copy of a path in the owner checkout, when the lane has one: the same path
// under the lane root, whose project directories link to the lane's worktrees. Another lane's files,
// and aw's own records, have none.
func (s Scope) laneCopy(abs string) string {
	if s.Role != Lane || s.LaneRoot == "" || !within(abs, s.Owner) || s.inLane(abs) {
		return ""
	}
	rel, err := filepath.Rel(s.Owner, abs)
	if err != nil || rel == "." {
		return ""
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if slices.Contains(parts, ".git") || slices.Contains(parts, ".worktrees") || parts[0] == workspace.LocalStateDir {
		return ""
	}
	lane := filepath.Join(s.LaneRoot, rel)
	if _, err := os.Lstat(lane); err != nil {
		return ""
	}
	return lane
}

// ownerCopyNote is the note for a lane reading the owner's copy of a file it has too.
func (s Scope) ownerCopyNote(abs, given string) string {
	lane := s.laneCopy(abs)
	if lane == "" {
		return ""
	}
	return fmt.Sprintf("aw: %s is the owner checkout's copy, which may differ from this lane's; this lane's is %s.", shell.Quote(given), shell.Quote(lane))
}

func (s Scope) isSecret(abs string) bool {
	return slices.Contains(s.Secrets, abs) || slices.ContainsFunc(s.Secrets, func(sec string) bool { return shell.Resolve(sec) == abs })
}

// attachHint names both ways forward. The grant is spelled out with this session's ID, because only
// the agent's harness knows it: the agent runs it, and the hook asks the human in place (granting
// pairing is in the guard tier, plans/agent-trust.md), rather than having them type it.
func (s Scope) attachHint() string {
	pair := "or the human can start a pair session with aw pair"
	if s.Session != "" {
		pair = "or, if the human wants this session to work here with them, run bin/aw pair --session " + shell.Quote(s.Session) + ", which asks them"
	}
	if s.PreviousLane != "" {
		return `this session released its lane; run bin/aw attach ` + shell.Quote(s.PreviousLane) + ` to take it back, or bin/aw attach "<other work>" for a new one; ` + pair
	}
	return `run bin/aw attach "<what you are working on>" to claim a lane, and work there; ` + pair
}

// unattachedWrite is the owner checkout's rule, so a file elsewhere on the machine is not its concern.
func (s Scope) unattachedWrite(abs string) Decision {
	if s.Role != Unattached {
		return allow()
	}
	d, in := s.destinationOf(abs)
	if !in {
		return allow()
	}
	if d.kind == "owner" {
		return deny("attach", problem.New("this session is not attached to a lane, and the owner checkout belongs to the human", s.attachHint()).Protecting("the owner checkout, which belongs to the human"))
	}
	return s.unattachedRefusal("this write", abs, d)
}
