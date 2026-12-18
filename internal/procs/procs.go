// Package procs starts, tracks and stops process groups (resources.md). Each server runs in its own
// session and process group, with its output in a log. A process is identified by its PID and start
// time, and one whose identity is uncertain is never signalled.
package procs

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/connor981332/agent-workspace/internal/platform"
	"github.com/connor981332/agent-workspace/internal/subprocess"
)

// Proc is a started process group.
type Proc struct {
	PID   int
	Start string
	Log   string
}

// Spec is what to start.
type Spec struct {
	Command string // a shell command
	Dir     string
	Env     []string // added to this process's environment
	Log     string
	Ready   string // a shell command that exits 0 when the server is ready, or ""
	// Argv and ReadyArgv replace Command and Ready for a server in a container: a keeper, and a probe
	// through docker exec.
	Argv      []string
	ReadyArgv []string
	// Listening, when Ready and ReadyArgv are empty, reports whether the server answers at its
	// endpoint: the default readiness check for a server with a port. nil means nothing can verify
	// that the server started.
	Listening func(ctx context.Context) bool
}

// Started is what Start learned about a server that came up.
type Started struct {
	Proc
	// Verified is false when nothing checked that the server is ready: no probe, and no endpoint.
	Verified bool
}

// settle is how long a server with no readiness probe must stay up to count as started.
const settle = 100 * time.Millisecond

// readyLimit is how long a readiness probe, or the listening check, may take to pass. A variable so
// that tests can shorten it.
var readyLimit = 2 * time.Minute

// readyEvery is how long Start waits between readiness attempts.
const readyEvery = 100 * time.Millisecond

// Start starts a command in a new session, so that it outlives aw and can be signalled as a group.
// It returns once the server is ready: its probe passes, or, with no probe, it listens at its
// endpoint. With neither, it returns once the server has stayed up briefly, marked unverified. A
// server that exits, is cancelled or is not ready in time is stopped, and the error names its log.
func Start(ctx context.Context, s Spec) (Proc, error) {
	st, err := StartChecked(ctx, s)
	return st.Proc, err
}

// StartChecked is Start, and also reports whether readiness was verified.
func StartChecked(ctx context.Context, s Spec) (Started, error) {
	p, verified, err := start(ctx, s)
	return Started{Proc: p, Verified: verified}, err
}

func start(ctx context.Context, s Spec) (Proc, bool, error) {
	if err := os.MkdirAll(filepath.Dir(s.Log), 0o700); err != nil {
		return Proc{}, false, err
	}
	log, err := os.OpenFile(s.Log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return Proc{}, false, err
	}
	defer log.Close()
	c := exec.Command("sh", "-c", s.Command)
	if s.Argv != nil {
		c = exec.Command(s.Argv[0], s.Argv[1:]...)
	}
	c.Dir, c.Env = s.Dir, append(os.Environ(), s.Env...)
	c.Stdout, c.Stderr = log, log
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return Proc{}, false, fmt.Errorf("starting %q: %w", s.Command, err)
	}
	exited := make(chan error, 1)
	go func() { exited <- c.Wait() }()
	p := Proc{PID: c.Process.Pid, Log: s.Log}
	if p.Start, err = platform.ProcessIdentity(p.PID); err != nil {
		p.Start = ""
	}
	// A failed server is stopped as a group: a leader that exited can leave children behind.
	fail := func(why string) (Proc, bool, error) {
		Stop(p, 0)
		return p, false, fmt.Errorf("%s → its log is %s", why, s.Log)
	}
	ready := func(ctx context.Context) bool {
		probe := subprocess.Cmd{Argv: []string{"sh", "-c", s.Ready}, Dir: s.Dir, Env: s.Env}
		if s.ReadyArgv != nil {
			probe.Argv = s.ReadyArgv
		}
		return probe.Run(ctx) == nil
	}
	what := "ready"
	if s.Ready == "" && s.ReadyArgv == nil {
		if s.Listening == nil {
			select {
			case err := <-exited:
				return fail(fmt.Sprintf("the server exited at once (%v)", err))
			case <-time.After(settle):
				return p, false, nil
			case <-ctx.Done():
				Stop(p, 0)
				return p, false, ctx.Err()
			}
		}
		ready, what = s.Listening, "listening on its port"
	}
	deadline := time.Now().Add(readyLimit)
	for {
		// Each attempt is bounded by what is left of the limit, so a hung probe cannot outlast it.
		actx, cancel := context.WithDeadline(ctx, deadline)
		ok := ready(actx)
		cancel()
		// An exit wins over a passing check: whatever answered was not this server.
		select {
		case err := <-exited:
			return fail(fmt.Sprintf("the server exited before it was %s (%v)", what, err))
		default:
		}
		if ok {
			return p, true, nil
		}
		if ctx.Err() != nil {
			Stop(p, 0)
			return p, false, ctx.Err()
		}
		if !time.Now().Before(deadline) {
			return fail(fmt.Sprintf("the server was not %s within %s", what, limitText(readyLimit)))
		}
		select {
		case err := <-exited:
			return fail(fmt.Sprintf("the server exited before it was %s (%v)", what, err))
		case <-ctx.Done():
			Stop(p, 0)
			return p, false, ctx.Err()
		case <-time.After(readyEvery):
		}
	}
}

func limitText(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%d minutes", int(d/time.Minute))
	}
	return d.String()
}

// Dial reports whether something accepts a TCP connection on the loopback port, over IPv4 or IPv6.
func Dial(ctx context.Context, port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		d := net.Dialer{Timeout: 250 * time.Millisecond}
		if c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port))); err == nil {
			c.Close()
			return true
		}
	}
	return false
}

func groupExists(pgid int) bool {
	err := syscall.Kill(-pgid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// signalable reports whether this group is still the one that was started. A leader whose identity
// cannot be read, or whose PID now belongs to another process, is left alone.
func signalable(p Proc) bool {
	if p.PID <= 1 || p.Start == "" {
		return false
	}
	got, err := platform.ProcessIdentity(p.PID)
	switch {
	case errors.Is(err, platform.ErrGone):
		return groupExists(p.PID) // the leader has gone; what is left of its group is still ours
	case err != nil:
		return false
	}
	return got == p.Start
}

// Alive reports whether the group's leader is still the process that was started. Unknown counts as
// alive: unknown means protected.
func Alive(p Proc) bool { return platform.Alive(p.PID, p.Start) }

// Signal sends SIGTERM to the group, and reports whether it did.
func Signal(p Proc) bool {
	return signalable(p) && syscall.Kill(-p.PID, syscall.SIGTERM) == nil
}

// Stop ends the group: SIGTERM, then SIGKILL after grace. It never touches a group it cannot verify.
// A container command whose keeper has died is stopped from the keeper's record.
func Stop(p Proc, grace time.Duration) {
	if !Signal(p) {
		Reap(p.Log, grace)
		return
	}
	Finish(p, grace)
}

// Finish waits up to grace for a signalled group to go, then kills what is left.
func Finish(p Proc, grace time.Duration) {
	deadline := time.Now().Add(grace)
	for groupExists(p.PID) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if groupExists(p.PID) {
		_ = syscall.Kill(-p.PID, syscall.SIGKILL)
	}
	Reap(p.Log, 0)
}
