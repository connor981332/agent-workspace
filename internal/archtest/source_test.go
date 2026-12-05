package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The source check enforces rules about the code itself, which go list cannot see: who constructs
// what, who calls what, which conventions are on their way out (plans/architecture.md, "The source
// check"). It parses non-test files only, without type checking, so it stays fast.
//
// A hard rule allows a pattern only in named packages. A ratchet is a count per package that may
// fall but not rise; when it falls, lower the table here, so that the table always says where
// things stand.

type sourceFile struct {
	dir  string // module-relative, e.g. internal/cli
	path string // module-relative file path
	fset *token.FileSet
	file *ast.File
}

func (s sourceFile) pos(p token.Pos) string {
	return s.path + ":" + strconv.Itoa(s.fset.Position(p).Line)
}

var (
	parseOnce   sync.Once
	parsedFiles []sourceFile
	parseErr    error
)

func moduleSource(t *testing.T) []sourceFile {
	t.Helper()
	parseOnce.Do(func() {
		root, err := filepath.Abs("../..")
		if err != nil {
			parseErr = err
			return
		}
		for _, top := range []string{"cmd", "internal"} {
			parseErr = filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() {
					if d.Name() == "testdata" {
						return filepath.SkipDir
					}
					return nil
				}
				if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
					return nil
				}
				fset := token.NewFileSet()
				f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution|parser.ParseComments)
				if err != nil {
					return err
				}
				rel, _ := filepath.Rel(root, path)
				rel = filepath.ToSlash(rel)
				parsedFiles = append(parsedFiles, sourceFile{dir: filepath.ToSlash(filepath.Dir(rel)), path: rel, fset: fset, file: f})
				return nil
			})
			if parseErr != nil {
				return
			}
		}
	})
	if parseErr != nil {
		t.Fatalf("parsing the module: %v", parseErr)
	}
	return parsedFiles
}

// finder returns the positions in one file where a pattern occurs.
type finder func(s sourceFile) []token.Pos

type hardRule struct {
	name    string
	why     string
	allowed []string // packages, with their subpackages, where the pattern may occur
	in      []string // when set, the only packages the rule covers
	find    finder
}

type ratchet struct {
	name  string
	why   string
	find  finder
	table map[string]int // package → the most it may have
}

