package cli

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/harness/descriptor"
	"github.com/connor981332/agent-workspace/internal/lifecycle"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

var harnessWord = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// ensureIndividual creates the individual layer, asking for the default harness. A file that exists
// is the person's own, and is left alone.
func ensureIndividual(c *config.Config, harness string, in io.Reader, out *ui.Out) error {
	path := config.IndividualFile(c.Workspace.Namespace)
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	installed := slices.DeleteFunc(descriptor.Names(), func(h string) bool { return !app.Installed(h) })
	suggested := "claude"
	if len(installed) > 0 {
		suggested = installed[0]
	}
	if who, err := sessions.Identify(os.Getenv, "", ""); err == nil && who.Known() && harnessWord.MatchString(who.Harness) {
		suggested = who.Harness // the harness the person already uses here
	}
	if harness == "" {
		harness = suggested
		if canAsk(in) {
			if v := ui.Ask(in, out, fmt.Sprintf("Which harness should aw new start? Found: %s [%s]", strings.Join(installed, ", "), suggested)); v != "" {
				harness = v
			}
		}
	}
	if !harnessWord.MatchString(harness) {
		return fmt.Errorf("%q is not a harness name → name the harness's command, for example claude", harness)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	text := fmt.Sprintf("# Your own settings for this workspace. Git does not see this file.\n\n[user]\nharness = %q\n", harness)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return err
	}
	out.Printf("Wrote %s\n", ui.Clean(path))
	return nil
}

// reportSecrets says which secret files are missing: they are not in Git, so nothing else can.
func reportSecrets(owner string, c *config.Config, stderr *ui.Out) {
	for name, p := range c.Projects {
		for _, s := range p.Secrets {
			if _, err := os.Stat(filepath.Join(owner, p.Directory, s)); err != nil {
				stderr.Printf("warning: %s's secret file %s is missing, and lanes link it from the owner checkout → get it from your team, and put it at %s\n", name, ui.Clean(s), ui.Clean(filepath.Join(p.Directory, s)))
			}
		}
	}
}

// canAsk reports whether a person can answer a question here. An agent's tool call may have a
// terminal, and nobody at it.
func canAsk(in io.Reader) bool { return ui.Interactive(in) && !ui.Agent() }

// containersFlag is the answer to whether aw setup starts containers: the --containers flag's, or none.
type containersFlag struct{ answered, start bool }

func containersAnswer(cmd *cobra.Command) containersFlag {
	start, _ := cmd.Flags().GetBool("containers")
	return containersFlag{answered: cmd.Flags().Changed("containers"), start: start}
}

const containersUsage = "start the containers without asking; --containers=false leaves them"

// needsContainersAnswer stops a setup that would have to ask whether to start containers where
// nobody can answer, before it changes anything, and names the flag that answers it.
func needsContainersAnswer(cmd *cobra.Command, ws *workspace.Workspace, c *config.Config) error {
	if containersAnswer(cmd).answered || canAsk(cmd.InOrStdin()) {
		return nil
	}
	var what []string
	for _, name := range slices.Sorted(maps.Keys(c.Projects)) {
		if c.Projects[name].InContainer() {
			what = append(what, name+"'s container")
		}
	}
	if app.InfraOf(ws, c).Configured() {
		what = append(what, "the shared infrastructure")
	}
	if len(what) == 0 {
		return nil
	}
	return problem.Errorf("setup needs to know whether to start %s, and there is no terminal to ask at; nothing was changed", strings.Join(what, " and ")).
		WithFix(fmt.Sprintf("run %s --containers to start them, or %s --containers=false to leave them", cmd.CommandPath(), cmd.CommandPath()))
}

// pairSetupSession records the agent session that sets the workspace up as a pair session, and
// returns it as harness:id, or "". The human is there, setting the workspace up with it, and a harness
// may apply the hooks setup installs to this same session (Claude Code does, within seconds), which
// would otherwise stop it half way (docs/spec/trust.md, "Bootstrap"). It is only for a workspace that
// was not set up before, where the session was not held to anything yet.
func pairSetupSession(cmd *cobra.Command, ws *workspace.Workspace) (string, error) {
	dir, err := ws.StateDir()
	if err != nil {
		return "", err
	}
	s, err := state.Open(dir, state.ReadOnly)
	if err == nil {
		s.Close()
	}
	first := errors.Is(err, state.ErrNoState)
	if !first || ws.LaneRoot != "" || agentContext() == "" {
		return "", nil
	}
	who, err := sessions.Identify(os.Getenv, "", "")
	if err != nil || !who.Known() {
		return "", nil // a harness that does not say which session this is
	}
	w, err := openForWrite()
	if err != nil {
		return "", err
	}
	defer w.Close()
	rec := state.Session{Harness: who.Harness, HarnessSession: who.Session}
	if who.PID > 0 {
		if start, err := app.ProcessStart(who.PID); err == nil {
			rec.PID, rec.PIDStart = who.PID, start
		}
	}
	return who.Harness + ":" + who.Session, savePair(cmd.Context(), w.Store, rec)
}

// ownerInstallStamp compares the saved owner stamp with the current install inputs.
func ownerInstallStamp(stateDir, name string, p *config.Project, dir string) (path, want string, err error) {
	path = filepath.Join(stateDir, "owner", name+".install-stamp")
	want = lifecycle.InstallStamp(p.Install, p.InstallStamp, dir)
	have, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		err = errors.New("install stamp is missing")
	case err != nil:
		err = fmt.Errorf("cannot read install stamp: %w", err)
	case string(have) != want:
		err = errors.New("install stamp has changed")
	}
	return path, want, err
}

