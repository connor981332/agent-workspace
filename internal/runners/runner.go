package runners

import (
	"context"
	"io"
	"os"

	"github.com/connor981332/agent-workspace/internal/procs"
)

// Runner is where a project's commands run: on the host, or in the project's dev container
// ([projects.<p>] runner). Everything that runs a project's command goes through one, so that the
// choice is made once, by config.Project.InContainer.
type Runner interface {
	// Run runs argv in dir with env added, attached to aw's own standard streams, and returns its
	// exit status: aw run and team commands.
	Run(ctx context.Context, dir string, env, argv []string) (int, error)
	// Supervise makes s, a process aw starts and watches (a server, or a setup step), run where the
	// project's commands run. What starting the runner says goes to progress. On the host it
	// changes nothing.
	Supervise(ctx context.Context, s *procs.Spec, progress io.Writer) error
}

var (
	_ Runner = Host{}
	_ Runner = (*Devcontainer)(nil)
)

// Host runs a project's commands on this machine.
type Host struct{}

// Run runs argv on the host.
func (Host) Run(_ context.Context, dir string, env, argv []string) (int, error) {
	return RunHost(dir, env, argv)
}

// Supervise leaves s as it is: procs runs it on the host.
func (Host) Supervise(context.Context, *procs.Spec, io.Writer) error { return nil }

// Run runs argv in the container: on a terminal through docker exec -it, which carries signals
// itself, and otherwise through a keeper, which passes them on. The environment reaches the
// command by name, so that its values never appear in an argument list.
func (d *Devcontainer) Run(ctx context.Context, dir string, env, argv []string) (int, error) {
	id, err := d.Up(ctx, os.Stderr)
	if err != nil {
		return 1, err
	}
	if dir, err = d.Within(dir); err != nil {
		return 1, err
	}
	if Interactive() {
		return RunHost(dir, env, append(append([]string{"docker"}, d.ExecArgs(id, dir, env, "-it")...), argv...))
	}
	return procs.Keep(procs.KeepSpec{Exec: d.ExecArgs(id, dir, env, "-i"), Container: id, User: d.User, Argv: argv, Env: env}, os.Stdin, os.Stdout, os.Stderr)
}

// Supervise turns s's command into a keeper in the container, through d.Keeper, and its readiness
// probe into a docker exec.
func (d *Devcontainer) Supervise(ctx context.Context, s *procs.Spec, progress io.Writer) error {
	id, err := d.Up(ctx, progress)
	if err != nil {
		return err
	}
	if s.Dir, err = d.Within(s.Dir); err != nil {
		return err
	}
	spec := procs.KeepSpec{Exec: d.ExecArgs(id, s.Dir, s.Env, "-i"), Container: id, User: d.User, Argv: []string{"sh", "-c", s.Command}, Record: procs.RecordPath(s.Log)}
	if s.Argv, err = d.Keeper(spec); err != nil {
		return err
	}
	if s.Ready != "" {
		s.ReadyArgv = append(append([]string{"docker"}, d.ExecArgs(id, s.Dir, s.Env, "-i")...), "sh", "-c", s.Ready)
	}
	return nil
}
