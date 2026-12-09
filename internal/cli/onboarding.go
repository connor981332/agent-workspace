package cli

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/audit"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/inspect"
	"github.com/connor981332/agent-workspace/internal/lanes"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/sessions"
	"github.com/connor981332/agent-workspace/internal/shell"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

func newInspectCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "inspect",
		Short: "Report what lanes will need before anything is created: checkout hooks, local files, tools. It only reads",
		Args:  cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			stdout := ui.NewOut(cmd.OutOrStdout())
			ws, c, err := loadConfig()
			if err != nil {
				return err
			}
			projects, err := app.ScanProjects(ws, c)
			if err != nil {
				return err
			}
			inspect.Preflight(cmd.Context(), ws.Owner, c, projects)
			unconfigured := unconfiguredRepos(ws.Owner, c)
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), inspectJSON{Projects: projects, OtherHooks: app.OtherHooks(ws.Owner), Unconfigured: unconfigured, AuditedWith: c.Workspace.AuditedWith, Suggestions: audit.Suggest(cmd.Context(), ws.Owner, c, frameworkVersion()), ChangelogSince: audit.Changelog(c.Workspace.AuditedWith)})
			}
			for _, h := range app.OtherHooks(ws.Owner) {
				stdout.Printf("! a hook that is not aw's, which also runs in lanes: %s\n", ui.Clean(h))
			}
			for _, p := range projects {
				stdout.Printf("%s (%s): %s; %d environment variables, %d findings\n", p.Name, p.Directory, strings.Join(p.Stacks, ", "), len(p.EnvVars), len(p.Findings))
				for _, line := range p.PreflightLines() {
					stdout.Printf("  ! %s\n", ui.Clean(line))
				}
			}
			for _, name := range unconfigured {
				stdout.Printf("%s: a Git repository that is not a project yet → aw add project %s\n", ui.Clean(name), ui.Clean(name))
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
	stdout := ui.NewOut(cmd.OutOrStdout())
	ws, c, err := loadConfig()
	if err != nil {
		return err
	}
	projects, err := app.ScanProjects(ws, c)
	if err != nil {
		return err
	}
	findings := []inspect.Finding{}
	for _, p := range projects {
		findings = append(findings, p.Findings...)
	}
	if asJSON {
		if err := writeJSON(cmd.OutOrStdout(), doctorProjectsJSON{Findings: findings}); err != nil {
			return err
		}
	} else {
		for _, f := range findings {
			stdout.Printf("! %s %s:%d [%s]: %s → %s\n", f.Project, f.File, f.Line, f.Kind, ui.Clean(f.Message), ui.Clean(f.Fix))
		}
		if len(findings) == 0 {
			stdout.Println("No project has anything that would collide in lanes, that a program can see.")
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
then starts a harness with the workspace-design skill. Run by an agent, it starts no other agent: it
gives the one that ran it the same task. If setup or creating the lane fails, the agent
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
			stderr := ui.NewOut(cmd.ErrOrStderr())
			if review {
				stderr.Println("aw onboard: --review is now aw audit, which also compares the configuration with what this aw can do. Starting it.")
				return startConfigAgent(cmd, auditAgent("", harness, dropOtherHooks, inLane))
			}
			return startConfigAgent(cmd, configAgent{
				name: "aw onboard", skill: "workspace-design", purpose: lanes.PurposeOnboard, harness: harness, dropOtherHooks: dropOtherHooks, lane: inLane,
				prompt: func(*workspace.Workspace, *config.Config) string {
					return "Use the aw-workspace-design skill to design this workspace, then stop and report."
				},
			})
		}),
	}
	cmd.Flags().Bool("containers", false, containersUsage)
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
	skill          string // the skill its agent follows, without the aw- prefix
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
	errOut := ui.NewOut(cmd.ErrOrStderr())
	byAgent := agentContext() != ""
	if byAgent && (a.lane || a.dropOtherHooks) {
		return &usageError{problem.New(fmt.Sprintf("--lane and --without-other-hooks are for the agent %s starts, and an agent that runs it does the work itself", a.name), "run bin/"+a.name+" without them")}
	}
	ws, c, err := loadConfig()
	if err != nil {
		return err
	}
	if err := needsContainersAnswer(cmd, ws, c); err != nil {
		return err
	}
	then := "then starting an agent"
	if byAgent {
		then = "then handing you the task"
	}
	errOut.Printf("%s: setting up this workspace, %s. On a large project this can take a few minutes, and progress is shown here.\n", a.name, then)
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
	setupErr := setupWorkspace(cmd, ws, c, a.harness, false)
	cmd.SetErr(errOut)
	if setupErr != nil && !byAgent {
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
		said := output.String()
		if byAgent {
			said = "" // it has just read it
		}
		prompt += failureContext(setupErr, said)
	}
	if a.purpose == lanes.PurposeOnboard && !workspace.IsGitRepo(ws.Owner) {
		prompt += "\n\nThis workspace is not a Git repository. Tell the human once, early on, and let them choose; carry on either way. " + workspace.PlainAdvice + " If they want it: " + workspace.MakeRepository
	}
	if err := os.Chdir(ws.Owner); err != nil {
		return err
	}
	laneNote, ownerNote := "", ""
	if others := app.OtherHooks(ws.Owner); len(others) > 0 {
		list := strings.Join(others, "\n")
		ownerNote = "\n\nThese hooks are not aw's, and they run in this checkout. If one refuses your tool calls, say so and ask the human to remove it:\n" + list
		switch {
		case !a.lane:
		case a.dropOtherHooks:
			errOut.Printf("%s: turning off hooks that are not aw's, in the onboarding lane only, as asked. Your checkout keeps them:\n  %s\n", a.name, strings.Join(others, "\n  "))
			laneNote = "\n\nThese hooks are not aw's, and aw turned them off in this lane only. Decide whether the workspace should keep each one, and change the harness files on your branch to match:\n" + list
		default:
			errOut.Printf("%s: these hooks are not aw's and they run in the lane too. If one refuses everything there, run %s --without-other-hooks:\n  %s\n", a.name, a.name, strings.Join(others, "\n  "))
			laneNote = "\n\nThese hooks are not aw's, and they run in this lane too:\n" + list
		}
	}
	if byAgent {
		handToAgent(cmd, a, prompt+ownerNote)
		return nil
	}
	m := app.For(ws, c).Lanes()
	var failed error
	steps.Heading("Starting the agent")
	canReview := m.CanReview(cmd.Context())
	if canReview && a.lane {
		errOut.Printf("%s: letting this lane's agent run %s without asking, in this lane only, so that it can test its own proposal in a throwaway copy\n", a.name, app.RehearseCommand)
	}
	switch {
	case !canReview:
		prompt += ownerNote + "\n\nThe workspace's own files have no commit to start a branch from: you are a pair session in the owner checkout. Leave your changes there, and report them."
	case !a.lane:
		prompt += ownerNote + "\n\nYou are a pair session in the owner checkout, working with the developer, who is here: make the agreed changes here, and they review the diff. If they want the work on a branch with a merge request, bin/aw move-to-lane \"<purpose>\" moves it to a lane of its own."
	default:
		if full = noFreeLane(ws, c, a.purpose); full != nil {
			failed = full
		} else if failed = startLaneSession(cmd, a.purpose, harness, "", "", nil, muxNever, a.dropOtherHooks, true, app.PromptArgs(harness, prompt+laneNote)); failed == nil {
			return nil
		}
		errOut.Printf("%s: no lane could be created (%v). Starting the agent in the owner checkout to work on that.\n", a.name, failed)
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
	return startPairSession(cmd, w, harness, false, app.PromptArgs(harness, prompt))
}

