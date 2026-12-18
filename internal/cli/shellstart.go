package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// shellStart is the hidden command a shell opened in a multiplexer's tab starts through. A harness
// records its own process at its first hook call; a shell has no hooks, so without this its session
// held the lane with no process aw could watch, and only a targeted detach released it after the
// shell had exited. It records this process, then becomes the shell: the PID stays the same, so the
// session ends exactly when the shell does.
const shellStart = "__shell"

// shellStartArgv is the argv that opens the shell at path through shellStart, or the shell itself
// when this binary cannot be found again (then the hold stays unobserved, as before).
func shellStartArgv(path string) []string {
	exe, err := os.Executable()
	if err != nil {
		return []string{path}
	}
	return []string{exe, shellStart, path}
}

func newShellStartCmd() *cobra.Command {
	return &cobra.Command{
		Use:    shellStart + " <shell>",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		// It never fails the person's shell: whatever goes wrong, the shell still starts, and the
		// session only stays unobserved.
		RunE: func(cmd *cobra.Command, args []string) error {
			env := os.Environ()
			if err := recordShellProcess(os.Getpid()); err != nil {
				ui.NewOut(cmd.ErrOrStderr()).Println("aw: note: " + problem.New(fmt.Sprintf("this shell's process is not recorded (%v), so aw cannot see it exit", err),
					"once it has exited, aw detach releases its lane").Text())
			} else {
				env = append(env, sessions.PIDVar+"="+strconv.Itoa(os.Getpid()))
			}
			return syscall.Exec(args[0], []string{args[0]}, env)
		},
	}
}

// recordShellProcess records pid as the process of the shell session AW_SESSION names. It only
// fills a session that is still active and has no process yet: one detached or interrupted
// meanwhile is not revived, and a recorded process is never replaced.
func recordShellProcess(pid int) error {
	harness, id, ok := sessions.FromEnv(os.Getenv)
	if !ok || harness != app.ShellHarness {
		return errors.New(sessions.Var + " does not name a shell session")
	}
	start, err := app.ProcessStart(pid)
	if err != nil {
		return err
	}
	w, err := openForWrite()
	if err != nil {
		return err
	}
	rec, err := state.SessionByHarnessID(w.Store.DB(), harness, id)
	dir := filepath.Dir(w.Store.Path())
	w.Close()
	if err != nil {
		return err
	}
	// RecordSessionIdentity writes nothing for a session that is no longer active. It never waits
	// for the database's lock, and a shell can wait a moment.
	for range 20 {
		if err = state.RecordSessionIdentity(dir, rec.ID, rec.HarnessSession, pid, start, false); err == nil {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}
