package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
	"github.com/connor981332/agent-workspace/internal/audit"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/doctor"
	"github.com/connor981332/agent-workspace/internal/launcher"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/upgrade"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

const upgradeFinish = "__upgrade-finish"

// readPin returns the owner checkout's pinned version.
func readPin(owner string) (string, error) {
	data, err := os.ReadFile(filepath.Join(owner, launcher.VersionPath))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func newUpgradeCmd() *cobra.Command {
	var to string
	var eject, take []string
	cmd := &cobra.Command{
		Use:   "upgrade [--to version] [--eject file]… [--take file]…",
		Short: "Move this workspace to another release of aw, for a merge request to review",
		Long: `Move the workspace to a release: show the changelog, rewrite .aw/version and .aw/lock, migrate
workspace.toml, regenerate managed files, and run aw doctor. Run it on a branch in the owner
checkout, and commit the result: that merge request is the human review of the change.

A managed file edited by hand is never overwritten. It is listed, and you choose: --eject keeps the
edit and stops aw managing the file, --take replaces it with the new version. Running this again at
the same version applies those choices.`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			stderr := ui.NewOut(cmd.ErrOrStderr())
			ws, _, err := loadConfig()
			if err != nil {
				return err
			}
			if ws.LaneRoot != "" {
				return fmt.Errorf("aw upgrade changes the owner checkout's pin, and this is a lane → run it in %s", ui.Clean(ws.Owner))
			}
			from, err := readPin(ws.Owner)
			if err != nil {
				return fmt.Errorf("reading the pin: %w → restore .aw/version from Git", err)
			}
			target := strings.TrimPrefix(to, "v")
			if target == "" {
				if target, err = launcher.Latest(); err != nil {
					return err
				}
			}
			if !launcher.Exact(target) {
				return &usageError{fmt.Errorf("%q is not an exact version → name a release such as 1.4.2", target)}
			}
			if upgrade.Compare(target, from) < 0 {
				return fmt.Errorf("aw %s is older than the pinned %s, and aw upgrade only goes forward → to go back, restore .aw/version and .aw/lock from Git", target, from)
			}
			// The release does the upgrade, not a local build: AW_TOOL_PATH would have bin/aw skip
			// fetching and verifying it, and regenerate the managed files with other code.
			env := releaseEnv()
			if len(env) < len(os.Environ()) {
				stderr.Printf("aw: AW_TOOL_PATH is set, and aw upgrade ignores it: aw %s itself finishes the upgrade\n", target)
			}
			if target != from {
				if err := app.MovePin(cmd.ErrOrStderr(), ws.Owner, from, target, env); err != nil {
					return err
				}
			}
			// The new version does the rest: only it knows its own configuration schema and
			// managed files.
			script := filepath.Join(ws.Owner, launcher.ScriptPath)
			args := []string{script, upgradeFinish, "--from", from}
			for _, f := range eject {
				args = append(args, "--eject", f)
			}
			for _, f := range take {
				args = append(args, "--take", f)
			}
			return syscall.Exec(script, args, env)
		}),
	}
	cmd.Flags().StringVar(&to, "to", "", "the release to move to (default: the latest)")
	cmd.Flags().StringArrayVar(&eject, "eject", nil, "keep this hand-edited managed file, and stop aw managing it")
	cmd.Flags().StringArrayVar(&take, "take", nil, "replace this hand-edited managed file with the new version")
	return cmd
}

func newUpgradeFinishCmd() *cobra.Command {
	var from string
	var eject, take []string
	cmd := &cobra.Command{
		Use:    upgradeFinish,
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			return finishUpgrade(cmd, from, eject, take)
		}),
	}
	cmd.Flags().StringVar(&from, "from", "", "")
	cmd.Flags().StringArrayVar(&eject, "eject", nil, "")
	cmd.Flags().StringArrayVar(&take, "take", nil, "")
	return cmd
}

// releaseEnv is this environment without AW_TOOL_PATH, so that bin/aw runs the pinned release.
func releaseEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "AW_TOOL_PATH=") })
}