var hardRules = []hardRule{
	{
		name:    "a lanes.Manager built by hand",
		why:     "app.Lanes wires every Manager the same way; one built field by field works only for the methods its builder thought of (plans/architecture.md, phase 2)",
		allowed: []string{"internal/lanes"},
		find:    compositeLiterals("lanes", "Manager", false),
	},
	{
		name:    "a broker.Broker built by hand",
		why:     "app.Broker wires the broker to the containers and extensions it needs; broker.ForConfig reads resources only (plans/architecture.md, phase 2)",
		allowed: []string{"internal/app", "internal/broker"},
		find:    compositeLiterals("broker", "Broker", false),
	},
	{
		name:    "a Manager's progress set by hand",
		why:     "app.ReportProgress sends it to ui.Out (plans/architecture.md, phase 2)",
		allowed: []string{"internal/app", "internal/lanes"},
		find:    assignments("", "Progress"),
	},
	{
		name:    "lanes.New",
		why:     "internal/app is where a Manager is wired (plans/architecture.md, phase 2)",
		allowed: []string{"internal/app"},
		find:    calls(func(c *ast.CallExpr) bool { return isCall(c, "lanes", "New") }),
	},
	{
		name:    "run.LogDir set",
		why:     "app.Open sets where Git's failure logs go, once (plans/architecture.md, phase 2)",
		allowed: []string{"internal/app"},
		find:    assignments("", "LogDir"),
	},
	{
		name:    "os.Setenv",
		why:     "a subprocess gets its environment passed to it; only cli's proxy to the pinned version marks the process itself (plans/architecture.md, phase 2)",
		allowed: []string{"internal/cli"},
		find:    calls(func(c *ast.CallExpr) bool { return isCall(c, "os", "Setenv") }),
	},
	{
		name:    "doctor run directly",
		why:     "app.Doctor gives doctor the lane checks of a Manager wired as every other is (plans/architecture.md, phase 2)",
		allowed: []string{"internal/app", "internal/doctor"},
		find: calls(func(c *ast.CallExpr) bool {
			return isCall(c, "doctor", "Run") || isCall(c, "doctor", "RunWith")
		}),
	},
	{
		name: "a subprocess started with os/exec",
		why:  "doctor runs Git through gitx/run, which never prompts, bounds the time and keeps the failure's output (plans/architecture.md, phase 2)",
		in:   []string{"internal/doctor"},
		find: calls(func(c *ast.CallExpr) bool {
			return isCall(c, "exec", "Command") || isCall(c, "exec", "CommandContext")
		}),
	},
	{
		name: "context.Background() without a comment saying why",
		why:  "work takes the caller's context, so that a stop reaches it; where it must outlive a stop, context.WithoutCancel(ctx) or a comment says so (plans/architecture.md, decision 7)",
		in:   []string{"internal/doctor", "internal/lifecycle", "internal/lanes", "internal/procs"},
		find: uncommentedCalls("context", "Background"),
	},
	{
		name:    "a list of harnesses or their directories",
		why:     "what aw knows about each harness is in internal/harness/descriptor, so that adding one touches the table and harness/launch only (plans/architecture.md, phase 3)",
		allowed: []string{"internal/harness/descriptor"},
		find:    harnessLists,
	},
	{
		name: "a program started with os/exec",
		why:  "subprocess bounds a run, keeps its standard error and says how it failed, as gitx/run does for Git; only the files in execAllowed start processes it cannot (plans/architecture.md, phase 3)",
		find: execCommands,
	},
	{
		name:    "a project's runner compared by name",
		why:     "config.Project.InContainer says where a project's commands run, and runners.Runner runs them there (plans/architecture.md, phase 3)",
		allowed: []string{"internal/config", "internal/runners"},
		find:    runnerComparisons,
	},
	{
		name:    "a session's liveness decided by hand",
		why:     "sessions.Running, Gone and LivePair are the one rule for whether a session is running (plans/architecture.md, phase 4)",
		allowed: []string{"internal/sessions", "internal/state"},
		find:    livenessChecks,
	},
	{
		name:    "SQL written by hand",
		why:     "state owns the schema: every query and write goes through a typed function there (plans/architecture.md, phase 4)",
		allowed: []string{"internal/state"},
		find:    sqlCalls,
	},
	{
		name:    "a session's identity read or written by hand",
		why:     "sessions reads and writes AW_SESSION and AW_SESSION_PID, so that identity is worked out once; ui reads AW_SESSION only to tell an agent from a person, and may not depend on state (plans/architecture.md, phase 4)",
		allowed: []string{"internal/sessions", "internal/ui"},
		find: stringLiterals(func(v string) bool {
			v = strings.TrimSuffix(v, "=")
			return v == "AW_SESSION" || v == "AW_SESSION_PID"
		}),
	},
	{
		name: "a command printing around ui.Out",
		why:  "commands render through ui.Out, which knows the terminal, its live region and the log; fmt may still fill a buffer (plans/architecture.md, phase 5)",
		in:   []string{"internal/cli"},
		find: rawPrints,
	},
	{
		name:    "a terminal check outside ui",
		why:     "ui decides what a terminal is, so that colour, redrawing and prompts agree (ui.Terminal, ui.Interactive) (plans/architecture.md, phase 5)",
		allowed: []string{"internal/ui"},
		find: calls(func(c *ast.CallExpr) bool {
			se, ok := c.Fun.(*ast.SelectorExpr)
			return ok && se.Sel.Name == "IsTerminal"
		}),
	},
	{
		name:    "a question asked by hand",
		why:     "ui.Ask and ui.Confirm are the one way to read an answer from a person (plans/architecture.md, phase 5)",
		allowed: []string{"internal/ui"},
		in:      []string{"internal/cli", "internal/app"},
		find: calls(func(c *ast.CallExpr) bool {
			se, ok := c.Fun.(*ast.SelectorExpr)
			return ok && se.Sel.Name == "ReadString"
		}),
	},
	{
		name:    "a component writing to this process's own streams",
		why:     "components take the writers and streams they use, so that app and cli decide where output goes; only the files in streamsAllowed pass the streams on as they are (plans/architecture.md, phase 5)",
		allowed: []string{"cmd/aw", "internal/cli", "internal/app", "internal/ui"},
		find:    processStreams,
	},
	{
		name:    "text cut at the arrow",
		why:     "read a message with problem.From, which knows where its fix starts (plans/architecture.md, phase 1)",
		allowed: []string{"internal/problem"},
		find: calls(func(c *ast.CallExpr) bool {
			return isCall(c, "strings", "Cut") && len(c.Args) == 2 && isStringLit(c.Args[1], " → ")
		}),
	},
}

