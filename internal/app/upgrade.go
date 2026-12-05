package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/connor981332/agent-workspace/internal/compose"
	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/launcher"
	"github.com/connor981332/agent-workspace/internal/modules"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/subprocess"
	"github.com/connor981332/agent-workspace/internal/upgrade"
)

// MovePin rewrites the pin and has the launcher fetch and verify the new binary. If that fails the
// pin goes back, so that a failed download leaves the workspace as it was.
func MovePin(errOut io.Writer, owner, from, target string, env []string) error {
	lock, platforms, err := launcher.Lock(launcher.Mirror(target), target)
	if err != nil {
		return err
	}
	if len(platforms) < len(launcher.Platforms) {
		fmt.Fprintf(errOut, "warning: aw %s has binaries for only %s\n", target, strings.Join(platforms, ", "))
	}
	versionPath, lockPath := filepath.Join(owner, launcher.VersionPath), filepath.Join(owner, launcher.LockPath)
	oldVersion, err := os.ReadFile(versionPath)
	if err != nil {
		return err
	}
	oldLock, err := os.ReadFile(lockPath)
	if err != nil {
		return err
	}
	restore := func() {
		os.WriteFile(versionPath, oldVersion, 0o644)
		os.WriteFile(lockPath, oldLock, 0o644)
	}
	if err := os.WriteFile(versionPath, []byte(target+"\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(lockPath, lock, 0o644); err != nil {
		restore()
		return err
	}
	// The pin is already moved: the fetch runs to the end, or the pin goes back below.
	fetch := subprocess.Cmd{Argv: []string{filepath.Join(owner, launcher.ScriptPath), "version"}, Environ: env, Stdout: io.Discard, Stderr: errOut}
	if err := fetch.Run(context.Background()); err != nil {
		restore()
		return fmt.Errorf("could not fetch and verify aw %s (%v), so the workspace stays on %s", target, subprocess.Reason(err), from)
	}
	return nil
}

// MigrateConfig brings workspace.toml to this binary's schema and shows what changed.
func MigrateConfig(out, errOut io.Writer, owner string) error {
	path := filepath.Join(owner, config.TeamFile)
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	next, err := upgrade.Migrate(string(old), config.SchemaVersion)
	if err != nil {
		return err
	}
	if next == string(old) {
		return nil
	}
	if err := os.WriteFile(path, []byte(next), 0o644); err != nil {
		return err
	}
	// It only shows what is already done, so nothing stops it and its failure is not one.
	diff := subprocess.Cmd{Argv: []string{"git", "-C", owner, "--no-pager", "diff", "--no-color", "--", config.TeamFile}, Stdout: out, Stderr: errOut}
	_ = diff.Run(context.Background())
	return nil
}

// Regenerate refreshes the managed files, and returns those left alone because of a hand edit.
func Regenerate(ctx context.Context, out, errOut io.Writer, owner string, c *config.Config, eject, take []string) ([]string, error) {
	// A --take aw cannot act on says so, rather than being ignored.
	generated, err := modules.Paths(owner, c.Workspace.Namespace, c.Workspace.Name)
	if err != nil {
		return nil, err
	}
	generated = append(append(generated, compose.SkillPaths()...), launcher.ScriptPath)
	for _, f := range take {
		if !slices.Contains(generated, f) {
			return nil, problem.Errorf("--take %s: aw does not generate that file, so there is no new version to take", f).WithFix("name a file from the list of hand-edited files, as a path from the workspace root")
		}
	}
	for _, f := range eject {
		if slices.Contains(compose.SkillPaths(), f) {
			if err := compose.EjectSkill(owner, f); err != nil {
				return nil, err
			}
			fmt.Fprintf(out, "%s is yours now: aw will not manage it\n", f)
		} else if f != launcher.ScriptPath {
			if _, err := modules.Eject(owner, c.Workspace.Namespace, c.Workspace.Name, f); err != nil {
				return nil, err
			}
		}
	}
	edited, err := modules.Refresh(owner, c.Workspace.Namespace, c.Workspace.Name, take)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(owner, launcher.ScriptPath)
	recorded := upgrade.Recorded(owner, launcher.ScriptPath)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	switch {
	case slices.Contains(eject, launcher.ScriptPath):
		if err := upgrade.Record(owner, launcher.ScriptPath, ""); err != nil {
			return nil, err
		}
		fmt.Fprintf(out, "%s is yours now: aw will not manage it\n", launcher.ScriptPath)
	case recorded == "":
		// Ejected earlier: it stays the team's.
	case upgrade.Hash(data) != recorded && !slices.Contains(take, launcher.ScriptPath):
		edited = append(edited, launcher.ScriptPath)
	default:
		if err := os.WriteFile(path, launcher.Script, 0o755); err != nil {
			return nil, err
		}
		if err := upgrade.Record(owner, launcher.ScriptPath, upgrade.Hash(launcher.Script)); err != nil {
			return nil, err
		}
	}
	if _, skillEdits, err := compose.ApplySkills(owner, take...); err != nil {
		return nil, err
	} else {
		edited = append(edited, skillEdits...)
	}
	if _, err := InstallGitHooks(ctx, owner, c); err != nil {
		return nil, err
	}
	if _, err := InstallHarnessConfig(owner); err != nil {
		return nil, err
	}
	instructions, err := compose.Apply(ctx, owner, c.Workspace.Name, c.Workspace.Namespace)
	if err != nil {
		return nil, err
	}
	for _, r := range instructions {
		if r.Edited {
			fmt.Fprintf(errOut, "warning: %s\n", r.Note)
		}
	}
	return edited, nil
}
