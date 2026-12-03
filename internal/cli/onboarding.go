package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/audit"
	"github.com/connor981332/agent-workspace/internal/broker"
	"github.com/connor981332/agent-workspace/internal/compose"
	"github.com/connor981332/agent-workspace/internal/config"
	gitrun "github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/harness/launch"
	"github.com/connor981332/agent-workspace/internal/inspect"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/lifecycle"
	"github.com/connor981332/agent-workspace/internal/sandbox"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

func scanProjects(ws *workspace.Workspace, c *config.Config) ([]*inspect.Project, error) {
	var out []*inspect.Project
	for _, name := range slices.Sorted(mapsKeys(c.Projects)) {
		dir := filepath.Join(ws.Owner, c.Projects[name].Directory)
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		pr := c.Projects[name]
		p, err := inspect.Scan(context.Background(), name, dir, pr.Directory, slices.Concat(pr.Secrets, pr.LocalFiles))
		if err != nil {
			return nil, err
		}
		p.DropAccepted(c.Projects[name].Accepted)
		out = append(out, p)
	}
	return out, nil
}

func newInspectCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "inspect",
		Short: "Report what lanes will need before anything is created: checkout hooks, local files, tools. It only reads",
		Args:  cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			ws, c, err := loadConfig()
			if err != nil {
				return err
			}
			projects, err := scanProjects(ws, c)
			if err != nil {
				return err
			}
			inspect.Preflight(cmd.Context(), ws.Owner, c, projects)
			unconfigured := unconfiguredRepos(ws.Owner, c)
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"projects": projects, "other_hooks": sandbox.OtherHooks(ws.Owner), "unconfigured": unconfigured,
					// What the workspace audit starts from: the configuration's last audit, what a program
					// can suggest, and what changed in aw since.
					"audited_with":    c.Workspace.AuditedWith,
					"suggestions":     audit.Suggest(cmd.Context(), ws.Owner, c, frameworkVersion()),
					"changelog_since": audit.Changelog(c.Workspace.AuditedWith)})
			}
			for _, h := range sandbox.OtherHooks(ws.Owner) {
				fmt.Fprintf(cmd.OutOrStdout(), "! a hook that is not aw's, which also runs in lanes: %s\n", ui.Clean(h))
			}
			for _, p := range projects {
				fmt.Fprintf(cmd.OutOrStdout(), "%s (%s): %s; %d environment variables, %d findings\n", p.Name, p.Directory, strings.Join(p.Stacks, ", "), len(p.EnvVars), len(p.Findings))
				for _, line := range p.PreflightLines() {
					fmt.Fprintf(cmd.OutOrStdout(), "  ! %s\n", ui.Clean(line))
				}
			}
			for _, name := range unconfigured {
				fmt.Fprintf(cmd.OutOrStdout(), "%s: a Git repository that is not a project yet → aw add project %s\n", ui.Clean(name), ui.Clean(name))
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the facts as JSON")
	return cmd
}

// unconfiguredRepos are the Git repositories directly in the workspace root that no project names,
// such as one cloned there before it was added.
func unconfiguredRepos(owner string, c *config.Config) []string {
	entries, err := os.ReadDir(owner)
	if err != nil {
		return nil
	}
	used := map[string]bool{}
	for _, p := range c.Projects {
		used[filepath.Clean(p.Directory)] = true
	}
	out := []string{}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") || used[name] {
			continue
		}
		if _, err := os.Stat(filepath.Join(owner, name, ".git")); err == nil {
			out = append(out, name)
		}
	}
	return out
}

func doctorProjects(cmd *cobra.Command, asJSON bool) error {
	ws, c, err := loadConfig()
	if err != nil {
		return err
	}
	projects, err := scanProjects(ws, c)
	if err != nil {
		return err
	}
	findings := []inspect.Finding{}
	for _, p := range projects {
		findings = append(findings, p.Findings...)
	}
	if asJSON {
		if err := writeJSON(cmd.OutOrStdout(), map[string]any{"findings": findings}); err != nil {
			return err
		}
	} else {
		for _, f := range findings {
			fmt.Fprintf(cmd.OutOrStdout(), "! %s %s:%d [%s]: %s → %s\n", f.Project, f.File, f.Line, f.Kind, ui.Clean(f.Message), ui.Clean(f.Fix))
		}
		if len(findings) == 0 {
			fmt.Fprintln(cmd.OutOrStdout(), "No project has anything that would collide in lanes, that a program can see.")
		}
	}
	if len(findings) > 0 {
		return &silentError{fmt.Errorf("%d findings", len(findings))}
	}
	return nil
}

