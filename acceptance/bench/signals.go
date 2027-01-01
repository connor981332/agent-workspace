package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// The processes an operation waits for (a server, an evicted server, the harness) report through a
// FIFO. Each writes the line its starting command was given in AW_BENCH_SIGNAL, which is different
// for every iteration, so that a signal left over from an earlier iteration or operation fails the
// run instead of being timed as this one's.

// The fixture's servers. A server started without AW_BENCH_SIGNAL, such as the owner's copy of the
// victim, reports nothing when it is stopped.
const (
	serveCommand  = `printf '%s\n' "$AW_BENCH_SIGNAL" > "$AW_BENCH_FIFO"; exec sleep 300`
	victimCommand = `trap '[ -n "$AW_BENCH_SIGNAL" ] && printf "%s\n" "$AW_BENCH_SIGNAL" > "$AW_BENCH_FIFO"; exit 0' TERM; sleep 300 & wait $!`
)

// signalTimeout is how long an operation may go without its signal before the run fails.
const signalTimeout = 20 * time.Second

type signal struct {
	text string
	at   time.Time
}

type signals struct {
	file *os.File
	seen chan signal
	n    int
}

// openSignals makes the FIFO and reads it from then on. It is held open for reading and writing: a
// writer's open never blocks, and the reader never meets end of file, which kqueue can miss on a
// FIFO on macOS.
func openSignals(path string) (*signals, error) {
	if err := mkfifo(path); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	s := &signals{file: f, seen: make(chan signal, 64)}
	go func() {
		for lines := bufio.NewScanner(f); lines.Scan(); {
			s.seen <- signal{lines.Text(), time.Now()}
		}
	}()
	return s, nil
}

// next returns a signal no earlier process was given.
func (s *signals) next(op string) string {
	s.n++
	return fmt.Sprintf("%s-%d", op, s.n)
}

// until starts a command and returns how long it took for the signal want to arrive, and what the
// command wrote to standard error. Any other signal, or one from before the command started, is an
// error, and so is a command that fails.
func (s *signals) until(c *exec.Cmd, want string) (time.Duration, string, error) {
	what := "aw " + strings.Join(c.Args[1:], " ")
	select {
	case got := <-s.seen:
		return 0, "", fmt.Errorf("%s: signal %q arrived before the command started, so nothing was measured", what, got.text)
	default:
	}
	var errOut bytes.Buffer
	c.Stderr = &errOut
	c.WaitDelay = 2 * time.Second
	start := time.Now()
	if err := c.Start(); err != nil {
		return 0, "", fmt.Errorf("%s: %w", what, err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	exited := false
	fail := func(format string, args ...any) (time.Duration, string, error) {
		if !exited {
			_ = c.Process.Kill()
			<-done
		}
		return 0, "", fmt.Errorf("%s: %s\n%s", what, fmt.Sprintf(format, args...), errOut.String())
	}
	var d time.Duration
	timeout := time.After(signalTimeout)
	for signalled := false; !signalled || !exited; {
		select {
		case got := <-s.seen:
			switch {
			case signalled:
				return fail("signal %q arrived after %q, which ends the measurement", got.text, want)
			case got.text != want:
				return fail("got signal %q, want %q: it belongs to another iteration or operation", got.text, want)
			case got.at.Before(start):
				return fail("signal %q arrived before the command started, so nothing was measured", want)
			}
			d, signalled = got.at.Sub(start), true
		case err := <-done:
			exited = true
			if err != nil {
				return fail("%v", err)
			}
		case <-timeout:
			return fail("signal %q or the command's exit did not come in %s", want, signalTimeout)
		}
	}
	return d, errOut.String(), nil
}

// withoutAW drops aw's own variables and any harness's session identity. The bench may itself run in
// a lane, through an aw command: with that lane's AW_LANE the fixture's owner would look like a lane,
// and with its session every aw attach would be one session, and would get the same lane.
func withoutAW(env []string) []string {
	var kept []string
	for _, e := range env {
		name, _, _ := strings.Cut(e, "=")
		switch name {
		case "CLAUDE_CODE_SESSION_ID", "CLAUDECODE", "CODEX_THREAD_ID", "GROK_SESSION_ID", "OPENCODE_SESSION_ID":
			continue
		}
		if !strings.HasPrefix(name, "AW_") {
			kept = append(kept, e)
		}
	}
	return kept
}
