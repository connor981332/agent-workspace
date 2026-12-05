package config

import (
	"strings"
	"testing"
)

// declaredForTest is a stand-in for evidence.Declared: a declaration covers itself and below it.
func declaredForTest(entry string, lists ...[]string) bool {
	for _, l := range lists {
		for _, p := range l {
			p = strings.Trim(p, "/")
			e := strings.Trim(entry, "/")
			if e == p || strings.HasPrefix(e, p+"/") {
				return true
			}
		}
	}
	return false
}

func TestAppendStringsPreservesEverythingElse(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"absent", "# team\n[projects.web]  # the app\ndirectory = \"web\"\n", "# team\n[projects.web]  # the app\ngenerated = [\"x\"]\ndirectory = \"web\"\n"},
		{"inline", "[projects.web]\ngenerated = [\"a\"] # kept\n", "[projects.web]\ngenerated = [\"a\", \"x\"] # kept\n"},
		{"empty", "[projects.web]\ngenerated = []\n", "[projects.web]\ngenerated = [\"x\"]\n"},
		{"multiline", "[projects.web]\ngenerated = [\n  \"a\", # first\n  \"b\",\n]\n", "[projects.web]\ngenerated = [\n  \"a\", # first\n  \"b\",\n  \"x\",\n]\n"},
		{"multiline-comment-last", "[projects.web]\ngenerated = [\n  \"a\", # first\n]\n", "[projects.web]\ngenerated = [\n  \"a\", # first\n  \"x\",\n]\n"},
		{"bracket-in-string", "[projects.web]\ngenerated = [\"a]\", 'b,']\n", "[projects.web]\ngenerated = [\"a]\", 'b,', \"x\"]\n"},
		{"dotted", "[projects]\nweb.directory = \"web\"\nweb.generated = [\"a\"]\n", "[projects]\nweb.directory = \"web\"\nweb.generated = [\"a\", \"x\"]\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := appendStrings([]byte(c.in), Path{"projects", "web"}, "generated", []string{"x"})
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Fatalf("got\n%s\nwant\n%s", got, c.want)
			}
		})
	}
	if _, err := appendStrings([]byte("[projects]\nweb = { directory = \"web\" }\n"), Path{"projects", "web"}, "generated", []string{"x"}); err == nil {
		t.Fatal("an inline table was edited blindly")
	}
}

func TestProposeGeneratedValidates(t *testing.T) {
	c := &Config{Projects: map[string]*Project{"web": {Directory: "web", Generated: []string{"tmp"}, Secrets: []string{".env"}, LocalFiles: []string{"config/local.yml"}}}}
	team := []byte("[workspace]\nname = \"w\"\n\n[projects.web]\ndirectory = \"web\"\ngenerated = [\"tmp\"]\n")
	g, err := ProposeGenerated(c, team, "web", []string{"cypress/screenshots/", "cypress/videos", "tmp/cache", "cypress/videos"}, declaredForTest)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(g.Added, ",") != "cypress/screenshots,cypress/videos" || g.Covered["tmp/cache"] != "tmp" {
		t.Fatalf("added %v covered %v", g.Added, g.Covered)
	}
	if !strings.Contains(string(g.After), `generated = ["tmp", "cypress/screenshots", "cypress/videos"]`) {
		t.Fatalf("edit:\n%s", g.After)
	}
	again, err := ProposeGenerated(c, team, "web", []string{"tmp"}, declaredForTest)
	if err != nil || again.Changed() {
		t.Fatalf("a duplicate was not idempotent: %+v %v", again, err)
	}
	for _, bad := range []string{"", ".", "/", "*", "**/*", "../x", "a/../b", ".git/x", "x/.aw", ".worktrees", "config", "config/local.yml", ".env", "a\"b"} {
		if _, err := ProposeGenerated(c, team, "web", []string{bad}, declaredForTest); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if _, err := ProposeGenerated(c, team, "nope", []string{"x"}, declaredForTest); err == nil {
		t.Error("an unknown project was accepted")
	}
	ws, err := ProposeGenerated(c, team, "", []string{"web"}, declaredForTest)
	if err == nil {
		t.Errorf("the workspace list may not cover a project's directory: %+v", ws)
	}
	ws, err = ProposeGenerated(c, team, "", []string{"tools/cache"}, declaredForTest)
	if err != nil || !strings.Contains(string(ws.After), "[workspace]\ngenerated = [\"tools/cache\"]\nname") {
		t.Fatalf("workspace edit: %v\n%s", err, ws.After)
	}
}