func newOnboardCmd() *cobra.Command {
	var review, dropOtherHooks, inLane bool
	var harness string
	cmd := &cobra.Command{
		Use:   "onboard [--harness h] [--lane] [--without-other-hooks]",
		Short: "Set this workspace up, and have an agent design its configuration for you to review",
		Long: `The one command to start with. It runs everything aw setup does, reports what aw inspect finds, and
then starts a harness with the workspace-design skill. If setup or creating the lane fails, the agent
still starts, in the owner checkout with the failure in front of it, to fix it, skip it or ask you.

Nothing needs to be committed first. The agent is a pair session in the owner checkout, working with
you: its changes are there for you to review, and aw move-to-lane gives them a branch and a merge
request when you want one. With --lane it works in a lane of its own instead, when the workspace
repository has a commit to start from, and its result stays on the lane's branch for review; it may
run aw rehearse there without a permission prompt (aw adds that one rule to the lane's own
gitignored Claude Code settings, and it goes away with the lane).

With --lane, hooks that are not aw's are turned off in the onboarding lane when you pass
--without-other-hooks, because another system's guard can refuse everything in a lane. Your checkout
keeps them.

Hooks see your environment, so VARIABLE=value aw onboard reaches them. To keep a setting, put it in
workspace.toml under [projects.<name>.env].

To revisit a configuration that already exists, use aw audit.`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			if review {
				fmt.Fprintln(cmd.ErrOrStderr(), "aw onboard: --review is now aw audit, which also compares the configuration with what this aw can do. Starting it.")
				return startConfigAgent(cmd, auditAgent("", harness, dropOtherHooks, inLane))
			}
			return startConfigAgent(cmd, configAgent{
				name: "aw onboard", purpose: lanes.PurposeOnboard, harness: harness, dropOtherHooks: dropOtherHooks, lane: inLane,
				prompt: func(*workspace.Workspace, *config.Config) string {
					return "Use the aw-workspace-design skill to design this workspace, then stop and report."
				},
			})
		}),
	}
	cmd.Flags().BoolVar(&inLane, "lane", false, "start the agent in a lane of its own, to work alone, instead of as a pair session with you")
	cmd.Flags().BoolVar(&review, "review", false, "the same as aw audit, which replaces it")
	_ = cmd.Flags().MarkHidden("review")
	cmd.Flags().StringVar(&harness, "harness", "", "the harness to launch")
	cmd.Flags().BoolVar(&dropOtherHooks, "without-other-hooks", false, "turn off hooks that are not aw's in the onboarding lane")
	return cmd
}

// configAgent is an agent that works on the workspace's own configuration in a lane of its own:
// aw onboard's design, or aw audit's.
type configAgent struct {
	name           string // the command, for what it prints
	purpose        string // the lane's
	harness        string
	dropOtherHooks bool
	// lane starts the agent in a lane of its own (--lane), to work alone; otherwise it is a pair
	// session in the owner checkout, with the developer (docs/spec/sessions.md, "Routes").
	lane bool
	// prompt is the agent's task, from the configuration as setup left it.
	prompt func(ws *workspace.Workspace, c *config.Config) string
}

// startConfigAgent runs everything aw setup does, reports what aw inspect finds, and starts the
// agent as a pair session in the owner checkout, or with --lane in a lane of its own (in the owner
// checkout still, when there can be no lane). A failure in setup goes to the agent instead of
// ending the command.
func startConfigAgent(cmd *cobra.Command, a configAgent) error {
	errOut := cmd.ErrOrStderr()
	fmt.Fprintf(errOut, "%s: setting up this workspace, then starting an agent. On a large project this can take a few minutes, and progress is shown here.\n", a.name)
	ws, c, err := loadConfig()
	if err != nil {
		return err
	}
	// Whether a lane can be had is known before setup, which can take minutes: say so first.
	var full error
	if a.lane {
		full = noFreeLane(ws, c, a.purpose)
	}
	if full != nil {
		ui.NewOut(errOut).Warn("%s: no lane is free for this (%v). After setup, the agent starts in the owner checkout, as a pair session, to sort that out with you first.", a.name, full)
	}
	ui.NewOut(cmd.OutOrStdout()).Heading("Setting up the workspace")
	var output bytes.Buffer
	cmd.SetErr(io.MultiWriter(errOut, &output))
	setupErr := setupWorkspace(cmd, ws, c, a.harness, false, false)
	cmd.SetErr(errOut)
	if setupErr != nil {
		ui.NewOut(errOut).Warn("%s: setup did not finish (%v). The agent will start with this in front of it.", a.name, setupErr)
	}
	if fresh, err := config.Load(ws.Owner); err == nil {
		c = fresh
	}
	harness := a.harness
	if harness == "" {
		harness = c.User.Harness
	}
	steps := ui.NewOut(errOut)
	steps.Heading("What lanes will need")
	preflight := reportPreflight(cmd, ws, c, errOut)

	prompt := a.prompt(ws, c)
	if preflight != "" {
		prompt += "\n\nWhat aw inspect found before anything was created:\n" + preflight
	}
	if setupErr != nil {
		prompt += failureContext(setupErr, output.String())
	}
	if err := os.Chdir(ws.Owner); err != nil {
		return err
	}
	laneNote, ownerNote := "", ""
	if others := sandbox.OtherHooks(ws.Owner); len(others) > 0 {
		list := strings.Join(others, "\n")
		ownerNote = "\n\nThese hooks are not aw's, and they run in this checkout. If one refuses your tool calls, say so and ask the human to remove it:\n" + list
		switch {
		case !a.lane:
		case a.dropOtherHooks:
			fmt.Fprintf(errOut, "%s: turning off hooks that are not aw's, in the onboarding lane only, as asked. Your checkout keeps them:\n  %s\n", a.name, strings.Join(others, "\n  "))
			laneNote = "\n\nThese hooks are not aw's, and aw turned them off in this lane only. Decide whether the workspace should keep each one, and change the harness files on your branch to match:\n" + list
		default:
			fmt.Fprintf(errOut, "%s: these hooks are not aw's and they run in the lane too. If one refuses everything there, run %s --without-other-hooks:\n  %s\n", a.name, a.name, strings.Join(others, "\n  "))
			laneNote = "\n\nThese hooks are not aw's, and they run in this lane too:\n" + list
		}
	}
	m := app.For(ws, c).Lanes()
	var failed error
	steps.Heading("Starting the agent")
	canReview := m.CanReview(cmd.Context())
	if canReview && a.lane {
		fmt.Fprintf(errOut, "%s: letting this lane's agent run %s without asking, in this lane only, so that it can test its own proposal in a throwaway copy\n", a.name, sandbox.RehearseCommand)
	}
	switch {
	case !canReview:
		prompt += ownerNote + "\n\nThis workspace is not in a Git repository with a commit, so there is no lane branch to review: you are a pair session in the owner checkout. Leave your changes there, and report them."
	case !a.lane:
		prompt += ownerNote + "\n\nYou are a pair session in the owner checkout, working with the developer, who is here: make the agreed changes here, and they review the diff. If they want the work on a branch with a merge request, bin/aw move-to-lane \"<purpose>\" moves it to a lane of its own."
	default:
		if full = noFreeLane(ws, c, a.purpose); full != nil {
			failed = full
		} else if failed = startLaneSession(cmd, a.purpose, harness, "", "", nil, muxNever, a.dropOtherHooks, true, launch.PromptArgs(harness, prompt+laneNote)); failed == nil {
			return nil
		}
		fmt.Fprintf(errOut, "%s: no lane could be created (%v). Starting the agent in the owner checkout to work on that.\n", a.name, failed)
		prompt += ownerNote + failureContext(failed, "") + "\n\nNo lane could be created, so you are a pair session in the owner checkout. Fix what stops lanes first, then carry on."
	}
	w, err := openForWrite()
	if err != nil {
		return err
	}
	defer w.Close()
	if failed != nil || setupErr != nil {
		offerDelegation(cmd, w, setupErr, failed)
	}
	return startPairSession(cmd, w, harness, false, launch.PromptArgs(harness, prompt))
}