var ratchets = []ratchet{
	{
		name: "messages with the fix after an arrow",
		why:  "a message and its fix are a problem.Problem, not text joined by an arrow (plans/architecture.md, phase 1)",
		find: stringLiterals(func(s string) bool { return strings.Contains(s, " → ") }),
		table: map[string]int{
			"internal/cli": 92, "internal/lanes": 91, "internal/runners": 35,
			"internal/providers": 19, "internal/harness": 14, "internal/app": 9,
			"internal/mux": 7, "internal/launcher": 6, "internal/broker": 5,
			"internal/workspace": 4, "internal/modules": 3, "internal/config": 2,
			"internal/compose": 3, "internal/upgrade": 2, "internal/procs": 2, "internal/inspect": 2, "internal/problem": 1,
		},
	},
}

func TestHardRules(t *testing.T) {
	files := moduleSource(t)
	for _, r := range hardRules {
		for _, s := range files {
			if under(s.dir, r.allowed) || (r.in != nil && !under(s.dir, r.in)) {
				continue
			}
			for _, p := range r.find(s) {
				if r.allowed == nil {
					t.Errorf("%s: %s in %s: %s", s.pos(p), r.name, strings.Join(r.in, ", "), r.why)
				} else {
					t.Errorf("%s: %s outside %s: %s", s.pos(p), r.name, strings.Join(r.allowed, ", "), r.why)
				}
			}
		}
	}
}

func TestRatchets(t *testing.T) {
	files := moduleSource(t)
	for _, r := range ratchets {
		counts := map[string]int{}
		where := map[string][]string{}
		for _, s := range files {
			for _, p := range r.find(s) {
				counts[s.dir]++
				where[s.dir] = append(where[s.dir], s.pos(p))
			}
		}
		dirs := make([]string, 0, len(counts)+len(r.table))
		for d := range counts {
			dirs = append(dirs, d)
		}
		for d := range r.table {
			if _, ok := counts[d]; !ok {
				dirs = append(dirs, d)
			}
		}
		sort.Strings(dirs)
		for _, d := range dirs {
			got, limit := counts[d], r.table[d]
			switch {
			case got > limit:
				t.Errorf("%s: %d %s, more than the %d allowed (%s). New ones: %s", d, got, r.name, limit, r.why, strings.Join(where[d], ", "))
			case got < limit:
				t.Errorf("%s: %d %s, fewer than the table's %d: lower it to %d in internal/archtest/source_test.go", d, got, r.name, limit, got)
			}
		}
	}
}

// stringLiterals finds string literals whose value matches.
func stringLiterals(match func(string) bool) finder {
	return func(s sourceFile) []token.Pos {
		var out []token.Pos
		ast.Inspect(s.file, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if v, err := strconv.Unquote(lit.Value); err == nil && match(v) {
					out = append(out, lit.Pos())
				}
			}
			return true
		})
		return out
	}
}

// calls finds call expressions that match.
func calls(match func(*ast.CallExpr) bool) finder {
	return func(s sourceFile) []token.Pos {
		var out []token.Pos
		ast.Inspect(s.file, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok && match(c) {
				out = append(out, c.Pos())
			}
			return true
		})
		return out
	}
}

// isCall reports whether c calls pkg.name.
func isCall(c *ast.CallExpr, pkg, name string) bool {
	se, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || se.Sel.Name != name {
		return false
	}
	id, ok := se.X.(*ast.Ident)
	return ok && id.Name == pkg
}

func isStringLit(e ast.Expr, want string) bool {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	v, err := strconv.Unquote(lit.Value)
	return err == nil && v == want
}

// compositeLiterals finds composite literals of pkg.typ (or typ, inside the package itself when
// local is true), including through &.
func compositeLiterals(pkg, typ string, local bool) finder {
	return func(s sourceFile) []token.Pos {
		var out []token.Pos
		ast.Inspect(s.file, func(n ast.Node) bool {
			if cl, ok := n.(*ast.CompositeLit); ok && isTypeName(cl.Type, pkg, typ, local) {
				out = append(out, cl.Pos())
			}
			return true
		})
		return out
	}
}

