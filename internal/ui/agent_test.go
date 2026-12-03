package ui

import (
	"testing"
)

func TestAgentEnv(t *testing.T) {
	for _, m := range append([]string{"AW_SESSION"}, agentMarkers...) {
		t.Setenv(m, "")
	}
	if why := AgentEnv(); why != "" {
		t.Fatalf("a clean environment is an agent's: %s", why)
	}
	t.Setenv("AW_SESSION", ShellSession+":abc")
	if why := AgentEnv(); why != "" {
		t.Errorf("a person's shell from aw new --shell is an agent's: %s", why)
	}
	t.Setenv("AW_SESSION", "claude:abc")
	if AgentEnv() != "AW_SESSION is set" || !Agent() {
		t.Errorf("a session aw new started is not an agent's: %q", AgentEnv())
	}
	t.Setenv("AW_SESSION", "")
	t.Setenv("CLAUDECODE", "1")
	if AgentEnv() != "CLAUDECODE is set" {
		t.Errorf("Claude Code's marker is not an agent's: %q", AgentEnv())
	}
}
