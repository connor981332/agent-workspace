// Package subprocess runs a program to completion: docker, a forge's CLI, a database client, a
// multiplexer or a team's shell command. It is the one place that decides how such a run is bounded
// in time, what it keeps of the program's standard error, and how its failure reads, as gitx/run is
// for Git (plans/architecture.md, phase 3). Long-lived processes that aw supervises, and commands
// attached to the person's terminal, are started by procs and runners themselves.
package subprocess

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Cmd is one program to run.
type Cmd struct {
	Argv []string
	Dir  string
	// Env is added to this process's environment.
	Env []string
	// Environ, when set, is the program's whole environment instead, for a run that must not
	// inherit some of this process's variables.
	Environ []string
	Stdin   io.Reader
	// Stdout and Stderr, when set, receive that stream as it comes, for a person to read or for the
	// caller to watch; a stream sent elsewhere is not captured, so Output returns "" for standard
	// output and Error has no Stderr.
	Stdout, Stderr io.Writer
	// Timeout bounds the run; 0 leaves it to the context.
	Timeout time.Duration
	// WaitDelay is how long to wait for the output to close after the program exits, so that a
	// child it left behind cannot hold the run open; 0 waits as long as the output stays open.
	WaitDelay time.Duration
	// Combined captures standard error together with standard output, in the order written.
	Combined bool
}

// New is a Cmd for argv.
func New(argv ...string) Cmd { return Cmd{Argv: argv} }

// Error is a program that could not start or did not succeed.
type Error struct {
	Argv []string
	// Missing is a program that is not installed, or not on PATH.
	Missing bool
	// Exited is a program that ran and ended unsuccessfully, rather than one that could not start.
	Exited bool
	// Code is the exit status, or -1 when it did not exit on its own.
	Code int
	// Stderr is what the program wrote to standard error, trimmed.
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	if e.Stderr != "" {
		return fmt.Sprintf("%s: %v: %s", strings.Join(e.Argv[:min(len(e.Argv), 2)], " "), e.Err, e.Stderr)
	}
	return fmt.Sprintf("%s: %v", strings.Join(e.Argv[:min(len(e.Argv), 2)], " "), e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

// Detail is what best says why the program failed: its standard error, or else the error itself.
func (e *Error) Detail() string {
	if e.Stderr != "" {
		return e.Stderr
	}
	return e.Err.Error()
}

// Reason is what went wrong with a run, without the command: for an *Error, the error from
// os/exec, such as "exit status 1"; otherwise err itself.
func Reason(err error) error {
	var e *Error
	if errors.As(err, &e) {
		return e.Err
	}
	return err
}

// Tail is the end of text, at most n bytes, marked as cut when it is.
func Tail(text string, n int) string {
	text = strings.TrimSpace(text)
	if len(text) > n {
		return "…" + text[len(text)-n:]
	}
	return text
}

// Output runs the program and returns its standard output.
func (c Cmd) Output(ctx context.Context) (string, error) {
	if len(c.Argv) == 0 {
		return "", errors.New("subprocess: no program to run")
	}
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, c.Argv[0], c.Argv[1:]...)
	cmd.Dir, cmd.Stdin, cmd.WaitDelay = c.Dir, c.Stdin, c.WaitDelay
	switch {
	case c.Environ != nil:
		cmd.Env = append(append([]string(nil), c.Environ...), c.Env...)
	case len(c.Env) > 0:
		cmd.Env = append(os.Environ(), c.Env...)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if c.Combined {
		cmd.Stderr = &out
	}
	if c.Stdout != nil {
		cmd.Stdout = c.Stdout
	}
	if c.Stderr != nil {
		cmd.Stderr = c.Stderr
	}
	err := cmd.Run()
	if err == nil {
		return out.String(), nil
	}
	e := &Error{Argv: c.Argv, Code: -1, Stderr: strings.TrimSpace(errOut.String()), Err: err}
	var missing *exec.Error
	var exit *exec.ExitError
	switch {
	case errors.As(err, &missing):
		e.Missing = true
	case errors.As(err, &exit):
		e.Exited, e.Code = true, exit.ExitCode()
	}
	return out.String(), e
}

// Run runs the program, discarding what Output would return.
func (c Cmd) Run(ctx context.Context) error {
	_, err := c.Output(ctx)
	return err
}
