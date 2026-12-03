// Package inspect gathers facts about a workspace's projects, deterministically and without running
// anything but read-only Git (onboarding.md, "Facts first"), and the findings of the readiness audit
// that a program can check (R89). It changes nothing.
package inspect

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/evidence"
	"github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/harness/descriptor"
	"github.com/connor981332/agent-workspace/internal/problem"
)

// Project is what could be found out about one project.
type Project struct {
	Name         string            `json:"name"`
	Directory    string            `json:"directory"`
	Stacks       []string          `json:"stacks"`
	Lockfiles    []string          `json:"lockfiles"`
	Scripts      map[string]string `json:"scripts,omitempty"`
	Procfile     map[string]string `json:"procfile,omitempty"`
	Compose      []string          `json:"compose,omitempty"`
	Devcontainer bool              `json:"devcontainer"`
	Mobile       []string          `json:"mobile,omitempty"`
	EnvVars      []string          `json:"env_vars,omitempty"`
	Ports        []int             `json:"ports,omitempty"`
	Findings     []Finding         `json:"findings"`
	// What creating a lane will run into, from Preflight.
	CheckoutHook string   `json:"checkout_hook,omitempty"` // the repository's own post-checkout hook
	LocalFiles   []string `json:"undeclared_local_files,omitempty"`
	// LocalFilesTotal counts them all, when LocalFiles holds only the first maxLocalFiles.
	LocalFilesTotal int `json:"undeclared_local_files_total,omitempty"`
	// LocalGroups are all of them, with repeats collapsed into globs, and SuggestGenerated what
	// generated could say for the ones that look like test output, logs or build state.
	LocalGroups      []FileGroup `json:"undeclared_local_groups,omitempty"`
	SuggestGenerated []string    `json:"suggested_generated,omitempty"`
	MissingTools     []string    `json:"missing_tools,omitempty"`
	Missing          []string    `json:"missing_declared_files,omitempty"`
}