const maxFailureOutput = 4 << 10

// failureContext hands the agent a failure, so nobody has to copy it across by hand.
func failureContext(err error, output string) string {
	text := "\n\nSomething failed before you started, in aw's deterministic setup:\n" + ui.CleanLines(err.Error(), "  ")
	if output = strings.TrimSpace(output); output != "" {
		if len(output) > maxFailureOutput {
			output = "…" + output[len(output)-maxFailureOutput:]
		}
		text += "\n\nWhat aw printed:\n" + output
	}
	return text + "\n\nLook into this yourself first: read the logs it names, and use bin/aw doctor and bin/aw inspect --json. Decide for each problem whether to fix it, skip it or ask the human, and do not ask the human to copy output or commands for you."
}

// offerDelegation lets the agent run aw's maintenance commands while it works on a failure, if the
// human says so. The question says what failed and what the hour is for: without it, it reads like
// an offer to rerun the same failing setup.
func offerDelegation(cmd *cobra.Command, w *app.App, setupErr, laneErr error) {
	var why []string
	if setupErr != nil {
		why = append(why, "Setup did not finish: "+ui.FirstLine(setupErr.Error())+".")
	}
	if laneErr != nil {
		why = append(why, "No lane could be created: "+ui.FirstLine(laneErr.Error())+".")
	}
	what := "The agent will look into this with you. Let it run aw setup, aw sweep --apply and aw park for the next hour, to try its fixes?"
	for _, line := range why {
		fmt.Fprintln(cmd.ErrOrStderr(), ui.Clean(line))
	}
	if !confirm(cmd.InOrStdin(), cmd.ErrOrStderr(), what) {
		return
	}
	if err := w.Store.Write(cmd.Context(), func(tx *sql.Tx) error { _, err := state.Grant(tx, time.Hour); return err }); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "aw: warning: the delegation was not granted: %v\n", err)
		return
	}
	fmt.Fprintln(cmd.ErrOrStderr(), "aw: delegated maintenance for one hour. aw delegate --revoke ends it.")
}

// reportPreflight prints what lanes will need and do not have, and returns it for the agent.
func reportPreflight(cmd *cobra.Command, ws *workspace.Workspace, c *config.Config, out io.Writer) string {
	o := ui.NewOut(out)
	step := o.Step("checking the projects for what lanes will need")
	projects, err := scanProjects(ws, c)
	if err != nil {
		step.Fail(err.Error())
		return ""
	}
	inspect.Preflight(cmd.Context(), ws.Owner, c, projects)
	// The findings are the agent's to go through with the person: they go into its prompt in full,
	// and the person is told how many there are and where, rather than shown a wall of file names.
	var b strings.Builder
	var where []string
	n := 0
	for _, p := range projects {
		lines := p.PreflightLines()
		for _, line := range lines {
			fmt.Fprintf(&b, "%s: %s\n", p.Name, line)
		}
		if len(lines) > 0 {
			n += len(lines)
			where = append(where, p.Name)
		}
	}
	switch n {
	case 0:
		step.Done("nothing found")
	default:
		step.Done(fmt.Sprintf("%d finding%s in %s, for the agent to go through with you (aw inspect shows them)", n, ui.Plural(n), strings.Join(where, ", ")))
	}
	return strings.TrimRight(b.String(), "\n")
}