// assignments finds assignments to a field or variable named sel on any receiver (x.sel = …), or to
// pkg.sel when pkg is not "".
func assignments(pkg, sel string) finder {
	return func(s sourceFile) []token.Pos {
		var out []token.Pos
		ast.Inspect(s.file, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for _, l := range as.Lhs {
				se, ok := l.(*ast.SelectorExpr)
				if !ok || se.Sel.Name != sel {
					continue
				}
				if pkg == "" {
					out = append(out, l.Pos())
				} else if id, ok := se.X.(*ast.Ident); ok && id.Name == pkg {
					out = append(out, l.Pos())
				}
			}
			return true
		})
		return out
	}
}

func isTypeName(e ast.Expr, pkg, typ string, local bool) bool {
	switch x := e.(type) {
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		return ok && id.Name == pkg && x.Sel.Name == typ
	case *ast.Ident:
		return local && x.Name == typ
	}
	return false
}

// uncommentedCalls finds calls to pkg.name with no comment on their line or the line above.
func uncommentedCalls(pkg, name string) finder {
	return func(s sourceFile) []token.Pos {
		commented := map[int]bool{}
		for _, g := range s.file.Comments {
			for _, c := range g.List {
				commented[s.fset.Position(c.Pos()).Line] = true
			}
		}
		var out []token.Pos
		for _, p := range calls(func(c *ast.CallExpr) bool { return isCall(c, pkg, name) })(s) {
			if line := s.fset.Position(p).Line; !commented[line] && !commented[line-1] {
				out = append(out, p)
			}
		}
		return out
	}
}

// harnessWords are the harness names and directories a list of harnesses would hold.
var harnessWords = map[string]bool{
	"claude": true, "codex": true, "grok": true, "opencode": true,
	".claude": true, ".codex": true, ".grok": true, ".opencode": true, ".agents": true,
}

// harnessLists finds slice and array literals that name two or more harnesses or their directories.
func harnessLists(s sourceFile) []token.Pos {
	var out []token.Pos
	ast.Inspect(s.file, func(n ast.Node) bool {
		cl, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if _, isList := cl.Type.(*ast.ArrayType); !isList {
			return true
		}
		found := map[string]bool{}
		ast.Inspect(cl, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if v, err := strconv.Unquote(lit.Value); err == nil && harnessWords[strings.TrimSuffix(v, "/")] {
					found[strings.TrimSuffix(v, "/")] = true
				}
			}
			return true
		})
		if len(found) >= 2 {
			out = append(out, cl.Pos())
		}
		return true
	})
	return out
}

// runnerComparisons finds x.Runner == "…" and x.Runner != "…".
func runnerComparisons(s sourceFile) []token.Pos {
	var out []token.Pos
	ast.Inspect(s.file, func(n ast.Node) bool {
		b, ok := n.(*ast.BinaryExpr)
		if !ok || (b.Op != token.EQL && b.Op != token.NEQ) {
			return true
		}
		for _, pair := range [][2]ast.Expr{{b.X, b.Y}, {b.Y, b.X}} {
			if se, ok := pair[0].(*ast.SelectorExpr); ok && se.Sel.Name == "Runner" {
				if lit, ok := pair[1].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					out = append(out, b.Pos())
				}
			}
		}
		return true
	})
	return out
}

// execAllowed are the files that may start a process with os/exec, each with the reason
// subprocess does not fit it.
var execAllowed = map[string]string{
	"internal/subprocess/subprocess.go": "the helper itself",
	"internal/gitx/run/run.go":          "Git's own helper, with its prompts turned off",
	"internal/runners/host.go":          "a command attached to the person's terminal, whose exit status aw passes on",
	"internal/procs/procs.go":           "a server in a session of its own, which outlives aw",
	"internal/procs/keeper.go":          "the keeper shares the terminal and forwards signals to the command's process group",
	"internal/lifecycle/lifecycle.go":   "a lifecycle step runs in its own process group, which a timeout or a stop signals",
	"internal/lifecycle/prereq.go":      "a prerequisite check's process group is killed when it takes too long",
	"internal/app/lifecycle.go":         "background setup is started detached, and outlives the command that started it",
}

