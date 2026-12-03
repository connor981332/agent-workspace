// Package archtest checks the dependency rules in plans/release-candidate.md §4.3 with go list, so
// that they hold without anyone remembering them.
package archtest

import (
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path"
	"slices"
	"strings"
	"testing"
)

const module = "github.com/connor981332/agent-workspace"

// Leaves import only other leaves (rule 1).
var leaves = []string{
	"internal/config", "internal/state", "internal/workspace", "internal/gitx", "internal/gitx/run",
	"internal/extproto", "internal/platform", "internal/ui", "internal/timing", "internal/problem",
	"internal/harness/descriptor", "internal/subprocess", "internal/sessions",
}

// The hot path (rule 3). Subpackages are included, except the ones in hotPathExcluded, which exist
// so that subprocess work has somewhere to live off the hot path.
var (
	hotPath = []string{
		"internal/harness", "internal/policy", "internal/shell", "internal/config", "internal/state",
		"internal/sessions", "internal/workspace", "internal/gitx", "internal/problem",
	}
	hotPathExcluded = []string{"internal/harness/launch", "internal/gitx/run"}
)

// forbiddenOnHotPath may not be imported by a hot-path package, directly or transitively.
var forbiddenOnHotPath = []string{"os/exec", "net", "net/http"}

// hotPathAllowlist are third-party packages the hot path may depend on although they import a
// forbidden package (§4.3, rule 3). The walk does not descend into them. Each entry is reviewed:
//
//   - modernc.org/libc: the C library under modernc.org/sqlite. It imports os/exec for system() and
//     popen(), which SQLite never calls.
//   - github.com/google/uuid: used by modernc.org/libc. It imports net for node IDs from network
//     interfaces, which the library's version-4 UUIDs do not use.
var hotPathAllowlist = []string{"modernc.org/libc", "github.com/google/uuid"}

// entryPoint is cmd/aw. It links the whole command tree (cobra's flag library imports net, and the
// CLI will reach os/exec through app), so rule 3 holds for its own imports only. Its dispatch keeps
// the command tree off the hot path at run time (rule 4).
const entryPoint = "cmd/aw"

type pkg struct {
	ImportPath string
	Imports    []string
	Deps       []string
	Standard   bool
}

func listPackages(t *testing.T) []pkg {
	t.Helper()
	cmd := exec.Command("go", "list", "-deps", "-json", module+"/...")
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			t.Fatalf("go list: %v\n%s", err, exitErr.Stderr)
		}
		t.Fatalf("go list: %v", err)
	}
	var pkgs []pkg
	dec := json.NewDecoder(strings.NewReader(string(out)))
	for {
		var p pkg
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("decoding go list output: %v", err)
		}
		pkgs = append(pkgs, p)
	}
	if len(pkgs) == 0 {
		t.Fatal("go list found no packages")
	}
	return pkgs
}

// rel returns the path inside the module, or "" for a package outside it.
func rel(importPath string) string {
	if importPath == module {
		return "."
	}
	if r, ok := strings.CutPrefix(importPath, module+"/"); ok {
		return r
	}
	return ""
}

// under reports whether p is one of roots or a subpackage of one.
func under(p string, roots []string) bool {
	return slices.ContainsFunc(roots, func(r string) bool { return p == r || strings.HasPrefix(p, r+"/") })
}

func isHotPath(p string) bool { return under(p, hotPath) && !under(p, hotPathExcluded) }

// modulePackages are the module's own packages from the full dependency list.
func modulePackages(all []pkg) []pkg {
	var out []pkg
	for _, p := range all {
		if rel(p.ImportPath) != "" {
			out = append(out, p)
		}
	}
	return out
}

func TestLeavesImportOnlyLeaves(t *testing.T) {
	for _, p := range modulePackages(listPackages(t)) {
		from := rel(p.ImportPath)
		if !under(from, leaves) {
			continue
		}
		for _, imp := range p.Imports {
			if to := rel(imp); to != "" && !under(to, leaves) {
				t.Errorf("leaf %s imports %s, which is not a leaf", from, to)
			}
		}
	}
}

func TestComponentsDoNotImportAppOrCLI(t *testing.T) {
	for _, p := range modulePackages(listPackages(t)) {
		from := rel(p.ImportPath)
		if from == entryPoint || under(from, []string{"internal/cli"}) {
			continue
		}
		for _, imp := range p.Imports {
			to := rel(imp)
			if under(to, []string{"internal/cli"}) || (under(to, []string{"internal/app"}) && !under(from, []string{"internal/app"})) {
				t.Errorf("%s imports %s; flows across components belong in internal/app", from, to)
			}
		}
	}
}

func TestHotPathHasNoSubprocessOrNetwork(t *testing.T) {
	all := listPackages(t)
	byPath := map[string]pkg{}
	for _, p := range all {
		byPath[p.ImportPath] = p
	}
	for _, p := range modulePackages(all) {
		from := rel(p.ImportPath)
		switch {
		case from == entryPoint:
			for _, bad := range forbiddenOnHotPath {
				if slices.Contains(p.Imports, bad) {
					t.Errorf("%s imports %s directly; move that code behind the command tree", from, bad)
				}
			}
		case isHotPath(from):
			for _, chain := range forbiddenChains(p.ImportPath, byPath) {
				t.Errorf("hot-path package %s reaches %s", from, strings.Join(chain, " → "))
			}
		}
	}
}

