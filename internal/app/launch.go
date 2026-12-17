package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/connor981332/agent-workspace/internal/compose"
	"github.com/connor981332/agent-workspace/internal/config"
	gitrun "github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/harness/launch"
	"github.com/connor981332/agent-workspace/internal/mux"
	"github.com/connor981332/agent-workspace/internal/platform"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/runners"
	"github.com/connor981332/agent-workspace/internal/sandbox"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// InsideMux names the built-in multiplexer this terminal runs inside, if any.
func InsideMux() string {
	if os.Getenv("TMUX") != "" {
		return "tmux"
	}
	if os.Getenv("HC_TERMINAL_ID") != "" || platform.HarnessAncestor(os.Getpid(), "herdr") != 0 {
		return "herdr"
	}
	return ""
}

// HarnessPath finds the program to start for a harness: $SHELL for the shell.
func HarnessPath(harness string) (string, error) {
	if harness == ShellHarness {
		if sh := os.Getenv("SHELL"); sh != "" {
			if path, err := exec.LookPath(sh); err == nil {
				return path, nil
			}
		}
		return exec.LookPath("sh")
	}
	path, err := exec.LookPath(harness)
	if err != nil {
		return "", problem.Errorf("the harness %s is not installed (not on PATH)", harness).WithFix("install it, or choose another with --harness or [user] harness")
	}
	return path, nil
}

// Uncommitted names a lane's repositories that have uncommitted changes.
func Uncommitted(ctx context.Context, store *state.Store, lane int) []string {
	repos, err := state.LaneRepos(store.DB(), lane)
	if err != nil {
		return nil
	}
	var out []string
	for _, r := range repos {
		status, err := gitrun.In(r.Path).Run(ctx, "--no-optional-locks", "status", "--porcelain=v1")
		if err != nil {
			continue
		}
		if status = workspace.WithoutMaterialized(r.Path, status); status != "" {
			name := r.Project
			if name == "" {
				name = "the workspace repository"
			}
			out = append(out, name)
		}
	}
	return out
}

// ShellHarness stands for the user's own shell: aw new --shell and aw resume --shell set up the lane
// and hand it to a person, with no agent and no hooks (plans/agent-feedback.md, 3.2).
const ShellHarness = ui.ShellSession

// Installed reports whether a program is on PATH.
func Installed(program string) bool {
	_, err := exec.LookPath(program)
	return err == nil
}

// CheckMux says what is wrong with the multiplexer m before anything is claimed for it.
func CheckMux(m config.Multiplexer) error { return mux.Check(m) }

// OpenInMux starts argv in a new tab of the multiplexer m, named name, in dir, with env added. It
// returns where the tab went.
func OpenInMux(ctx context.Context, m config.Multiplexer, name, dir string, env, argv []string, background bool) (string, error) {
	// What marks this process, or the one that started the multiplexer's server, as an agent's session
	// is not the new session's: it would be taken for the one that started it.
	return mux.Open(ctx, m, mux.Launch{Name: name, Dir: dir, Unset: ui.SessionEnv(), Env: env, Argv: argv}, background)
}

// longPrompt is the longest prompt passed on a command line: tmux refuses a command of 16 KB, and
// quoting lengthens one.
const longPrompt = 6000

// BriefPrompt is the prompt to start a session with: the text itself or, when it is too long for a
// multiplexer's command line, a pointer to it in dir, the lane's own state directory.
func BriefPrompt(dir, text string) (string, error) {
	if len(text) <= longPrompt {
		return text, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "brief.md")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return "", err
	}
	return "Your instructions are in " + path + ". Read all of that file first, then carry them out.", nil
}

// HarnessArgs are the arguments to start a harness with: its sandbox's, for roots, then extra.
func HarnessArgs(harness string, roots, extra []string) []string {
	return append(launch.SandboxArgs(harness, roots), extra...)
}

// ResumeArgs are the arguments that resume a harness's session, and whether the harness can.
func ResumeArgs(harness, session string) ([]string, bool) { return launch.ResumeArgs(harness, session) }

// PromptArgs are the arguments that start a harness with an opening prompt.
func PromptArgs(harness, prompt string) []string { return launch.PromptArgs(harness, prompt) }

// ProcessStart is what tells a running process from a later one with the same PID.
func ProcessStart(pid int) (string, error) { return platform.SessionProcessIdentity(pid) }

// HarnessAncestor is the PID of the nearest ancestor of pid running the named harness, or 0.
func HarnessAncestor(pid int, harness string) int { return platform.HarnessAncestor(pid, harness) }

// Stdio is the streams an interactive command is attached to (runners.Stdio).
type Stdio = runners.Stdio

// Terminal is this process's own standard streams, for a command the person runs through aw.
func Terminal() Stdio { return Stdio{In: os.Stdin, Out: os.Stdout, Err: os.Stderr} }

// RunHost runs argv on the host, in dir, with env, attached to s, and returns its exit status.
func RunHost(dir string, env, argv []string, s Stdio) (int, error) {
	return runners.RunHost(dir, env, argv, s)
}

// HasAWHooks reports whether aw's hooks are installed in the owner checkout.
func HasAWHooks(owner string) bool { return sandbox.HasAWHooks(owner) }

// RandomHex is n random bytes, in hex: the made-up part of a session ID or a name.
func RandomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// OtherHooks names the hooks other tools have installed in the owner checkout's harness settings.
func OtherHooks(owner string) []string { return sandbox.OtherHooks(owner) }

// RehearseCommand is the command an onboarding lane's agent may run without asking.
const RehearseCommand = sandbox.RehearseCommand

// ApplyCompose writes the managed instruction files from the configuration, and returns what changed.
func ApplyCompose(ctx context.Context, ws *workspace.Workspace, c *config.Config) ([]compose.Result, error) {
	return compose.Apply(ctx, ws.Owner, c.Workspace.Name)
}
