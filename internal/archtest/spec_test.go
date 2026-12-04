package archtest

import (
	"os"
	"slices"
	"strings"
	"testing"
)

const specPath = "../../plans/release-candidate.md"

// specBlock returns the lines of the first code block after heading in the specification.
func specBlock(t *testing.T, heading string) []string {
	t.Helper()
	data, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(data), "\n"+heading+"\n")
	if !ok {
		t.Fatalf("%s has no heading %q", specPath, heading)
	}
	_, after, ok = strings.Cut(after, "```\n")
	if !ok {
		t.Fatalf("%s: no code block under %q", specPath, heading)
	}
	block, _, ok := strings.Cut(after, "```\n")
	if !ok {
		t.Fatalf("%s: the code block under %q does not end", specPath, heading)
	}
	return strings.Split(strings.TrimRight(block, "\n"), "\n")
}

// internalPackages are the module's packages under internal/, and cmd/aw.
func internalPackages(t *testing.T) []string {
	var out []string
	for _, p := range modulePackages(listPackages(t)) {
		if r := rel(p.ImportPath); strings.HasPrefix(r, "internal/") || r == entryPoint {
			out = append(out, r)
		}
	}
	return out
}

// TestSpecNamesEveryPackage keeps §4.2 to the packages there are: each one is listed, and each
// one listed exists.
func TestSpecNamesEveryPackage(t *testing.T) {
	listed := map[string]bool{}
	top := ""
	for _, line := range specBlock(t, "### 4.2 Packages") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimSpace(line), " ")
		name = strings.TrimSuffix(name, "/")
		if !strings.HasPrefix(line, " ") {
			top = name
			if strings.HasPrefix(name, "cmd/") {
				listed[name] = true
			}
		} else if top == "internal" {
			listed["internal/"+name] = true
		}
	}
	have := internalPackages(t)
	for _, p := range have {
		if !listed[p] {
			t.Errorf("%s is not in §4.2 of plans/release-candidate.md", p)
		}
	}
	for p := range listed {
		if strings.HasPrefix(p, "internal/") || p == entryPoint {
			if !slices.Contains(have, p) {
				t.Errorf("§4.2 of plans/release-candidate.md lists %s, which holds no package", p)
			}
		}
	}
}

// TestImportsFollowTheLayers checks §4.3's layering against go list: every package is on one line,
// and imports only packages on lines below its own.
func TestImportsFollowTheLayers(t *testing.T) {
	layer := map[string]int{}
	for i, line := range specBlock(t, "### 4.3 Dependency direction") {
		if strings.TrimSpace(line) == "" {
			t.Fatal("§4.3's layering has a blank line")
		}
		for _, name := range strings.Split(line, "·") {
			name = strings.TrimSpace(name)
			p := "internal/" + name
			if name == entryPoint {
				p = name
			}
			if _, dup := layer[p]; dup {
				t.Errorf("§4.3 lists %s twice", name)
			}
			layer[p] = i
		}
	}
	for _, p := range modulePackages(listPackages(t)) {
		from := rel(p.ImportPath)
		if from == "internal/archtest" || !(strings.HasPrefix(from, "internal/") || from == entryPoint) {
			continue
		}
		lf, ok := layer[from]
		if !ok {
			t.Errorf("%s is on no line of §4.3 of plans/release-candidate.md", from)
			continue
		}
		for _, imp := range p.Imports {
			to := rel(imp)
			lt, ok := layer[to]
			if !ok {
				continue // outside internal/, such as the modules content
			}
			if lt <= lf {
				t.Errorf("%s imports %s, which §4.3 does not put below it", from, to)
			}
		}
	}
	for p := range layer {
		if !slices.Contains(internalPackages(t), p) {
			t.Errorf("§4.3 lists %s, which holds no package", p)
		}
	}
}