// handToAgent gives the task to the agent that ran the command, in its tool output: it is already
// working with the human, so a second agent would only take the conversation away from it.
func handToAgent(cmd *cobra.Command, a configAgent, prompt string) {
	who, err := sessions.Identify(os.Getenv, "", "")
	paired := false
	if err == nil && who.Known() {
		paired = isPair(who)
	}
	prompt += "\n\nThe skill may have been installed while this session ran. If your harness has not loaded it, read it at " + fmt.Sprintf(".agents/skills/aw-%s/SKILL.md", a.skill) + " and follow it. Read AGENTS.md too."
	switch {
	case paired:
		prompt += "\n\nYou are a pair session in the owner checkout, working with the human: make the agreed changes here, run bin/aw rehearse here, and they review the result."
	case who.Known():
		prompt += "\n\nThis session is not a pair session yet, so its first write here would be refused. Run bin/aw pair --session " + shell.Quote(who.Harness+":"+who.Session) + " before you change anything: the human approves it in place."
	}
	prompt += "\n\nWhen you are done, tell the human that work in lanes starts in a new session, with aw new \"<purpose>\"."
	out := ui.NewOut(cmd.OutOrStdout())
	out.Heading("Your task")
	out.Println(prompt)
}

// isPair reports whether a session is recorded as a running pair session.
func isPair(who sessions.Identity) bool {
	w, err := openForWrite()
	if err != nil {
		return false
	}
	defer w.Close()
	rec, _, err := sessions.Lookup(w.Store.DB(), os.Getenv, who.Harness, who.Session)
	return err == nil && sessions.LivePair(rec) || w.Cfg.User.OwnerSessions == "pair"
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
	stderr := ui.NewOut(cmd.ErrOrStderr())
	var why []string
	if setupErr != nil {
		why = append(why, "Setup did not finish: "+ui.FirstLine(setupErr.Error())+".")
	}
	if laneErr != nil {
		why = append(why, "No lane could be created: "+ui.FirstLine(laneErr.Error())+".")
	}
	what := "The agent will look into this with you. Let it run aw setup, aw sweep --apply and aw park for the next hour, to try its fixes?"
	for _, line := range why {
		stderr.Println(ui.Clean(line))
	}
	if !ui.Interactive(cmd.InOrStdin()) || !ui.Confirm(cmd.InOrStdin(), cmd.ErrOrStderr(), what) {
		return
	}
	if err := w.Store.Write(cmd.Context(), func(tx *sql.Tx) error { _, err := state.Grant(tx, time.Hour); return err }); err != nil {
		stderr.Printf("aw: warning: the delegation was not granted: %v\n", err)
		return
	}
	stderr.Println("aw: delegated maintenance for one hour. aw delegate --revoke ends it.")
}

