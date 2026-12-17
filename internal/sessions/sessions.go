// Package sessions is what aw knows about a session: who is asking (which harness and which of its
// sessions, from the environment the harness or aw new set), and whether a recorded session is
// still running. The records themselves live in state; this package holds the rules that read
// them, so that each rule is written once (plans/architecture.md, phase 4).
//
// It is read on the hot path, so it never starts a process: it reads the environment, the state
// and the process table.
package sessions

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/connor981332/agent-workspace/internal/harness/descriptor"
	"github.com/connor981332/agent-workspace/internal/platform"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/state"
)

// The variables aw sets in a session it starts.
const (
	// Var is <harness>:<session id>, the session aw new, aw pair or aw resume started.
	Var = "AW_SESSION"
	// PIDVar is the PID of the process that holds that session.
	PIDVar = "AW_SESSION_PID"
)

// Env is what a session aw starts carries: Var, and PIDVar when pid is known.
func Env(harness, id string, pid int) []string {
	env := []string{Var + "=" + harness + ":" + id}
	if pid > 0 {
		env = append(env, PIDVar+"="+strconv.Itoa(pid))
	}
	return env
}

// FromEnv reads Var: the harness and session ID aw started this session as.
func FromEnv(getenv func(string) string) (harness, id string, ok bool) {
	harness, id, ok = strings.Cut(getenv(Var), ":")
	return harness, id, ok && harness != "" && id != ""
}

// Kind is what started a session whose harness has not told aw its own ID yet.
type Kind string

const (
	New  Kind = "new"
	Pair Kind = "pair"
	Open Kind = "open"
)

// NewID is a session ID aw makes up when it starts a session of this kind, until the harness says
// its own.
func NewID(k Kind) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return string(k) + "-" + hex.EncodeToString(b)
}

// MadeUp reports whether id is one aw made up: the session's harness never told aw its own ID.
func MadeUp(id string) bool {
	for _, k := range []Kind{New, Pair, Open} {
		if strings.HasPrefix(id, string(k)+"-") {
			return true
		}
	}
	return false
}

// Issued is a session the environment says this is, and the variable that said so.
type Issued struct{ Harness, ID, Source string }

// IssuedBy are the sessions the environment says this is: Var if aw set it, else whichever
// harnesses have set their session variable.
func IssuedBy(getenv func(string) string) ([]Issued, error) {
	if env := getenv(Var); env != "" {
		h, id, ok := FromEnv(getenv)
		if !ok {
			return nil, problem.New(fmt.Sprintf("%s is %q, not <harness>:<session id>", Var, env), "unset it, or start the session with aw new")
		}
		// Var holds the name aw made up, until the harness says its own. A hook has replaced that
		// name in the record by now, and /clear gives a new ID, so the harness's is the true one.
		if MadeUp(id) {
			if d, ok := descriptor.Get(h); ok {
				if real := getenv(d.SessionEnv); real != "" {
					return []Issued{{h, real, d.SessionEnv}}, nil
				}
			}
		}
		return []Issued{{h, id, Var}}, nil
	}
	var found []Issued
	for _, d := range descriptor.All() {
		if id := getenv(d.SessionEnv); id != "" {
			found = append(found, Issued{d.Name, id, d.SessionEnv})
		}
	}
	return found, nil
}

// Identity is a session asking for something: its harness, the harness's session ID, and the PID
// of its process when it is known.
type Identity struct {
	Harness string
	Session string
	PID     int
}

// Known reports whether the identity names a session, rather than a person at a terminal.
func (id Identity) Known() bool { return id.Harness != "" && id.Session != "" }

// Identify reads who is asking, from what the harness (or aw, through Var) put in the environment.
// harness chooses among several; harness and session, when given, are checked against the
// environment, because an identity the harness did not issue could claim another session's lane.
// A person at a terminal is the zero Identity.
func Identify(getenv func(string) string, harness, session string) (Identity, error) {
	if session != "" && harness == "" {
		return Identity{}, problem.New("--harness and --session go together", "pass both, or neither")
	}
	found, err := IssuedBy(getenv)
	if err != nil {
		return Identity{}, err
	}
	if harness != "" {
		found = slices.DeleteFunc(found, func(i Issued) bool { return i.Harness != harness })
		if len(found) == 0 {
			return Identity{}, problem.New(fmt.Sprintf("this is not running inside a %s session that aw can verify, so it is refused", harness), "run aw attach from the harness, without --harness or --session")
		}
	}
	switch len(found) {
	case 0:
		return Identity{}, nil
	case 1:
	default:
		return Identity{}, problem.New(fmt.Sprintf("several harnesses' session IDs are set (%s, %s)", found[0].Harness, found[1].Harness), "choose with --harness")
	}
	if session != "" && session != found[0].ID {
		return Identity{}, problem.New(fmt.Sprintf("--session %q is not the session %s says this is, so it is refused", session, found[0].Source), "run aw attach without --session")
	}
	who := Identity{Harness: found[0].Harness, Session: found[0].ID}
	if pid, err := strconv.Atoi(getenv(PIDVar)); err == nil && pid > 0 {
		if _, err := platform.ProcessIdentity(pid); errors.Is(err, platform.ErrGone) {
			return Identity{}, problem.New(fmt.Sprintf("%s is %d, which is not a running process, so this session cannot be verified", PIDVar, pid), "start the session again")
		}
		who.PID = pid
	} else {
		// A harness's sandbox may hide it; then the session's first hook records it.
		who.PID = platform.HarnessAncestor(os.Getpid(), who.Harness)
	}
	return who, nil
}

