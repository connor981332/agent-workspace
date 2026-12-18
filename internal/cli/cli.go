// Package cli is aw's command tree: flags, human and --json output, and exit codes.
//
// The hot path (aw hook and aw git-hook) never reaches this package. cmd/aw dispatches those
// before Main is called, so building the command tree costs nothing on a guard decision.
package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/launcher"
	"github.com/connor981332/agent-workspace/internal/ui"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// Main runs the command line in args (without the program name) and returns the exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	errOut := ui.NewOut(stderr)
	proxyToPin(args)
	root := newRoot(stdout, stderr)
	if c, ok := teamCommandNamed(root, args); ok {
		code, err := runTeamCommand(args[0], c, args[1:], stdout, stderr)
		if err != nil {
			errOut.Printf("aw: %v\n", err)
		}
		return code
	}
	root.SetArgs(args)

	cmd, err := root.ExecuteC()
	var status *exitStatus
	if errors.As(err, &status) {
		return status.code // the command's own status; it has printed what it had to say
	}
	var queued *queuedError
	if errors.As(err, &queued) {
		errOut.Println("aw: " + queued.message)
		return ExitQueued
	}
	code := exitCode(err)
	if err != nil {
		errOut.Printf("aw: %v\n", err)
		var silent *silentError
		if code == ExitError && wantsJSON(cmd) && !errors.As(err, &silent) {
			_ = writeJSON(stdout, newJSONError(err))
		}
	}
	if code == ExitUsage {
		where := root
		if cmd != nil {
			where = cmd
		}
		if where != root {
			// The command's own usage line, so a missing argument is named here (#136).
			errOut.Printf("Usage: %s\n", where.UseLine())
			errOut.Printf("Run '%s --help' for the rest.\n", where.CommandPath())
		} else {
			errOut.Printf("Run '%s --help' for usage.\n", where.CommandPath())
		}
	}
	return code
}

// exitCode classifies the error returned by the command tree.
func exitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var usage *usageError
	if errors.As(err, &usage) {
		return ExitUsage
	}
	var failed *commandError
	if errors.As(err, &failed) {
		return ExitError
	}
	// Every error that does not come from a command's own RunE comes from cobra itself: an unknown
	// command, an unknown flag, or arguments that do not match. Those are usage errors.
	return ExitUsage
}

func newRoot(stdout, stderr io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:   "aw",
		Short: "Agent Workspace: parallel lanes for coding agents",
		Long: `Agent Workspace: parallel lanes for coding agents.

A lane is a worktree of the projects one piece of work uses, each checked out on first use (aw use).
aw new "<purpose>" creates one and
starts a harness in it; aw attach "<purpose>" claims one for a session already running. The lane is
named from the purpose. aw lanes lists them, and commands that take a lane accept its name or number.

Starting out: aw init, then aw onboard, which sets the workspace up and has an agent design its
configuration. On a fresh clone of a workspace already set up, aw setup is all you need.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		// aw alone is the dashboard. The root must be runnable for cobra to apply Args, which is what
		// turns an unknown command into a usage error.
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			asJSON, _ := cmd.Flags().GetBool("json")
			if v, _ := cmd.Flags().GetBool("version"); v {
				return printVersion(ui.NewOut(cmd.OutOrStdout()), asJSON)
			}
			return dashboard(cmd, asJSON)
		}),
	}
	root.Flags().Bool("json", false, "print the dashboard as JSON")
	root.Flags().Bool("version", false, "print the versions, as aw version does")
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.CompletionOptions.HiddenDefaultCmd = true

	root.AddCommand(newVersionCmd(), newConfigCmd(), newInitCmd(), newSetupCmd(), newBackgroundSetupCmd(), newShellStartCmd(), newSnapshotCmd(), newRestoreCmd(), newSnapshotsCmd(), newDoctorCmd(), newWhoamiCmd(), newAttachCmd(),
		newSuperviseCmd(), newInspectCmd(), newRehearseCmd(), newOnboardCmd(), newAddCmd(), newModulesCmd(), newEjectCmd(), newInfraCmd(), newWebhookCmd(), newPlanCmd(), newCheckDocsCmd(), newDelegateCmd(), newMoveToLaneCmd(), newTryCmd(), newChangesetCmd(), newUpgradeCmd(), newUpgradeFinishCmd(), newContainersCmd(), newKeepCmd(), newSweepCmd(), newDiscardCmd(), newParkCmd(false), newParkCmd(true), newFinishCmd(), newDetachCmd(), newRunCmd(), newNewCmd(), newRecapCmd(), newLanesCmd(), newPairCmd(), newResumeCmd(), newOpenCmd(), newServeCmd(), newStopCmd(), newQueueCmd(), newPullCmd(), newPushCmd(), newBackupCmd(), newAdoptCmd(), newChangelogCmd(), newAuditCmd(), newNoteCmd(), newResetBranchCmd(), newOptionsCmd(), newArchivesCmd(), newUseCmd(), newApproveCmd())
	root.PersistentPreRunE = refuseAgent
	return root
}

// commandError marks an error returned by a command after its arguments were accepted, so that
// Main can tell it apart from a usage error.
type commandError struct{ err error }

func (e *commandError) Error() string { return e.err.Error() }
func (e *commandError) Unwrap() error { return e.err }

// run wraps a command's implementation so that its errors exit with ExitError.
func run(fn func(cmd *cobra.Command, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if err := fn(cmd, args); err != nil {
			return &commandError{err}
		}
		return nil
	}
}

// proxyToPin makes a globally installed aw run the workspace's own launcher when it is used inside a
// workspace, so that aw and bin/aw behave identically and upgrading the global aw changes no
// workspace (distribution.md). The launcher marks what it starts; the variable goes no further, so a
// command run by aw can still proxy. A failed exec falls through to this binary.
func proxyToPin(args []string) {
	if os.Getenv("AW_LAUNCHED") != "" {
		os.Unsetenv("AW_LAUNCHED")
		return
	}
	cwd, err := os.Getwd()
	if err != nil {
		return
	}
	ws, err := workspace.Find(cwd)
	if err != nil {
		return
	}
	launcherPath := filepath.Join(ws.Owner, launcher.ScriptPath)
	if info, err := os.Stat(launcherPath); err != nil || info.Mode()&0o111 == 0 {
		return
	}
	os.Setenv("AW_LAUNCHED", "1") // also stops a loop with a launcher older than this binary
	_ = syscall.Exec(launcherPath, append([]string{launcherPath}, args...), os.Environ())
	os.Unsetenv("AW_LAUNCHED")
}