// execCommands finds exec.Command and exec.CommandContext outside execAllowed.
func execCommands(s sourceFile) []token.Pos {
	if _, ok := execAllowed[s.path]; ok {
		return nil
	}
	return calls(func(c *ast.CallExpr) bool {
		return isCall(c, "exec", "Command") || isCall(c, "exec", "CommandContext")
	})(s)
}

// TestExecAllowedExists keeps execAllowed to files that still start a process.
func TestExecAllowedExists(t *testing.T) {
	found := map[string]bool{}
	for _, s := range moduleSource(t) {
		if _, ok := execAllowed[s.path]; ok {
			if len(calls(func(c *ast.CallExpr) bool {
				return isCall(c, "exec", "Command") || isCall(c, "exec", "CommandContext")
			})(s)) > 0 {
				found[s.path] = true
			}
		}
	}
	for path := range execAllowed {
		if !found[path] {
			t.Errorf("%s no longer starts a process with os/exec: remove it from execAllowed", path)
		}
	}
}

// livenessChecks finds comparisons with state.SessionActive, and x.Alive() with no arguments, the
// method of a state.Session.
func livenessChecks(s sourceFile) []token.Pos {
	var out []token.Pos
	ast.Inspect(s.file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BinaryExpr:
			if n.Op == token.EQL || n.Op == token.NEQ {
				for _, e := range []ast.Expr{n.X, n.Y} {
					if se, ok := e.(*ast.SelectorExpr); ok && se.Sel.Name == "SessionActive" {
						if id, ok := se.X.(*ast.Ident); ok && id.Name == "state" {
							out = append(out, n.Pos())
						}
					}
				}
			}
		case *ast.CallExpr:
			if se, ok := n.Fun.(*ast.SelectorExpr); ok && se.Sel.Name == "Alive" && len(n.Args) == 0 {
				out = append(out, n.Pos())
			}
		}
		return true
	})
	return out
}

// sqlCalls finds Exec, Query and QueryRow calls, and their Context forms, whose first argument
// after any context is a string literal.
func sqlCalls(s sourceFile) []token.Pos {
	methods := map[string]int{"Exec": 0, "Query": 0, "QueryRow": 0, "ExecContext": 1, "QueryContext": 1, "QueryRowContext": 1}
	return calls(func(c *ast.CallExpr) bool {
		se, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		i, ok := methods[se.Sel.Name]
		if !ok || len(c.Args) <= i {
			return false
		}
		lit, ok := c.Args[i].(*ast.BasicLit)
		return ok && lit.Kind == token.STRING
	})(s)
}

// rawPrints finds fmt.Print, Println and Printf, and fmt.Fprint, Fprintln and Fprintf to anything
// but a buffer being filled (&b).
func rawPrints(s sourceFile) []token.Pos {
	return calls(func(c *ast.CallExpr) bool {
		for _, name := range []string{"Print", "Println", "Printf"} {
			if isCall(c, "fmt", name) {
				return true
			}
		}
		for _, name := range []string{"Fprint", "Fprintln", "Fprintf"} {
			if isCall(c, "fmt", name) && len(c.Args) > 0 {
				_, buffer := c.Args[0].(*ast.UnaryExpr)
				return !buffer
			}
		}
		return false
	})(s)
}

// streamsAllowed are the files outside cli, app and ui that use os.Stdin, os.Stdout or os.Stderr,
// each with the reason.
var streamsAllowed = map[string]string{
	"internal/harness/githook.go": "Git runs the hook; it hands Git's own streams to the team's hook it chains to",
}

// processStreams finds os.Stdin, os.Stdout and os.Stderr outside streamsAllowed.
func processStreams(s sourceFile) []token.Pos {
	if _, ok := streamsAllowed[s.path]; ok {
		return nil
	}
	var out []token.Pos
	ast.Inspect(s.file, func(n ast.Node) bool {
		if se, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := se.X.(*ast.Ident); ok && id.Name == "os" && (se.Sel.Name == "Stdin" || se.Sel.Name == "Stdout" || se.Sel.Name == "Stderr") {
				out = append(out, se.Pos())
			}
		}
		return true
	})
	return out
}
