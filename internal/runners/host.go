// Package runners runs project commands: on the host (M2), or in a project's devcontainer (M6).
package runners

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/connor981332/agent-workspace/internal/gitx/gitenv"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// RunHost runs argv in dir with the extra environment, passing standard input, output and error
// through, and returns the exit status the caller should exit with. Signals sent to aw (SIGINT,
// SIGTERM, SIGHUP) are forwarded to the command; a command killed by a signal gives 128 plus the
// signal's number, as a shell would.
func RunHost(dir string, env, argv []string, s Stdio) (int, error) {
	if len(argv) == 0 {
		return 2, errors.New("no command to run")
	}
	childEnv := append(gitenv.Without(os.Environ()), env...)
	path, err := projectExecutable(dir, argv[0], childEnv)
	if err != nil {
		switch {
		case errors.Is(err, exec.ErrDot):
			return 126, problem.Errorf("%s: found through a relative PATH entry", argv[0]).WithFix("use an absolute PATH entry or an explicit executable path")
		case errors.Is(err, exec.ErrNotFound):
			return 127, problem.Errorf("%s: command not found", argv[0]).WithFix("check the project's PATH")
		case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			return 127, problem.Errorf("%s: command not found in project directory %q", argv[0], dir).WithFix("check the executable path")
		default:
			return 126, problem.Errorf("%s: cannot execute in project directory %q: %w", argv[0], dir, err).WithFix("check the executable and its permissions")
		}
	}
	return runHostCommand(path, dir, childEnv, argv[1:], s)
}

// projectExecutable uses explicit paths with LookPath to retain Go's permission checks
// without consulting or changing the caller's PATH.
func projectExecutable(dir, name string, env []string) (string, error) {
	switch name {
	case "", ".", "..":
		return "", exec.ErrNotFound
	}
	if filepath.IsAbs(name) {
		return exec.LookPath(name)
	}
	if !filepath.IsAbs(dir) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		dir = cwd + "/" + dir
	}
	if strings.Contains(name, "/") {
		// Let the OS resolve symlinks before any subsequent ".." components.
		return exec.LookPath(dir + "/" + name)
	}
	var path string
	for i := len(env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(env[i], "PATH="); ok {
			path = value
			break
		}
	}
	var unavailable error
	for _, entry := range filepath.SplitList(path) {
		relative := !filepath.IsAbs(entry)
		if relative {
			entry = dir + "/" + entry
		}
		candidate, err := exec.LookPath(entry + "/" + name)
		if err == nil {
			if relative {
				return "", exec.ErrDot
			}
			return candidate, nil
		}
		if unavailable == nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			// Keep the failure reason without exposing directories from PATH.
			var lookup *exec.Error
			if errors.As(err, &lookup) {
				err = lookup.Err
			}
			var file *os.PathError
			if errors.As(err, &file) {
				err = file.Err
			}
			unavailable = err
		}
	}
	if unavailable != nil {
		return "", unavailable
	}
	return "", exec.ErrNotFound
}

// The interactive Docker client is a host tool, located through the caller's PATH.
func runInteractiveDocker(dir string, env, args []string, s Stdio) (int, error) {
	path, err := exec.LookPath("docker")
	if err != nil {
		return 127, problem.New("docker: command not found", "check the command, or the project's PATH")
	}
	return runHostCommand(path, dir, append(gitenv.Without(os.Environ()), env...), args, s)
}

func runHostCommand(path, dir string, env, args []string, s Stdio) (int, error) {
	cmd := exec.Command(path, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s.In, s.Out, s.Err
	// Off a terminal the command gets its own process group, so that a signal reaches everything it
	// started. On a terminal it stays in the foreground group, so that it can read the terminal;
	// the terminal's own signals reach it anyway.
	ownGroup := !ui.Terminal(s.In)
	if ownGroup {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	if err := cmd.Start(); err != nil {
		return 126, err
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case s := <-sigs:
				sig := s.(syscall.Signal)
				if ownGroup {
					syscall.Kill(-cmd.Process.Pid, sig)
				} else {
					cmd.Process.Signal(sig)
				}
			case <-done:
				return
			}
		}
	}()
	err := cmd.Wait()
	close(done)
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil
		}
		return ee.ExitCode(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}