// Lookup finds the record of a harness's session. A session aw started is recorded under the ID aw
// made up until its first hook records the harness's own, so when the harness's ID is not recorded
// yet, Var names the record; adopted then says so.
func Lookup(q state.Querier, getenv func(string) string, harness, id string) (rec state.Session, adopted bool, err error) {
	rec, err = state.SessionByHarnessID(q, harness, id)
	if !errors.Is(err, state.ErrNotFound) {
		return rec, false, err
	}
	h, made, ok := FromEnv(getenv)
	if !ok || h != harness || made == id {
		return rec, false, err
	}
	rec, err = state.SessionByHarnessID(q, h, made)
	return rec, err == nil, err
}

// Running reports whether a recorded session is running: active, and one of its processes alive
// (or none known, which counts as alive: unknown means protected).
func Running(s state.Session) bool { return s.State == state.SessionActive && s.Alive() }

// Gone reports a session recorded as active whose processes have all gone: a crash, a closed
// terminal, a reboot. It no longer holds its lane, and Recover-style callers mark it interrupted.
func Gone(s state.Session) bool { return s.State == state.SessionActive && !s.Alive() }

// LivePID is a process proven to belong to this session now, rather than a dead primary PID or
// an uncheckable process. Unknown still protects automatic cleanup; explicit detach can release it.
func LivePID(s state.Session) int { return liveProcess(s).PID }

func liveProcess(s state.Session) state.Process {
	for _, p := range s.Processes() {
		if platform.SessionProcessMatches(p.PID, p.Start) {
			return p
		}
	}
	return state.Process{}
}

// Paired reports whether a session is a pair session, which acts for the human: one the human granted,
// or, by default, one that started in the owner checkout and is in no lane. A session that started in
// a lane never becomes one by losing it, and neither does one whose lane was taken from under it: it
// still believes it is working there.
func Paired(s state.Session, byDefault bool) bool {
	if s.Pair {
		return true
	}
	return byDefault && s.Home != state.HomeLane && (s.Released != "" || s.Lane == 0 && s.LaneGeneration == 0)
}

// HeldByAnother is the running session, other than the one given, that holds the lane ref names: by
// name, number or unique prefix, as the commands take it. State that cannot be read counts as held.
func HeldByAnother(q state.Querier, ref, harness, session string) (state.Session, bool) {
	lanes, err := state.Lanes(q)
	if err != nil {
		return state.Session{}, true
	}
	number, numErr := strconv.Atoi(ref)
	var named []state.Lane
	for _, l := range lanes {
		if numErr == nil && l.Number == number || numErr != nil && l.Name == ref {
			named = []state.Lane{l}
			break
		}
		if numErr != nil && ref != "" && strings.HasPrefix(l.Name, ref) {
			named = append(named, l)
		}
	}
	all, err := state.Sessions(q)
	if err != nil {
		return state.Session{}, true
	}
	for _, l := range named {
		for _, s := range all {
			if s.Holds(l) && !(s.Harness == harness && s.HarnessSession == session) {
				return s, true
			}
		}
	}
	return state.Session{}, false
}

// LivePair reports a running pair session.
func LivePair(s state.Session, byDefault bool) bool { return Paired(s, byDefault) && Running(s) }

// LivePairs are the pair sessions still running, newest first. One that is paired only by default
// counts while a process proves it: nothing else says that it ended.
func LivePairs(q state.Querier, byDefault bool) ([]state.Session, error) {
	all, err := state.Sessions(q)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(s state.Session) bool {
		return !LivePair(s, byDefault) || !s.Pair && LivePID(s) == 0
	}), nil
}

// Encloses reports whether one of the session's processes is an ancestor of this process. When the
// ancestry cannot be read, a live session that Var names counts as enclosing.
func Encloses(rec state.Session, getenv func(string) string) bool {
	procs := rec.Processes()
	if pid, err := strconv.Atoi(getenv(PIDVar)); err == nil && pid > 0 {
		procs = append(procs, state.Process{PID: pid})
	}
	if len(procs) == 0 {
		return true
	}
	pid := os.Getpid()
	for range 64 {
		parent, err := platform.Parent(pid)
		if err != nil {
			return true
		}
		if parent <= 1 {
			return false
		}
		for _, p := range procs {
			if p.PID == parent {
				return true
			}
		}
		pid = parent
	}
	return true // deeper than any real ancestry: unknown, which protects
}
