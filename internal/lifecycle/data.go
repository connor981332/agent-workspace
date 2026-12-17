package lifecycle

import (
	"slices"

	"github.com/connor981332/agent-workspace/internal/config"
)

// Project-scoped data (#192). A [lanes.data] block is the lane's unless it names the projects that
// use it. The lane's data is provisioned when the lane is claimed, as it always was. Scoped data
// waits for a use of a project that consumes it, or depends on one that does: that use activates
// it, once, before the project's own prepare, install and setup. Checking a project out activates
// nothing, and the workspace's prepare runs at claim time without it.
//
// With no block scoped, every function here selects what the lane-wide lifecycle did.

// Consumers returns the projects whose use activates data block name, sorted, or nil when the block
// is the lane's.
func Consumers(c *config.Config, name string) []string {
	d := c.Lanes.Data[name]
	if d == nil || len(d.Projects) == 0 {
		return nil
	}
	out := slices.Clone(d.Projects)
	slices.Sort(out)
	return slices.Compact(out)
}

// Demand returns the projects a use of projects needs, sorted: them and, transitively, those they
// depend_on. Names the workspace does not have are left out.
func Demand(c *config.Config, projects []string) []string {
	seen := map[string]bool{}
	var visit func(string)
	visit = func(n string) {
		p := c.Projects[n]
		if seen[n] || p == nil {
			return
		}
		seen[n] = true
		for _, d := range p.DependsOn {
			visit(d)
		}
	}
	for _, n := range projects {
		visit(n)
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// Uses returns the scoped data blocks a use of project activates, sorted: those it, or a project it
// depends on, consumes. The project's own steps run after them, its prepare included.
func Uses(c *config.Config, project string) []string {
	if project == "" {
		return nil
	}
	return scoped(c, Demand(c, []string{project}))
}

// SelectData returns the data blocks that must be ready before a use of projects, sorted: every
// block that is the lane's, and each scoped block that a project in their demand consumes. Each
// block appears once, however many of the projects share it. No projects (an empty claim, or a
// command outside every project) selects the lane's data alone.
func SelectData(c *config.Config, projects []string) []string {
	out := scoped(c, Demand(c, projects))
	for name := range c.Lanes.Data {
		if Consumers(c, name) == nil {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// scoped returns the scoped blocks a project in demand consumes, sorted.
func scoped(c *config.Config, demand []string) []string {
	var out []string
	for name := range c.Lanes.Data {
		if slices.ContainsFunc(Consumers(c, name), func(p string) bool { return slices.Contains(demand, p) }) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// Deferred reports whether a step waits for a use of its project even when setup is lazy, rather
// than running when the lane is claimed: scoped data, and the prepare of a project that uses it.
func (s Step) Deferred() bool {
	if s.Phase == PhaseData {
		return len(s.Consumers) > 0
	}
	return s.Phase == PhasePrepare && s.Project != "" && len(s.Uses) > 0
}