// reportPreflight prints what lanes will need and do not have, and returns it for the agent.
func reportPreflight(cmd *cobra.Command, ws *workspace.Workspace, c *config.Config, out io.Writer) string {
	o := ui.NewOut(out)
	step := o.Step("checking the projects for what lanes will need")
	projects, err := app.ScanProjects(ws, c)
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
			out := ui.NewOut(cmd.OutOrStdout())
			if inLane {
				out.Printf("Added project %s to this lane's workspace.toml and .gitignore. Next: fill in its servers and install, commit, and open a merge request; after it is merged, the human runs aw setup, which clones it and installs its Git hooks.\n", alias)
				return nil
			}
			if !noClone {
				if err := app.CloneProjects(cmd.Context(), ws.Owner, c2, out, cmd.ErrOrStderr()); err != nil {
					return err
				}
				if _, err := app.InstallGitHooks(cmd.Context(), ws.Owner, c2); err != nil {
					return err
				}
			}
			if _, err := app.ApplyCompose(cmd.Context(), ws, c2); err != nil {
				return err
			}
			out.Printf("Added project %s. Next: fill in its servers and install in workspace.toml, run aw doctor --projects, and commit. aw audit checks the new project with you.\n", alias)
			return nil
		}),
	}
	cmd.Flags().StringVar(&directory, "directory", "", "where the repository lives (default: the alias)")
	cmd.Flags().BoolVar(&noClone, "no-clone", false, "do not clone it now")
	return cmd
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
containers and configuration are not touched, and the copy is removed afterwards.`,
		Args: cobra.MaximumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			stderr := ui.NewOut(cmd.ErrOrStderr())
			ctx, stop := context.WithTimeout(cmd.Context(), app.RehearsalLimit)
			defer stop()
			ws, c, err := loadConfig()
			if err != nil {
				return err
			}
			if len(args) == 1 || ws.LaneRoot != "" {
				return rehearseLane(cmd, args)
			}
			out := ui.NewOut(cmd.OutOrStdout())
			collisions, err := app.Rehearse(ctx, ws, c, out, cmd.ErrOrStderr())
			for _, x := range collisions {
				stderr.Printf("collision: %s\n", ui.Clean(x))
			}
			if err != nil {
				return err
			}
			if len(collisions) > 0 {
				return &silentError{fmt.Errorf("%d collisions", len(collisions))}
			}
			out.Println("The rehearsal passed: the lanes did not collide, and nothing is left behind.")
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
	ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	failed, err := app.RehearseLane(ctx, m, l, cmd.OutOrStdout(), cmd.ErrOrStderr())
	if err != nil {
		return err
	}
	if failed != nil {
		return &silentError{failed}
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

// inspectJSON is what aw inspect --json prints.
type inspectJSON struct {
	AuditedWith    string             `json:"audited_with"`
	ChangelogSince []audit.Change     `json:"changelog_since"`
	OtherHooks     []string           `json:"other_hooks"`
	Projects       []*inspect.Project `json:"projects"`
	Suggestions    []audit.Suggestion `json:"suggestions"`
	Unconfigured   []string           `json:"unconfigured"`
}

// doctorProjectsJSON is what aw doctor --projects --json prints.
type doctorProjectsJSON struct {
	Findings []inspect.Finding `json:"findings"`
}