// forbiddenChains walks the imports from start, not descending into allowlisted packages, and
// returns one import chain to each forbidden package it reaches.
func forbiddenChains(start string, byPath map[string]pkg) [][]string {
	var chains [][]string
	seen := map[string]bool{}
	var walk func(path string, chain []string)
	walk = func(path string, chain []string) {
		if seen[path] {
			return
		}
		seen[path] = true
		chain = append(chain, path)
		if slices.Contains(forbiddenOnHotPath, path) {
			chains = append(chains, slices.Clone(chain))
			return
		}
		if slices.Contains(hotPathAllowlist, path) {
			return
		}
		for _, imp := range byPath[path].Imports {
			walk(imp, chain)
		}
	}
	walk(start, nil)
	return chains
}

func TestAllowlistIsStillNeeded(t *testing.T) {
	all := listPackages(t)
	used := map[string]bool{}
	for _, p := range all {
		used[p.ImportPath] = true
	}
	for _, a := range hotPathAllowlist {
		if !used[a] {
			t.Errorf("%s is allowlisted for the hot path but nothing depends on it any more: remove it from hotPathAllowlist", a)
		}
	}
}

// TestRulesSeeTheTree guards the test itself: if the module path or layout changed and go list
// stopped matching, every rule above would pass vacuously.
func TestRulesSeeTheTree(t *testing.T) {
	var found bool
	for _, p := range listPackages(t) {
		if rel(p.ImportPath) == entryPoint {
			found = true
		}
	}
	if !found {
		t.Fatalf("go list did not report %s/%s", module, entryPoint)
	}
}

func TestClassification(t *testing.T) {
	cases := map[string]bool{
		"internal/gitx":           true,
		"internal/gitx/run":       false,
		"internal/harness/claude": true,
		"internal/harness/launch": false,
		"internal/harnessx":       false,
		"internal/cli":            false,
		"cmd/aw":                  false,
	}
	for p, want := range cases {
		if got := isHotPath(p); got != want {
			t.Errorf("isHotPath(%q) = %v, want %v", p, got, want)
		}
	}
}

// cliForbidden are the packages that do work cli leaves to internal/app: cli parses flags, calls a
// flow and renders its result (plans/architecture.md, phase 2).
var cliForbidden = []string{
	"os/exec", "internal/gitx/run", "internal/subprocess", "internal/procs", "internal/runners", "internal/providers",
	"internal/extproto", "internal/sandbox", "internal/compose", "internal/platform", "internal/mux",
	"internal/harness/launch",
}

// cliComponents are the components cli still imports besides app and the leaves, and why. A new
// one needs a reason here; one cli no longer imports must go.
var cliComponents = map[string]string{
	"internal/lanes":     "the lane, status and claim types it renders, and the Manager's read-only queries",
	"internal/lifecycle": "setup's step states and the lazy-setup switch it reports on",
	"internal/launcher":  "the pin's paths and the release lookups aw upgrade reports",
	"internal/audit":     "the suggestions and changelog aw audit walks through with the human",
	"internal/doctor":    "the report type and statuses it renders; app.Doctor runs the checks",
	"internal/shell":     "quoting a path in a command it prints",
	"internal/policy":    "which commands are owner-only, for refusing them outside the hook",
	"internal/plans":     "aw plan's files, which are the command's own subject",
	"internal/broker":    "the holder type and the not-held error it maps to output",
	"internal/upgrade":   "the changelog entries aw upgrade shows",
	"internal/modules":   "the module catalogue aw modules lists",
	"internal/inspect":   "the preflight findings aw inspect renders",
}

func TestCLIGoesThroughApp(t *testing.T) {
	imported := map[string]bool{}
	for _, p := range modulePackages(listPackages(t)) {
		if rel(p.ImportPath) != "internal/cli" {
			continue
		}
		for _, imp := range p.Imports {
			to := rel(imp)
			if to == "" {
				to = imp
			}
			switch {
			case slices.Contains(cliForbidden, to):
				t.Errorf("internal/cli imports %s; the work it does belongs in a flow in internal/app (plans/architecture.md, phase 2)", to)
			case strings.HasPrefix(to, "internal/") && to != "internal/app" && !under(to, leaves):
				imported[to] = true
				if cliComponents[to] == "" {
					t.Errorf("internal/cli imports %s: call it through internal/app, or add it to cliComponents with the reason", to)
				}
			}
		}
	}
	for c := range cliComponents {
		if !imported[c] {
			t.Errorf("internal/cli no longer imports %s: remove it from cliComponents", c)
		}
	}
}

// TestListedPackagesExist keeps every list in this file to packages that exist, so that a rule
// about a package checks real code: the hot path once listed internal/sessions before there was one.
func TestListedPackagesExist(t *testing.T) {
	exists := map[string]bool{}
	for _, p := range modulePackages(listPackages(t)) {
		// An entry covers its subpackages, so a directory of packages counts as one.
		for r := rel(p.ImportPath); r != "." && r != ""; r = path.Dir(r) {
			exists[r] = true
		}
	}
	lists := map[string][]string{"leaves": leaves, "hotPath": hotPath, "hotPathExcluded": hotPathExcluded, "cliForbidden": cliForbidden}
	for c := range cliComponents {
		lists["cliComponents"] = append(lists["cliComponents"], c)
	}
	for name, list := range lists {
		for _, p := range list {
			if strings.HasPrefix(p, "internal/") && !exists[p] {
				t.Errorf("%s lists %s, which holds no package", name, p)
			}
		}
	}
}
