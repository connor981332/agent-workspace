package ui

import (
	"os"
	"strings"

	"github.com/connor981332/agent-workspace/internal/harness/descriptor"
)

// agentMarkers are the environment variables harnesses set in their tool calls.
var agentMarkers = func() []string {
	var out []string
	for _, d := range descriptor.All() {
		out = append(append(out, d.SessionEnv), d.Markers...)
	}
	return out
}()

// ShellSession is the harness name aw new --shell puts in AW_SESSION, for a person's own shell.
const ShellSession = "shell"

// AgentEnv says why the environment marks this process as an agent's, or "": a harness's marker, or
// AW_SESSION naming a harness other than a person's shell. It is the one environment check, so that
// how aw talks to a process and what it lets that process do cannot disagree about whose it is.
// It reads only the environment; callers that refuse also look at the process's ancestry.
func AgentEnv() string {
	if s := os.Getenv("AW_SESSION"); s != "" && !strings.HasPrefix(s, ShellSession+":") {
		return "AW_SESSION is set"
	}
	for _, m := range agentMarkers {
		if os.Getenv(m) != "" {
			return m + " is set"
		}
	}
	return ""
}

// SessionEnv are the variables that belong to the session a process runs in, and to no other.
func SessionEnv() []string {
	out := append([]string{"AW_SESSION", "AW_SESSION_PID"}, agentMarkers...)
	for _, d := range descriptor.All() {
		out = append(out, d.PerSession...)
	}
	return out
}

// Agent reports whether this process runs in an agent's tool call, as far as the environment says.
// An agent reads what it is given: redrawn lines and colour codes only cost it, and can mislead it.
func Agent() bool { return AgentEnv() != "" }
