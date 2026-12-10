package coverage

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestOnboardingPromptIsQuotedExactly keeps the README's onboarding prompt the canonical one, and
// the URL in it and install.sh's the guide's (plans/agent-trust.md, phase 7).
func TestOnboardingPromptIsQuotedExactly(t *testing.T) {
	block := regexp.MustCompile("(?s)```text\n(.*?)```")
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	canonical := block.FindStringSubmatch(read("../../docs/onboarding-prompt.md"))
	if canonical == nil {
		t.Fatal("docs/onboarding-prompt.md has no ```text block")
	}
	prompt := canonical[1]
	if !strings.Contains(read("../../README.md"), "```text\n"+prompt+"```") {
		t.Error("README.md does not quote docs/onboarding-prompt.md's prompt exactly")
	}
	guide := regexp.MustCompile(`https://\S+/docs/agent-setup\.md`).FindString(prompt)
	if guide == "" {
		t.Fatal("the prompt does not link docs/agent-setup.md")
	}
	if _, err := os.Stat("../../docs/agent-setup.md"); err != nil {
		t.Error(err)
	}
	if !strings.Contains(read("../../install.sh"), strings.ReplaceAll(guide, "connor981332/agent-workspace", "$repo")) {
		t.Errorf("install.sh does not name the guide the prompt links, %s", guide)
	}
}
