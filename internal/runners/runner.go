package runners

import (
	"context"
	"io"

	"github.com/connor981332/agent-workspace/internal/procs"
	"github.com/connor981332/agent-workspace/internal/ui"
)

// Stdio is the streams an interactive command is attached to, usually the person's terminal. Pass
// the files themselves rather than wrappers: a program looks at its streams to decide whether it
// talks to a terminal, and only a file reaches it as one.
type Stdio struct {
	In       io.Reader
	Out, Err io.Writer
}

// Interactive reports whether a command on s can be given a terminal of its own.
func (s Stdio) Interactive() bool { return ui.Terminal(s.In) && ui.Terminal(s.Out) }

// Runner is where a project's commands run: on the host, or in the project's dev container
// ([projects.<p>] runner). Everything that runs a project's command goes through one, so that the
// choice is made once, by config.Project.InContainer.
type Runner interface {
	// Run runs argv in dir with env added, attached to s, and returns its exit status: aw run and
	// team commands.
	Run(ctx context.Context, dir string, env, argv []string, s Stdio) (int, error)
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
func (Host) Run(_ context.Context, dir string, env, argv []string, s Stdio) (int, error) {
	return RunHost(dir, env, argv, s)
}

// Supervise leaves s as it is: procs runs it on the host.
func (Host) Supervise(context.Context, *procs.Spec, io.Writer) error { return nil }

// Run runs argv in the container: on a terminal through docker exec -it, which carries signals
// itself, and otherwise through a keeper, which passes them on. The environment reaches the
// command by name, so that its values never appear in an argument list.
func (d *Devcontainer) Run(ctx context.Context, dir string, env, argv []string, s Stdio) (int, error) {
	id, err := d.Up(ctx, s.Err)
	if err != nil {
		return 1, err
	}
	if dir, err = d.Within(dir); err != nil {
		return 1, err
	}
	if s.Interactive() {
		return RunHost(dir, env, append(append([]string{"docker"}, d.ExecArgs(id, dir, env, "-it")...), argv...), s)
	}
	return procs.Keep(procs.KeepSpec{Exec: d.ExecArgs(id, dir, env, "-i"), Container: id, User: d.User, Argv: argv, Env: env}, s.In, s.Out, s.Err)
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
