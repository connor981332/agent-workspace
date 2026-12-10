package cli

import (
	"github.com/spf13/cobra"

	"github.com/connor981332/agent-workspace/internal/app"
)

func newApproveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "approve <code> [shown…]",
		Short: "Run a call the human approved in Codex's prompt",
		Long: `Codex cannot be asked by a hook, so for a shell command the human should decide, aw's hook stores
the command and hands Codex "aw approve <code> '<why>' '<command>'" instead. A rule aw setup writes
(.codex/rules/aw.rules) makes Codex ask the human before running it. Once the human approves, this
runs the stored command once, with bash -lc as Codex would have, for the session that asked, and
exits with its status. The words after the code are there for the human to read; the stored command
is what runs.

It refuses when Codex did not ask the human (the rule was not loaded), when the code was used or has
expired (after an hour), and for any other session. Agents do not run it themselves.`,
		Args:   cobra.MinimumNArgs(1),
		Hidden: true,
		RunE: run(func(cmd *cobra.Command, args []string) error {
			w, err := openForWrite()
			if err != nil {
				return err
			}
			defer w.Close()
			code, err := w.Approve(cmd.Context(), args[0], app.Stdio{In: cmd.InOrStdin(), Out: cmd.OutOrStdout(), Err: cmd.ErrOrStderr()})
			if err != nil {
				return err
			}
			if code != 0 {
				return &exitStatus{code}
			}
			return nil
		}),
	}
}