func newAddProjectCmd() *cobra.Command {
	var directory string
	var noClone bool
	cmd := &cobra.Command{
		Use:   "project <alias> [repo-url]",
		Short: "Add a project repository to this workspace",
		Long: `Add a project repository to this workspace: a [projects.<alias>] table in workspace.toml, its
directory in .gitignore, and, in the owner checkout, the clone and its Git hooks.

In a lane, it changes the lane's own workspace.toml and .gitignore, for a merge request like any
other change to the workspace; an agent may do this. The clone and hooks follow when the human runs
aw setup after the merge.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			ws, c, err := loadConfig()
			if err != nil {
				return err
			}
			inLane := ws.LaneRoot != ""
			if why := unguardedAgent(); why != "" && !inLane {
				return &commandError{fmt.Errorf("aw add project is only for the human in the owner checkout, and this looks like an agent session (%s) → run it from your lane, which changes the lane's workspace.toml for review, or ask the human", why)}
			}
			root := ws.Owner
			if inLane {
				root = ws.ConfigDir()
				if c, err = config.Load(root); err != nil {
					return fmt.Errorf("this lane's workspace.toml is invalid, so nothing was changed: %w", err)
				}
			}
			alias := args[0]
			if _, exists := c.Projects[alias]; exists {
				return fmt.Errorf("the workspace already has a project named %s", alias)
			}
			dir := directory
			if dir == "" {
				dir = alias
			}
			url := ""
			if len(args) == 2 {
				url = args[1]
			}
			if !noClone && url == "" {
				return &usageError{fmt.Errorf("give the repository's URL, or pass --no-clone")}
			}
			path := filepath.Join(root, config.TeamFile)
			before, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			text := fmt.Sprintf("\n[projects.%s]\n", alias)
			if dir != alias {
				text += fmt.Sprintf("directory = %q\n", dir)
			}
			if url != "" {
				text += fmt.Sprintf("repo = %q\n", url)
			}
			if err := os.WriteFile(path, append(bytes.Clone(before), text...), 0o644); err != nil {
				return err
			}
			c2, err := config.Load(root)
			if err != nil {
				os.WriteFile(path, before, 0o644)
				return fmt.Errorf("%q cannot be a project name, so nothing was changed: %w", alias, err)
			}
			if dir != "." {
				if _, err := app.EnsureIgnored(filepath.Join(root, ".gitignore"), []string{"/" + dir}); err != nil {
					return err
				}
			}
			out := cmd.OutOrStdout()
			if inLane {
				fmt.Fprintf(out, "Added project %s to this lane's workspace.toml and .gitignore. Next: fill in its servers and install, commit, and open a merge request; after it is merged, the human runs aw setup, which clones it and installs its Git hooks.\n", alias)
				return nil
			}
			if !noClone {
				if err := cloneProjects(cmd.Context(), ws.Owner, c2, out, cmd.ErrOrStderr()); err != nil {
					return err
				}
				if _, err := app.InstallGitHooks(cmd.Context(), ws.Owner, c2); err != nil {
					return err
				}
			}
			if _, err := compose.Apply(cmd.Context(), ws.Owner, c2.Workspace.Name, c2.Workspace.Namespace); err != nil {
				return err
			}
			fmt.Fprintf(out, "Added project %s. Next: fill in its servers and install in workspace.toml, run aw doctor --projects, and commit.\n", alias)
			return nil
		}),
	}
	cmd.Flags().StringVar(&directory, "directory", "", "where the repository lives (default: the alias)")
	cmd.Flags().BoolVar(&noClone, "no-clone", false, "do not clone it now")
	return cmd
}

// collisionKey matches the variables that must differ between two lanes.
var collisionKey = regexp.MustCompile(`^AW_HOSTNAME$|^AW_PORT_|DATABASE|_DB_|REDIS|BUCKET|^PORT$|_URL$`)

type rehearsal struct {
	exe, owner string
	collisions []string
	projects   map[string]*config.Project // the workspace's projects
	repos      []string                   // the owner checkout's repositories
	// progress is where a step that waits on the human says so while the rehearsal runs, and
	// lanes names each lane's root, for those lines.
	progress io.Writer
	lanes    map[string]string
	mu       sync.Mutex
}

func (r *rehearsal) aw(ctx context.Context, dir string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, r.exe, args...)
	c.Dir = dir
	// The rehearsal's lanes are nobody's session: with the caller's identity, attach would return
	// the caller's lane for both claims, and the hook would move the caller onto it.
	c.Env = rehearsalEnv(r.exe, dir)
	var buf, errBuf bytes.Buffer
	c.Stdout, c.Stderr = &buf, &errBuf
	if r.progress != nil {
		// A setup waiting on the human, such as for a prerequisite, says so at once (#110): the
		// rest of what the step prints is only shown if it fails.
		w := &waitingLines{r: r, lane: r.lanes[dir]}
		if w.lane == "" {
			w.lane = filepath.Base(dir)
		}
		c.Stderr = io.MultiWriter(&errBuf, w)
	}
	if err := c.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return buf.String(), fmt.Errorf("%s: stopped by the rehearsal's time limit (%s), so its own output may be cut short", strings.Join(args, " "), rehearsalLimit)
		}
		return buf.String(), &awError{text: fmt.Sprintf("%s: %s", strings.Join(args, " "), strings.TrimSpace(errBuf.String())), code: c.ProcessState.ExitCode()}
	}
	return buf.String(), nil
}

// awError is an aw command the rehearsal ran that failed: what it said, and its exit status, so
// that a decision reads the status rather than the text.
type awError struct {
	text string
	code int
}

func (e *awError) Error() string { return e.text }

// rehearsalLimit bounds a rehearsal, waits on the human included.
const rehearsalLimit = 20 * time.Minute

// waitingLines passes on, as they come, the lines of a step's output that say it waits on the human.
type waitingLines struct {
	r    *rehearsal
	lane string
	part []byte
}

func (w *waitingLines) Write(p []byte) (int, error) {
	w.part = append(w.part, p...)
	for {
		i := bytes.IndexByte(w.part, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := strings.TrimPrefix(string(w.part[:i]), "aw: ")
		w.part = w.part[i+1:]
		if strings.Contains(line, "waiting on you") {
			w.r.mu.Lock()
			fmt.Fprintf(w.r.progress, "aw: lane %s: %s\n", ui.Clean(w.lane), ui.Clean(line))
			w.r.mu.Unlock()
		}
	}
}

// serveOne starts a resource in one lane and stops it again.
func (r *rehearsal) serveOne(ctx context.Context, name string, l laneRun, root func(laneRun) string) {
	if _, err := r.aw(ctx, root(l), "serve", name); err != nil {
		r.collide("resource %s did not start in lane %s: %v", name, l.name, err)
	}
	r.aw(ctx, root(l), "stop", name)
}

func (r *rehearsal) collide(format string, args ...any) {
	r.collisions = append(r.collisions, fmt.Sprintf(format, args...))
}

func parseEnv(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			out[k] = v
		}
	}
	return out
}

func newRehearseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rehearse [lane]",
		Short: "Create two lanes at once, start their servers, check they do not collide, and clean up",
		Long: `Create two lanes at the same time, run their setup and start their servers, then check that the lanes
do not collide: ports, hostnames and data must differ, and nothing may be written into the owner
checkout. Each project's smoke command runs if it has one, and each repository's own post-checkout
hook is timed. One lane is then recycled and claimed again from the pool, as real lanes are; a lane
sweep would keep is reported. Both lanes are then torn down, and aw confirms that nothing is left
behind.

With a lane, or from inside one, it rehearses that lane's proposal as the lane has it now, committed
or not, in a throwaway copy of the workspace with its own name, ports and containers. Your checkout,
containers and configuration are not touched, and the copy is removed afterwards. The agent onboarding
a workspace may do this for its own lane.`,
		Args: cobra.MaximumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			ctx, stop := context.WithTimeout(cmd.Context(), rehearsalLimit)
			defer stop()
			ws, c, err := loadConfig()
			if err != nil {
				return err
			}
			if len(args) == 1 || ws.LaneRoot != "" {
				return rehearseLane(cmd, args)
			}
			if why := unguardedAgent(); why != "" {
				return fmt.Errorf("aw rehearse in the owner checkout is only for the human, and this looks like an agent session (%s) → from your own onboarding lane, run bin/aw rehearse", why)
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			r := &rehearsal{exe: exe, owner: ws.Owner, projects: c.Projects, repos: app.OwnerRepos(ws, c), progress: cmd.ErrOrStderr(), lanes: map[string]string{}}
			out := cmd.OutOrStdout()
			repos := r.repos
			snapshot := func() []string { return ownerStatus(ctx, repos) }
			before := snapshot()
			projects, err := scanProjects(ws, c)
			if err != nil {
				return err
			}
			for _, p := range projects {
				for _, f := range p.Findings {
					if f.Kind == "hardcoded-port" || f.Kind == "fixed-database" || f.Kind == "fixed-redis" {
						r.collide("%s %s:%d: %s", f.Project, f.File, f.Line, f.Message)
					}
				}
			}
			names := []string{"rehearse first", "rehearse second"}
			done := make(chan laneRun, 2)
			for _, purpose := range names {
				go func() {
					text, err := r.aw(ctx, ws.Owner, "attach", purpose, "--json")
					var claim struct {
						Dir  string `json:"lane"`
						Name string `json:"name"`
					}
					if err == nil {
						err = json.Unmarshal([]byte(text), &claim)
					}
					done <- laneRun{claim.Name, claim.Dir, err}
				}()
			}
			var lanesMade []laneRun
			var failed error
			for range names {
				l := <-done
				if l.err != nil {
					failed = l.err
					continue
				}
				if slices.ContainsFunc(lanesMade, func(m laneRun) bool { return m.dir == l.dir || m.name == l.name }) {
					failed = fmt.Errorf("both claims returned lane %s, so the two lanes could not be compared → run aw rehearse from a terminal that is not an agent session, and report this as a bug in aw", ui.Clean(l.name))
					continue
				}
				lanesMade = append(lanesMade, l)
			}
			err = failed
			if err == nil {
				err = r.exercise(ctx, ws, c, lanesMade, out)
			}
			if err == nil {
				r.checkoutHookTimes(ws, c, lanesMade, out)
				// A lane is recycled and claimed again, as the warm pool does, so that what only
				// recycling runs (switching each worktree, the reset hooks, the checkout hooks
				// in a reused lane) is tried before a real lane meets it.
				var warm laneRun
				if warm, err = r.recycle(ctx, ws, lanesMade[0], out); err == nil {
					lanesMade[0] = warm
				}
			}
			fmt.Fprintln(out, "Tearing down the two lanes.")
			tctx := ctx
			if ctx.Err() != nil {
				// The time limit was reached: the lanes are still removed, within a limit of their own,
				// rather than left behind with steps cut short.
				fmt.Fprintf(cmd.ErrOrStderr(), "aw: the rehearsal reached its time limit (%s); removing its lanes\n", rehearsalLimit)
				var cancel context.CancelFunc
				tctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
				defer cancel()
			}
			if terr := r.teardown(tctx, ws, c, lanesMade); terr != nil {
				r.collide("left behind: %v", terr)
			}
			if changed := statusChanges(before, snapshot()); len(changed) > 0 {
				where := "the owner checkout"
				if workspace.IsRehearsal(ws.Owner) {
					where = "its throwaway copy's own checkout, not yours"
				}
				r.collide("the rehearsal wrote into %s: %s", where, strings.Join(changed, ", "))
			}
			for _, x := range r.collisions {
				fmt.Fprintf(cmd.ErrOrStderr(), "collision: %s\n", ui.Clean(x))
			}
			if err != nil {
				return err
			}
			if len(r.collisions) > 0 {
				return &silentError{fmt.Errorf("%d collisions", len(r.collisions))}
			}
			fmt.Fprintln(out, "The rehearsal passed: the lanes did not collide, and nothing is left behind.")
			return nil
		}),
	}
}

// rehearseLane rehearses a lane's proposal in a throwaway copy of the workspace.
func rehearseLane(cmd *cobra.Command, args []string) error {
	m, done, err := openForRead()
	if err != nil {
		return err
	}
	defer done()
	if m.Store == nil {
		return errors.New("this workspace has no lanes yet → aw new starts one")
	}
	var l state.Lane
	if len(args) == 1 {
		l, err = m.Resolve(args[0])
	} else {
		l, err = laneArg(m, nil)
	}
	if err != nil {
		return err
	}
	if why := unguardedAgent(); why != "" && (m.CallerLane() != l.Number || !lanes.IsOnboarding(l)) {
		return fmt.Errorf("an agent may only rehearse its own onboarding lane, and this looks like an agent session (%s) → ask the human to run aw rehearse %s", why, ui.Clean(l.Name))
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	fmt.Fprintf(out, "Rehearsing lane %s in a throwaway copy of the workspace. Your checkout and containers are not touched.\n", ui.Clean(l.Name))
	copied, err := m.BuildRehearsal(ctx, l, randomHex(4), func(line string) { fmt.Fprintln(errOut, "aw: "+line) })
	if copied != nil {
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			if err := destroyRehearsal(cleanup, copied, errOut); err != nil {
				fmt.Fprintf(errOut, "aw: warning: the throwaway copy was not fully removed: %v\n", err)
			}
		}()
	}
	if err != nil {
		return err
	}
	realRepos := app.OwnerRepos(m.WS, m.Cfg)
	realBefore := ownerStatus(ctx, realRepos)
	copied.Started = true
	env := rehearsalEnv(exe, copied.Owner)
	infra := app.InfraOf(&workspace.Workspace{Owner: copied.Owner}, copied.Cfg)
	if infra.Configured() {
		c := exec.CommandContext(ctx, exe, "infra", "up")
		c.Dir, c.Env, c.Stdout, c.Stderr = copied.Owner, env, errOut, errOut
		if err := c.Run(); err != nil {
			return fmt.Errorf("the proposal's shared infrastructure did not start: %w", err)
		}
	}
	c := exec.CommandContext(ctx, exe, "rehearse")
	c.Dir, c.Env, c.Stdout, c.Stderr = copied.Owner, env, out, errOut
	failed := c.Run()
	if changed := statusChanges(realBefore, ownerStatus(ctx, realRepos)); len(changed) > 0 {
		fmt.Fprintf(errOut, "aw: warning: your real checkout changed during the rehearsal (you may have changed it yourself): %s\n", ui.Clean(strings.Join(changed, ", ")))
	}
	if failed != nil {
		return &silentError{fmt.Errorf("the rehearsal of lane %s failed: %w", l.Name, failed)}
	}
	return nil
}

// rehearsalEnv runs aw in the copy as nobody's session, with this very binary.
func rehearsalEnv(exe, dir string) []string {
	drop := []string{"AW_SESSION=", "AW_SESSION_PID=", "AW_TOOL_PATH=", "AW_LAUNCHED=", "PWD="}
	for _, e := range harnessEnv {
		drop = append(drop, e.env+"=")
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return slices.ContainsFunc(drop, func(p string) bool { return strings.HasPrefix(kv, p) })
	})
	return append(env, "AW_LAUNCHED=1", "AW_TOOL_PATH="+exe, "PWD="+dir)
}

// destroyRehearsal removes everything the copy made: its containers, infrastructure and files.
func destroyRehearsal(ctx context.Context, r *lanes.Rehearsal, out io.Writer) error {
	var errs []error
	ws := &workspace.Workspace{Owner: r.Owner}
	if r.Cfg != nil && r.Started {
		for _, name := range slices.Sorted(mapsKeys(r.Cfg.Projects)) {
			if r.Cfg.Projects[name].Runner != "devcontainer" {
				continue
			}
			d, err := app.DevcontainerIn(ws, r.Cfg, name)
			if err == nil {
				err = d.Destroy(ctx)
			}
			errs = append(errs, err)
		}
		if infra := app.InfraOf(ws, r.Cfg); infra.Configured() {
			errs = append(errs, infra.Destroy(ctx, out))
		}
	}
	errs = append(errs, r.Remove())
	return errors.Join(errs...)
}

// ownerStatus is what is uncommitted in each repository, one entry per file.
func ownerStatus(ctx context.Context, repos []string) []string {
	var out []string
	for _, dir := range repos {
		text, _ := gitrun.In(dir).Run(ctx, append([]string{"status", "--porcelain", "-uall", "--"}, app.NotLanes...)...)
		for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
			if line != "" {
				out = append(out, filepath.Base(dir)+": "+line)
			}
		}
	}
	return out
}

// statusChanges lists what appeared, changed state or went away between two statuses.
func statusChanges(before, after []string) []string {
	var out []string
	for _, l := range after {
		if !slices.Contains(before, l) {
			out = append(out, l)
		}
	}
	for _, l := range before {
		if !slices.Contains(after, l) {
			out = append(out, "no longer: "+l)
		}
	}
	return out
}

type laneRun struct {
	name, dir string
	err       error
}

// exercise sets up both lanes, starts their servers, and compares what they got.
func (r *rehearsal) exercise(ctx context.Context, ws *workspace.Workspace, c *config.Config, lanesMade []laneRun, out io.Writer) error {
	fmt.Fprintf(out, "Claimed lanes %s and %s.\n", lanesMade[0].name, lanesMade[1].name)
	root := func(l laneRun) string { return filepath.Join(ws.Owner, ".worktrees", l.dir) }
	for _, l := range lanesMade {
		r.lanes[root(l)] = l.name
	}
	envs := map[string][2]map[string]string{}
	for _, name := range slices.Sorted(mapsKeys(c.Projects)) {
		var pair [2]map[string]string
		for i, l := range lanesMade {
			text, err := r.aw(ctx, root(l), "run", name, "env")
			if err != nil {
				return fmt.Errorf("setting up lane %s: %w", l.name, err)
			}
			pair[i] = parseEnv(text)
		}
		envs[name] = pair
		if smoke := c.Projects[name].Smoke; smoke != "" {
			for _, l := range lanesMade {
				if _, err := r.aw(ctx, root(l), "run", name, "sh", "-c", smoke); err != nil {
					r.collide("%s's smoke command failed in lane %s: %v", name, l.name, err)
				}
			}
		}
	}
	rs := map[string]int{}
	for name, res := range c.Resources {
		if res.Kind == "process" {
			rs[name] = res.Capacity
		}
	}
	if c.Lanes.ServerCapacity > 0 && implicitServers(c) {
		rs["servers"] = c.Lanes.ServerCapacity
	}
	b := broker.ForConfig(c)
	for _, name := range slices.Sorted(mapsKeys(rs)) {
		free := rs[name]
		if res, err := b.Lookup(name); err == nil {
			if port, busy := b.OwnerServer(res); busy {
				free-- // the owner's own server holds a seat, as owner_counts says it should
				if free < 2 {
					fmt.Fprintf(out, "Skipped resource %s: your own server on port %d holds 1 of its %d seats, so the two lanes cannot both be served → stop it and rerun aw rehearse to test them side by side.\n", name, port, rs[name])
					r.serveOne(ctx, name, lanesMade[0], root)
					continue
				}
			}
		}
		if free >= 2 {
			for _, l := range lanesMade {
				if _, err := r.aw(ctx, root(l), "serve", name); err != nil {
					hint := " (a fixed port?)"
					if ae := (*awError)(nil); errors.As(err, &ae) && ae.code == ExitQueued {
						hint = " (it was queued: something else holds the seats)"
					}
					r.collide("resource %s did not start in lane %s%s: %v", name, l.name, hint, err)
				}
			}
			for _, l := range lanesMade {
				r.aw(ctx, root(l), "stop", name)
			}
		} else {
			for _, l := range lanesMade {
				r.serveOne(ctx, name, l, root)
			}
		}
	}
	for _, name := range slices.Sorted(mapsKeys(envs)) {
		a, b := envs[name][0], envs[name][1]
		for _, key := range slices.Sorted(mapsKeys(a)) {
			// A value both inherited from this shell is not something the lanes were given.
			if collisionKey.MatchString(key) && a[key] != "" && a[key] == b[key] && a[key] != os.Getenv(key) {
				r.collide("%s: both lanes have %s=%s", name, key, a[key])
			}
		}
	}
	return nil
}

func implicitServers(c *config.Config) bool {
	claimed := map[string]bool{}
	for _, r := range c.Resources {
		for _, s := range r.Servers {
			claimed[s] = true
		}
	}
	for name, p := range c.Projects {
		for s := range p.Servers {
			if !claimed[name+"."+s] {
				return true
			}
		}
	}
	return false
}

// teardown removes the two lanes and what they made, and confirms that nothing is left. Whatever a
// lane's setup wrote is committed first, because aw discard rightly refuses to lose uncommitted work.
func (r *rehearsal) teardown(ctx context.Context, ws *workspace.Workspace, c *config.Config, made []laneRun) error {
	dir, err := ws.StateDir()
	if err != nil {
		return err
	}
	var left []string
	for _, l := range made {
		root := filepath.Join(ws.Owner, ".worktrees", l.dir)
		worktrees := []string{root}
		branch := c.Lanes.BranchPrefix + l.name
		for _, name := range slices.Sorted(mapsKeys(c.Projects)) {
			p := c.Projects[name]
			if p.Directory != "." && p.Lanes != "shared" {
				worktrees = append(worktrees, filepath.Join(ws.Owner, p.Directory, ".worktrees", l.dir))
			}
		}
		for _, w := range worktrees {
			if _, err := os.Stat(w); err != nil {
				continue
			}
			g := gitrun.In(w)
			g.Run(ctx, "add", "-A")
			g.Run(ctx, "-c", "user.name=aw", "-c", "user.email=aw@localhost", "commit", "-q", "--no-verify", "-m", "rehearsal")
		}
		if _, err := r.aw(ctx, ws.Owner, "discard", l.name, "--yes"); err != nil {
			left = append(left, err.Error())
		}
		for _, w := range worktrees {
			if _, err := os.Stat(w); err == nil {
				left = append(left, w)
			}
		}
		for _, repo := range app.OwnerRepos(ws, c) {
			g := gitrun.In(repo)
			if ok, _ := g.OK(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); ok {
				g.Run(ctx, "branch", "-D", branch)
			}
			refs, _ := g.Run(ctx, "for-each-ref", "--format=%(refname)", "refs/aw/archive/"+l.name)
			for _, ref := range strings.Fields(refs) {
				g.Run(ctx, "update-ref", "-d", ref)
			}
		}
		s, err := state.Open(dir, state.ReadOnly)
		if err != nil {
			continue
		}
		if ls, err := state.LaneByName(s.DB(), l.name); err == nil && ls.State != state.LanePool {
			left = append(left, "lane "+l.name)
		}
		s.Close()
	}
	if len(left) > 0 {
		return errors.New(strings.Join(left, ", "))
	}
	return nil
}

// noFreeLane says why no lane can be claimed for purpose right now, or returns nil, also when the
// state cannot be read yet (before setup), since claiming then finds out by itself.
func noFreeLane(ws *workspace.Workspace, c *config.Config, purpose string) error {
	dir, err := ws.StateDir()
	if err != nil {
		return nil
	}
	s, err := state.Open(dir, state.ReadOnly)
	if err != nil {
		return nil
	}
	defer s.Close()
	return lanes.Full(s.DB(), c.Lanes.Max, purpose)
}

// slowCheckoutHook is how long a repository's own post-checkout hook may take in a lane before the
// rehearsal points out that every new lane pays for it.
const slowCheckoutHook = 30 * time.Second

// checkoutHookTimes says how long each project's own post-checkout hook took in the lanes, since
// every lane, new or recycled, runs it.
func (r *rehearsal) checkoutHookTimes(ws *workspace.Workspace, c *config.Config, made []laneRun, out io.Writer) {
	dir, err := ws.StateDir()
	if err != nil {
		return
	}
	s, err := state.Open(dir, state.ReadOnly)
	if err != nil {
		return
	}
	defer s.Close()
	longest := map[string]time.Duration{}
	for _, l := range made {
		ls, err := state.LaneByName(s.DB(), l.name)
		if err != nil {
			continue
		}
		steps, _ := state.Steps(s.DB(), ls.Number, ls.Generation)
		for _, st := range steps {
			if !strings.HasSuffix(st.Name, "."+lifecycle.PhaseCheckout) {
				continue
			}
			began, err1 := time.Parse(time.RFC3339Nano, st.Started)
			ended, err2 := time.Parse(time.RFC3339Nano, st.Ended)
			if err1 == nil && err2 == nil && ended.Sub(began) > longest[st.Name] {
				longest[st.Name] = ended.Sub(began)
			}
		}
	}
	for _, name := range slices.Sorted(mapsKeys(longest)) {
		d := longest[name].Round(time.Second)
		if longest[name] < time.Second {
			d = longest[name].Round(time.Millisecond)
		}
		fmt.Fprintf(out, "%s took %s in a lane; every new or recycled lane runs it.\n", name, d)
		if longest[name] >= slowCheckoutHook {
			project, _, _ := strings.Cut(name, ".")
			fmt.Fprintf(out, "  If lanes do not need it, post_checkout = \"skip\" under [projects.%s] turns it off.\n", project)
		}
	}
}

// recycle sends a rehearsal lane through the warm pool: its branches go back to the base, aw sweep
// recycles it, and a new claim takes it from the pool and sets it up again. A lane sweep would keep
// is a finding: real lanes like it would never be recycled. It returns the lane to tear down.
func (r *rehearsal) recycle(ctx context.Context, ws *workspace.Workspace, l laneRun, out io.Writer) (laneRun, error) {
	fmt.Fprintf(out, "Recycling lane %s and claiming it again from the pool.\n", l.name)
	root := filepath.Join(ws.Owner, ".worktrees", l.dir)
	if _, err := r.aw(ctx, root, "reset-branch"); err != nil {
		r.collide("lane %s could not be reset to its base for recycling: %v", l.name, err)
		return l, nil
	}
	text, err := r.aw(ctx, ws.Owner, "sweep", "--apply", l.name, "--json")
	var rep struct {
		Lanes []struct {
			Action, Reason, Result, Error string
		} `json:"lanes"`
	}
	if jerr := json.Unmarshal([]byte(text), &rep); jerr != nil || len(rep.Lanes) != 1 {
		r.collide("recycling lane %s failed: %v", l.name, err)
		return l, nil
	}
	// With the pool full, or [lanes] pool = 0, a proven-merged lane is removed instead: that it
	// was proven is what matters, and the new claim below makes a lane from scratch.
	d := rep.Lanes[0]
	switch {
	case d.Action != lanes.ActionRecycle && d.Action != lanes.ActionDestroy:
		r.collide("a lane like %s would never be recycled: %s", l.name, d.Reason)
		return l, nil
	case d.Result != "done":
		r.collide("recycling lane %s failed: %s", l.name, d.Error)
		return l, nil
	}
	r.dropArchives(ctx, ws, l.name)
	text, err = r.aw(ctx, ws.Owner, "attach", "rehearse warm", "--json")
	var claim struct {
		Dir      string `json:"lane"`
		Name     string `json:"name"`
		FromPool bool   `json:"from_pool"`
	}
	if err == nil {
		err = json.Unmarshal([]byte(text), &claim)
	}
	if err != nil {
		return laneRun{}, fmt.Errorf("claiming a lane from the pool after recycling: %w", err)
	}
	warm := laneRun{name: claim.Name, dir: claim.Dir}
	if d.Action == lanes.ActionRecycle && !claim.FromPool {
		r.collide("the recycled lane did not go back to the pool, so a new claim did not reuse it")
	}
	// aw run waits for the warm lane's setup, and fails if a step of it did.
	for _, name := range slices.Sorted(mapsKeys(r.projects)) {
		if _, err := r.aw(ctx, filepath.Join(ws.Owner, ".worktrees", warm.dir), "run", name, "true"); err != nil {
			r.collide("setting up a recycled lane failed: %v", err)
			break
		}
	}
	return warm, nil
}

// dropArchives removes what resetting a rehearsal lane archived: it was never anybody's work.
func (r *rehearsal) dropArchives(ctx context.Context, ws *workspace.Workspace, name string) {
	for _, repo := range r.repos {
		g := gitrun.In(repo)
		refs, _ := g.Run(ctx, "for-each-ref", "--format=%(refname)", "refs/aw/archive/"+name)
		for _, ref := range strings.Fields(refs) {
			g.Run(ctx, "update-ref", "-d", ref)
		}
	}
}
