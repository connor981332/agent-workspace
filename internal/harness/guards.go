package harness

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/policy"
)

// ConfigGuards is shared by hooks and built-in filesystem operations; neither may skip a team
// path guard because the write is implemented inside aw rather than by a shell tool.
func ConfigGuards(c *config.Config) []policy.TeamGuard {
	var out []policy.TeamGuard
	for name, g := range c.Guards {
		v := policy.TeamGuard{Name: name, Paths: g.Paths, Ask: g.Action == "ask", Message: g.Message, Requires: g.Requires}
		for _, cmd := range g.Commands {
			v.Commands = append(v.Commands, strings.Fields(cmd))
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b policy.TeamGuard) int { return strings.Compare(a.Name, b.Name) })
	for _, name := range slices.Sorted(maps.Keys(c.Projects)) {
		pr := c.Projects[name]
		if len(pr.Contracts) == 0 {
			continue
		}
		g := policy.TeamGuard{Name: "generated-contract-" + name, Message: "this file is generated from a contract", Fix: "change the contract, then regenerate this file"}
		for _, p := range pr.Contracts {
			g.Paths = append(g.Paths, filepath.ToSlash(filepath.Join(pr.Directory, p)))
		}
		out = append(out, g)
	}
	return out
}

// ProtectionScope gives hooks and built-in operations the same team and opted-in file protection.
func ProtectionScope(c *config.Config, owner string) policy.Scope {
	s := policy.Scope{Owner: owner, Guards: ConfigGuards(c), Safeguards: c.Safeguards.Enable}
	for _, pr := range c.Projects {
		for _, secret := range pr.Secrets {
			s.Secrets = append(s.Secrets, filepath.Join(owner, pr.Directory, secret))
		}
	}
	return s
}