// installOwner installs dependencies in the owner checkout, skipping those whose stamp has not
// changed. A project in a container needs its container, which starts only if the human says so
// (R49). One failure does not stop the rest, and the first is returned.
func installOwner(cmd *cobra.Command, ws *workspace.Workspace, c *config.Config, containersChoice containersFlag, quiet bool) error {
	startContainers := containersChoice.start
	ask := !containersChoice.answered && canAsk(cmd.InOrStdin())
	ctx, out, errOut := cmd.Context(), ui.NewOut(cmd.OutOrStdout()), ui.NewOut(cmd.ErrOrStderr())
	if quiet {
		out = errOut
	}
	w, err := openForWrite()
	if err != nil {
		return err
	}
	defer w.Close()
	steps := ui.NewOut(out)
	defer steps.Close()
	// The run's own log holds every step and detail; the newest 50 runs, a week at most, are kept.
	runLog := steps.LogTo(filepath.Join(filepath.Dir(w.Store.Path()), "logs", "runs"), "setup", 50, 7*24*time.Hour)
	m := w.Lanes()
	var containers []string
	names := make([]string, 0, len(c.Projects))
	for name, p := range c.Projects {
		names = append(names, name)
		if p.InContainer() {
			containers = append(containers, name)
		}
	}
	slices.Sort(names)
	slices.Sort(containers)
	if len(containers) > 0 && ask {
		startContainers = ui.Confirm(cmd.InOrStdin(), out, fmt.Sprintf("Start the containers for %s now?", strings.Join(containers, ", ")))
	}
	stateDir := filepath.Dir(w.Store.Path())
	infra := app.InfraOf(ws, c)
	if infra.Configured() && len(containers) == 0 && ask {
		startContainers = ui.Confirm(cmd.InOrStdin(), out, "Start the shared infrastructure now?")
	}
	if infra.Configured() && startContainers {
		if err := infra.Up(ctx, errOut); err != nil {
			errOut.Printf("warning: the shared infrastructure did not start: %v\n", err)
		}
	}
	var first error
	fail := func(project string, err error) {
		errOut.Printf("warning: %s did not install: %v\n", project, err)
		if first == nil {
			first = fmt.Errorf("%s did not install: %w", project, err)
		}
	}
	for _, name := range names {
		p := c.Projects[name]
		inContainer := p.InContainer()
		if inContainer && startContainers {
			d, err := w.Devcontainer(name)
			if err == nil {
				_, err = d.Up(ctx, errOut)
			}
			if err != nil {
				fail(name, err)
				continue
			}
		}
		if p.Install == "" {
			continue
		}
		if inContainer && !startContainers {
			out.Printf("%s installs in its container, which is not started → run aw setup --containers when you want it\n", name)
			continue
		}
		where, err := m.LocateIn(0, name)
		if err != nil {
			fail(name, err)
			continue
		}
		stampPath, stamp, stampErr := ownerInstallStamp(stateDir, name, p, where.Dir)
		if stampErr == nil {
			continue
		}
		log := filepath.Join(stateDir, "owner", "logs", "setup", name+".install.log")
		env := append(append([]string{}, where.Env...), lifecycle.HookEnv(lifecycle.PhaseInstall, false)...)
		argv, err := w.HookInContainer(ctx, app.SetupLane{}, name, where.Dir, env, p.Install, log)
		if err != nil {
			fail(name, err)
			continue
		}
		step := steps.Step(name + ": installing dependencies")
		stop := followLog(steps, step, log)
		_, err = lifecycle.Exec(ctx, lifecycle.Command{Dir: where.Dir, Env: where.Env, Run: p.Install, Argv: argv, Log: log, Phase: lifecycle.PhaseInstall})
		stop()
		if err != nil {
			step.Fail(fmt.Sprintf("%v (full log: %s)", err, log))
			why := fmt.Sprintf("%v (full log: %s)", err, log)
			if t := lifecycle.Tail(log); t != "" {
				why += "\nThe end of its log:\n" + t
			}
			fail(name, errors.New(why))
			continue
		}
		step.Done("done")
		if err := os.WriteFile(stampPath, []byte(stamp), 0o600); err != nil {
			fail(name, err)
		}
	}
	if first != nil && runLog != "" {
		steps.Line("Everything this setup did is in %s.", runLog)
	}
	return first
}

// followLog shows, on a terminal, the last line a step's command wrote to its log, so that a long
// install shows what it is doing rather than a bare spinner. Elsewhere the step's own "still
// running" lines are enough, and the log has the rest.
func followLog(o *ui.Out, s *ui.Step, log string) (stop func()) {
	if !o.Live() {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if line := lastLine(log); line != "" {
					s.Detail(line)
				}
			}
		}
	}()
	return func() { close(done) }
}

// lastLine is the last non-empty line of a file, reading only its end.
func lastLine(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 4096)
	if info, err := f.Stat(); err == nil && info.Size() > int64(len(buf)) {
		f.Seek(info.Size()-int64(len(buf)), io.SeekStart)
	}
	n, _ := io.ReadFull(f, buf)
	lines := strings.Split(strings.TrimRight(string(buf[:n]), "\n\r "), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