// finishUpgrade is run by the new version, once the pin names it.
func finishUpgrade(cmd *cobra.Command, from string, eject, take []string) error {
	out, errOut := ui.NewOut(cmd.OutOrStdout()), ui.NewOut(cmd.ErrOrStderr())
	to := frameworkVersion()
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	ws, err := workspace.Find(cwd)
	if err != nil {
		return err
	}
	// Only the pinned version may regenerate the managed files: another would write what it
	// generates, not what the pin generates.
	if pinned, err := readPin(ws.Owner); err != nil {
		return fmt.Errorf("reading the pin: %w → restore .aw/version from Git", err)
	} else if pinned != to {
		return fmt.Errorf("the workspace pins aw %s, but this is aw %s, so it changed nothing → run aw upgrade again without AW_TOOL_PATH", ui.Clean(pinned), to)
	}
	if from != to {
		// The notes are a count and where to read them: printed in full, they buried what the
		// upgrade itself had to say. Breaking changes are still printed, one each.
		_, breaking := upgrade.Changes(from, to)
		out.Printf("aw %s → %s: %s\n", ui.Clean(from), to, changeCount(upgrade.Entries(from, to)))
		out.Printf("aw changelog --since %s lists them.\n", ui.Clean(from))
		for _, b := range breaking {
			ui.NewOut(errOut).Warn("breaking: %s", b)
		}
	}

	// The configuration comes first: everything else reads it.
	if err := app.MigrateConfig(cmd.OutOrStdout(), cmd.ErrOrStderr(), ws.Owner); err != nil {
		return err
	}
	ws, c, err := loadConfig()
	if err != nil {
		return err
	}
	// The first command of a new version migrates the state, after backing it up.
	w, err := openForWrite()
	if err != nil {
		return err
	}
	w.Close()

	edited, err := app.Regenerate(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), ws.Owner, c, eject, take)
	if err != nil {
		return err
	}
	report := app.Doctor(cmd.Context(), ws.Owner, to, doctor.Options{})
	for _, check := range report.Checks {
		if check.Status == doctor.Warn || check.Status == doctor.Fail {
			errOut.Printf("doctor: %s: %s\n", check.Name, ui.Clean(check.Message))
		}
	}
	if hint := auditHint(c, from, to, report.Suggestions); hint != "" {
		out.Println(hint)
	}
	if len(edited) > 0 {
		for _, f := range edited {
			if app.RetiredSkill(f) {
				errOut.Println(retiredSkillEdited(f, to))
				continue
			}
			errOut.Printf("%s was edited by hand, so aw left it alone → keep the edit with aw upgrade --to %s --eject %s, or take the new version with --take %s\n", f, to, f, f)
		}
		return &silentError{errors.New("managed files need a decision")}
	}
	if !report.OK {
		return &silentError{errors.New("aw doctor found problems")}
	}
	out.Println("Next: commit this, and open a merge request. Everyone else gets it with git pull.")
	// A configuration change that uses what this version adds, merged before the new pin, leaves the
	// default branch with a workspace.toml its own pinned aw cannot read.
	out.Println("Put any workspace.toml change that needs this version in the same merge request: merged apart, the default branch is broken in between.")
	return nil
}

// auditHint points to aw audit when the upgrade brought changes that touch keys this workspace sets,
// or aw has suggestions for its configuration. It only points: it starts nothing.
func auditHint(c *config.Config, from, to string, suggestions []audit.Suggestion) string {
	touching := 0
	if from != to {
		touching = len(audit.Touching(c, audit.Changelog(from)))
	}
	if touching+len(suggestions) == 0 {
		return ""
	}
	var parts []string
	if touching > 0 {
		parts = append(parts, count(touching, "change that touches", "changes that touch")+" keys this workspace sets")
	}
	if len(suggestions) > 0 {
		parts = append(parts, count(len(suggestions), "suggestion", "suggestions"))
	}
	return "aw audit can walk through what is new for this workspace with you: " + strings.Join(parts, " and ") + "."
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// changeCount says how many changes, in how many releases, an upgrade brings.
func changeCount(entries []upgrade.Entry) string {
	releases := map[string]bool{}
	for _, e := range entries {
		releases[e.Version] = true
	}
	switch {
	case len(entries) == 0:
		return "no listed changes"
	case len(releases) == 1:
		return fmt.Sprintf("%d change%s", len(entries), ui.Plural(len(entries)))
	}
	return fmt.Sprintf("%d changes in %d releases", len(entries), len(releases))
}

// retiredSkillEdited says what to do with a hand-edited file of a skill aw no longer ships.
func retiredSkillEdited(f, version string) string {
	return problem.New(
		fmt.Sprintf("%s is a skill aw no longer ships, but it was edited by hand, so aw left it alone", f),
		fmt.Sprintf("delete it with aw upgrade --to %s --take %s, or keep it as yours with --eject %s", version, f, f),
	).Text()
}
