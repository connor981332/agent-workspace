package policy

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/connor981332/agent-workspace/internal/shell"
)

// Written are the files a call visibly writes, as resolved paths: a file tool's, and those a shell
// command names. It is for telling sessions about each other's work, not for protecting anything, so
// what it cannot read it leaves out.
func Written(s Scope, c Call) []string {
	cwd := shell.Dir{Logical: filepath.Clean(c.Cwd), Physical: shell.Resolve(c.Cwd), Known: true}
	if s.Home == "" {
		s.Home = homeOf()
	}
	var out []string
	add := func(p string, d shell.Dir) {
		if strings.HasPrefix(p, "~/") {
			p = s.Home + p[1:]
		}
		if abs, ok := absolute(p, d); ok && !slices.Contains(out, abs) {
			out = append(out, abs)
		}
	}
	switch c.Tool {
	case Write:
		for _, p := range c.Paths {
			if p != "" {
				add(p, cwd)
			}
		}
	case Shell:
		parsed, err := shell.Parse(c.Command, cwd, &shell.Env{Home: s.Home})
		if err != nil {
			return nil
		}
		for _, cmd := range parsed.Commands {
			targets, _ := unattachedWrites(cmd)
			for _, t := range targets {
				if t.Known && t.Text != "" {
					add(t.Text, cmd.Dir)
				}
			}
		}
	}
	return out
}