// Finding is one thing a project must change to work well in lanes, with its fix.
type Finding struct {
	Kind    string `json:"kind"`
	Project string `json:"project"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	Message string `json:"message"`
	Fix     string `json:"fix"`
}

// Problem is the finding's message and fix.
func (f Finding) Problem() problem.Problem { return problem.Problem{What: f.Message, Fix: f.Fix} }

var skipDirs = []string{".git", ".worktrees", "node_modules", "vendor", "dist", "build", "tmp", "target", ".venv", "log", "coverage"}

var sourceExt = []string{".js", ".jsx", ".ts", ".tsx", ".mjs", ".rb", ".py", ".go", ".java", ".kt", ".php", ".rs", ".yml", ".yaml", ".toml", ".json", ".erb", ".env", ".sh"}

var (
	hardcodedPort = regexp.MustCompile(`\b(?:localhost|127\.0\.0\.1):(\d{2,5})\b`)
	envRead       = regexp.MustCompile(`process\.env\.([A-Z_][A-Z0-9_]*)|ENV\[['"]([A-Z_][A-Z0-9_]*)['"]\]|ENV\.fetch\(['"]([A-Z_][A-Z0-9_]*)['"]|os\.Getenv\("([A-Z_][A-Z0-9_]*)"\)|os\.environ(?:\.get\(|\[)['"]([A-Z_][A-Z0-9_]*)['"]`)
	fixedDatabase = regexp.MustCompile(`^\s*database:\s*([A-Za-z0-9_.-]+)\s*$`)
	fixedRedis    = regexp.MustCompile(`redis://[^\s'"]*/\d+\b`)
	cookieDomain  = regexp.MustCompile(`(?i)\bdomain['"]?\s*[:=]>?\s*['"]\.?localhost['"]`)
	idempotency   = regexp.MustCompile(`(?i)idempotency[_-]?key`)
	absolutePath  = regexp.MustCompile(`['"=:\s](/(?:home|Users)/[A-Za-z0-9._-]+/)`)
	secretPrinted = regexp.MustCompile(`(?i)(console\.log|puts|print|logger\.\w+)\(?.*(secret|api_?key|password)`)
)

// Scan inspects one project's directory. private are the files the project declares as secrets or
// local files: they, their backups and every gitignored file are not read, since aw keeps agents
// from reading secrets and its findings land in an agent's transcript (plans/dogfood-0.4.md,
// decision 8). A local file is not code the project commits, so a finding there is no use anyway.
func Scan(ctx context.Context, name, dir, rel string, private []string) (*Project, error) {
	p := &Project{Name: name, Directory: rel, Findings: []Finding{}}
	exists := func(f string) bool { _, err := os.Stat(filepath.Join(dir, f)); return err == nil }
	for file, stack := range map[string]string{"package.json": "node", "Gemfile": "ruby", "go.mod": "go", "pyproject.toml": "python", "requirements.txt": "python", "Cargo.toml": "rust", "composer.json": "php", "pom.xml": "java"} {
		if exists(file) && !slices.Contains(p.Stacks, stack) {
			p.Stacks = append(p.Stacks, stack)
		}
	}
	slices.Sort(p.Stacks)
	for _, f := range []string{"package-lock.json", "pnpm-lock.yaml", "yarn.lock", "Gemfile.lock", "go.sum", "poetry.lock", "uv.lock", "Cargo.lock", "composer.lock"} {
		if exists(f) {
			p.Lockfiles = append(p.Lockfiles, f)
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(data, &pkg) == nil {
			p.Scripts = pkg.Scripts
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "Procfile")); err == nil {
		p.Procfile = map[string]string{}
		for _, line := range strings.Split(string(data), "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && !strings.HasPrefix(k, "#") {
				p.Procfile[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}
	for _, f := range []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"} {
		if exists(f) {
			p.Compose = append(p.Compose, f)
		}
	}
	p.Devcontainer = exists(".devcontainer/devcontainer.json") || exists(".devcontainer.json")
	if exists("android/build.gradle") || exists("build.gradle.kts") || exists("settings.gradle.kts") || exists("android") {
		p.Mobile = append(p.Mobile, "android")
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "*.xcodeproj")); len(matches) > 0 || exists("ios") {
		p.Mobile = append(p.Mobile, "ios")
	}
	env, ports := map[string]bool{}, map[int]bool{}
	notRead := NotReadable(ctx, dir, private)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != dir && slices.Contains(skipDirs, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 512*1024 || !source(d.Name()) {
			return nil
		}
		relFile, _ := filepath.Rel(dir, path)
		if evidence.Declared(filepath.ToSlash(relFile), notRead) {
			return nil
		}
		scanFile(p, path, filepath.ToSlash(relFile), env, ports)
		return nil
	})
	p.EnvVars = slices.Sorted(keysOf(env))
	for port := range ports {
		p.Ports = append(p.Ports, port)
	}
	slices.Sort(p.Ports)
	return p, err
}

// backupSuffixes are what editors and tools add to a file they copy, such as .env.bak.
var backupSuffixes = []string{".bak", ".orig", ".old", ".swp", "~"}

// NotReadable lists what Scan, and aw rehearse's isolation check, do not read in a project: its declared private files, their
// backups, and its gitignored files and directories. A directory that is not a repository has
// nothing gitignored.
func NotReadable(ctx context.Context, dir string, private []string) []string {
	var out []string
	for _, f := range private {
		f = strings.TrimPrefix(f, "/")
		out = append(out, f)
		for _, s := range backupSuffixes {
			out = append(out, f+s)
		}
	}
	if listed, err := run.In(dir).Run(ctx, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory"); err == nil {
		for _, e := range strings.Split(strings.TrimRight(listed, "\n"), "\n") {
			if e != "" {
				out = append(out, "/"+e) // anchored: an ignored entry is a path, not a name at any depth
			}
		}
	}
	return out
}

// shellWords are builtins and keywords, which name no program to install.
var shellWords = []string{"if", "then", "else", "elif", "fi", "for", "while", "until", "do", "done", "case", "esac", "in", "cd", "test", "[", "[[", "echo", "printf", "true", "false", "export", "set", "unset", "exit", "return", "source", ".", ":", "exec", "command", "env", "time", "eval", "read", "shift", "trap", "wait", "type"}

var commandSeparator = regexp.MustCompile(`&&|\|\||[;|&\n()]|\{ |\}`)

// commandTools are the programs a shell command runs: the first word of each command in a list or
// pipeline, past grouping, negation, variable assignments and exec. A word naming a path or holding
// a variable is not a tool to look up.
func commandTools(cmd string) []string {
	var out []string
	for _, part := range commandSeparator.Split(cmd, -1) {
		for _, w := range strings.Fields(part) {
			w = strings.Trim(w, "{}!")
			if w == "" || (strings.Contains(w, "=") && !strings.HasPrefix(w, "=")) || slices.Contains([]string{"exec", "command", "env", "time", "if", "then", "else", "elif", "while", "until", "do"}, w) {
				continue
			}
			if !slices.Contains(shellWords, w) && !strings.ContainsAny(w, "/$`'\"\\*?") {
				out = append(out, w)
			}
			break
		}
	}
	return out
}

// stackTools are the programs a project of each stack is likely to need.
var stackTools = map[string][]string{"node": {"node"}, "ruby": {"ruby", "bundle"}, "go": {"go"}, "python": {"python3"}, "rust": {"cargo"}, "php": {"php", "composer"}, "java": {"java"}}

// notLocalConfig are ignored directories that hold build output or caches, not a person's settings.
var notLocalConfig = []string{".next", ".cache", ".gradle", ".idea", ".vscode", ".bundle", ".turbo", ".nuxt", ".pytest_cache", ".mypy_cache", ".terraform", ".aw", ".DS_Store", "Pods", "DerivedData"}

const maxLocalFiles = 50

// maxGroupsShown is how many groups a line names before it counts the rest.
const maxGroupsShown = 15

// Preflight adds what lanes will run into, before anything is created: checkout hooks, gitignored
// files a fresh worktree would lack, and tools that are not installed.
func Preflight(ctx context.Context, owner string, c *config.Config, projects []*Project) {
	for _, p := range projects {
		pr := c.Projects[p.Name]
		dir := filepath.Join(owner, pr.Directory)
		if pr.PostCheckout != "skip" && pr.Lanes != "shared" {
			p.CheckoutHook = run.HookPath(ctx, dir, "post-checkout")
		}
		declared := slices.Concat(pr.Secrets, pr.LocalFiles)
		for _, f := range declared {
			if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
				p.Missing = append(p.Missing, f)
			}
		}
		all := ignoredLocal(ctx, dir, declared, pr.Generated)
		p.LocalFiles = all[:min(len(all), maxLocalFiles)]
		if len(all) > maxLocalFiles {
			p.LocalFilesTotal = len(all)
		}
		p.LocalGroups = groupFiles(all)
		p.SuggestGenerated = suggestGenerated(p.LocalGroups)
		tools := slices.Clone(stackToolsOf(p.Stacks))
		hooks := []string{pr.Install}
		for _, h := range []*config.Hook{pr.Lifecycle.Prepare, pr.Lifecycle.Setup, pr.Lifecycle.Reset} {
			if h != nil {
				hooks = append(hooks, h.Run)
			}
		}
		for _, h := range hooks {
			tools = append(tools, commandTools(h)...)
		}
		slices.Sort(tools)
		for _, t := range slices.Compact(tools) {
			if _, err := exec.LookPath(t); err != nil {
				p.MissingTools = append(p.MissingTools, t)
			}
		}
	}
}

func stackToolsOf(stacks []string) []string {
	var out []string
	for _, s := range stacks {
		out = append(out, stackTools[s]...)
	}
	return out
}

// ignoredLocal lists the gitignored files in the owner checkout that a new worktree would not have
// and that nothing declares. Build output and dependency directories are left out, and so is
// anything generated, local_files or secrets cover, matched as aw sweep matches them.
func ignoredLocal(ctx context.Context, dir string, declared, generated []string) []string {
	listed, err := run.In(dir).Run(ctx, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "--no-empty-directory")
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range strings.Split(strings.TrimRight(listed, "\n"), "\n") {
		name := path.Base(strings.TrimSuffix(e, "/"))
		isDir := strings.HasSuffix(e, "/")
		switch {
		case e == "", slices.Contains(skipDirs, name), slices.Contains(notLocalConfig, name), evidence.Declared(e, generated, declared):
			continue
		case isDir && !strings.HasPrefix(name, "."): // a directory of output, or a project's own tree
			continue
		case slices.ContainsFunc(declared, func(d string) bool { return d == e || strings.HasPrefix(d, e) }):
			continue
		}
		out = append(out, e)
	}
	return out
}

// DropAccepted removes the findings in files a person has reviewed, and says how many it removed.
// The keys follow .gitignore's rules, as generated and local_files do (evidence.Declared): ** spans
// any number of directories wherever it is, and a pattern without a slash matches at any depth.
func (p *Project) DropAccepted(accepted map[string]string) int {
	patterns := slices.Collect(maps.Keys(accepted))
	before := len(p.Findings)
	p.Findings = slices.DeleteFunc(p.Findings, func(f Finding) bool {
		return evidence.Declared(f.File, patterns)
	})
	return before - len(p.Findings)
}

// PreflightLines says what Preflight found, one thing per line.
func (p *Project) PreflightLines() []string {
	var out []string
	if p.CheckoutHook != "" {
		out = append(out, "has a post-checkout hook, which will run as a retryable setup step of each lane (post_checkout = \"skip\" turns it off): "+p.CheckoutHook)
	}
	if len(p.LocalGroups) > 0 {
		shown := p.LocalGroups[:min(len(p.LocalGroups), maxGroupsShown)]
		parts := make([]string, len(shown))
		for i, g := range shown {
			parts[i] = g.describe()
		}
		more := ""
		if n := len(p.LocalGroups) - len(shown); n > 0 {
			more = fmt.Sprintf(", and %d more (aw inspect --json lists them)", n)
		}
		out = append(out, "gitignored files a new lane would not have: "+strings.Join(parts, ", ")+more+" → declare the ones it needs in local_files, or in secrets if an agent must not read them, and what builds or tests make in generated")
	}
	if len(p.SuggestGenerated) > 0 {
		out = append(out, fmt.Sprintf("these look like test output, logs or build state; generated = [%s] would stop them keeping lanes (a suggestion: nothing is changed)", quoteList(p.SuggestGenerated)))
	}
	if len(p.Missing) > 0 {
		out = append(out, "declared but not in the owner checkout: "+strings.Join(p.Missing, ", ")+" → get them from your team")
	}
	if len(p.MissingTools) > 0 {
		out = append(out, "tools it needs that are not installed: "+strings.Join(p.MissingTools, ", "))
	}
	return out
}

func keysOf(m map[string]bool) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func source(name string) bool {
	if strings.HasPrefix(name, ".env") {
		return true
	}
	return slices.Contains(sourceExt, filepath.Ext(name))
}

// harnessConfig are agent harnesses' own settings. A localhost URL in them is a permission or a tool
// setting, never a port the application listens on.
var harnessConfig = func() []string {
	var out []string
	for _, d := range descriptor.All() {
		out = append(out, d.Settings...)
	}
	return out
}()

func isHarnessConfig(file string) bool {
	return slices.ContainsFunc(harnessConfig, func(p string) bool {
		if strings.HasSuffix(p, "/") {
			return strings.HasPrefix(file, p) || strings.Contains(file, "/"+p)
		}
		return file == p || strings.HasSuffix(file, "/"+p)
	})
}

// writtenByAW says whether a line is the header aw puts on the files it generates, such as the
// devcontainer Compose fragment. Their ports are the lanes' own, which aw assigns and checks.
func writtenByAW(line string) bool {
	line = strings.TrimSpace(line)
	for _, c := range []string{"#", "//"} {
		if rest, ok := strings.CutPrefix(line, c); ok && strings.HasPrefix(strings.TrimSpace(rest), "Written by aw") {
			return true
		}
	}
	return false
}

func isTest(file string) bool {
	return strings.Contains(file, "test") || strings.Contains(file, "spec") || strings.Contains(file, "fixture")
}

func scanFile(p *Project, path, file string, env map[string]bool, ports map[int]bool) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	add := func(n int, kind, message, fix string) {
		p.Findings = append(p.Findings, Finding{Kind: kind, Project: p.Name, File: file, Line: n, Message: message, Fix: fix})
	}
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 64*1024), 1024*1024)
	ownPorts := isHarnessConfig(file)
	for n := 1; s.Scan(); n++ {
		line := s.Text()
		if n == 1 && writtenByAW(line) {
			ownPorts = true
		}
		for _, m := range envRead.FindAllStringSubmatch(line, -1) {
			for _, g := range m[1:] {
				if g != "" {
					env[g] = true
				}
			}
		}
		if isTest(file) {
			continue
		}
		if m := hardcodedPort.FindStringSubmatch(line); m != nil && !ownPorts && !strings.Contains(line, "ENV") && !strings.Contains(line, "process.env") {
			port := 0
			for _, c := range m[1] {
				port = port*10 + int(c-'0')
			}
			ports[port] = true
			add(n, "hardcoded-port", m[0]+" is written into the code, so two lanes would use the same port", "read the port from the environment; aw gives each lane its own")
		}
		if m := fixedDatabase.FindStringSubmatch(line); m != nil && strings.HasSuffix(file, "database.yml") {
			add(n, "fixed-database", "the database name "+m[1]+" does not vary by lane", "make it depend on AW_LANE, for example "+m[1]+`<%= ENV["AW_LANE"] %>`)
		}
		if fixedRedis.MatchString(line) && !strings.Contains(line, "ENV") {
			add(n, "fixed-redis", "a Redis database number is written into the code", "read the Redis URL from the environment")
		}
		if cookieDomain.MatchString(line) {
			add(n, "cookie-domain", "cookies are scoped to localhost, so lanes on different ports share them", "scope them to the lane's hostname, AW_HOSTNAME")
		}
		if idempotency.MatchString(line) && strings.Contains(strings.ToLower(line), "id") && !strings.Contains(strings.ToLower(line), "created") && !strings.Contains(strings.ToLower(line), "time") && !strings.Contains(strings.ToLower(line), "uuid") {
			add(n, "idempotency-key", "an idempotency key built from a record's ID can repeat across lanes restored from one snapshot", "add something unique to the record's lifetime, such as its creation time")
		}
		if m := absolutePath.FindStringSubmatch(line); m != nil {
			add(n, "absolute-path", m[1]+" names one machine's path, which differs between host and container", "derive it from the project's own directory")
		}
		if secretPrinted.MatchString(line) {
			add(n, "secret-logged", "this looks like it prints a secret", "do not log it; tools that need a secret read it themselves")
		}
	}
}

func quoteList(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(q, ", ")
}
