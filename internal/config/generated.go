package config

import (
	"bytes"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2/unstable"
)

// GeneratedChange is a proposed addition to a generated list in the team file: the minimal text
// edit, the paths it adds, and the ones an existing declaration already covers. It changes nothing
// on disk; the caller decides where, and whether, it is written.
type GeneratedChange struct {
	// Project is the project whose list changes, or "" for [workspace] generated.
	Project string `json:"project,omitempty"`
	Key     string `json:"key"`
	// Added are the paths the edit declares; Covered maps an already-declared path to the
	// declaration that covers it, so a repeat is idempotent.
	Added   []string          `json:"added"`
	Covered map[string]string `json:"covered"`
	Before  []byte            `json:"-"`
	After   []byte            `json:"-"`
}

// Changed reports whether the edit adds anything.
func (g GeneratedChange) Changed() bool { return len(g.Added) > 0 }

// ProposeGenerated validates paths against the effective configuration c, using the same matching
// sweep uses, and edits team (the team file's bytes) minimally, preserving comments and every other
// setting. A path must be a literal or glob relative to the project, not one that would cover the
// whole repository, aw's own paths, a secret or a local file.
func ProposeGenerated(c *Config, team []byte, project string, paths []string, declared func(entry string, lists ...[]string) bool) (GeneratedChange, error) {
	g := GeneratedChange{Project: project, Covered: map[string]string{}, Before: team}
	var existing, protected []string
	var protectedWhy map[string]string = map[string]string{}
	table := Path{"workspace"}
	if project == "" {
		existing = c.Workspace.Generated
		for _, name := range sortedNames(c.Projects) {
			if p := c.Projects[name]; p.Directory != "." {
				protected = append(protected, p.Directory)
				protectedWhy[p.Directory] = "project " + name + "'s directory"
			}
		}
	} else {
		p, ok := c.Projects[project]
		if !ok {
			return g, &Error{Key: "projects." + project, Msg: fmt.Sprintf("there is no project %q", project), Fix: "name a project from aw config get projects, or use --workspace for the workspace repository"}
		}
		table = Path{"projects", project}
		existing = p.Generated
		for _, s := range p.Secrets {
			protected = append(protected, s)
			protectedWhy[s] = "secret " + s
		}
		for _, f := range p.LocalFiles {
			protected = append(protected, f)
			protectedWhy[f] = "local file " + f
		}
	}
	g.Key = table.child("generated").String()
	if len(paths) == 0 {
		return g, &Error{Key: g.Key, Msg: "no paths to declare", Fix: "name one or more paths, such as cypress/screenshots"}
	}
	var add []string
	for _, raw := range paths {
		p, err := generatedPath(raw)
		if err != nil {
			return g, &Error{Key: g.Key, Msg: fmt.Sprintf("%q %v", raw, err), Fix: "write a path relative to the project, such as cypress/screenshots or *.log"}
		}
		for _, s := range protected {
			// Either way round: the new path covers the protected one, or sits inside it.
			if declared(s, []string{p}) || declared(p, []string{s}) {
				return g, &Error{Key: g.Key, Msg: fmt.Sprintf("%q overlaps %s, which sweep must never treat as disposable", raw, protectedWhy[s]), Fix: "declare a narrower path that excludes it"}
			}
		}
		if i := slices.IndexFunc(existing, func(e string) bool { return declared(p, []string{e}) }); i >= 0 {
			g.Covered[raw] = existing[i]
			continue
		}
		if slices.Contains(add, p) {
			continue
		}
		add = append(add, p)
	}
	if len(add) == 0 {
		g.After = team
		return g, nil
	}
	after, err := appendStrings(team, table, "generated", add)
	if err != nil {
		return g, err
	}
	g.Added, g.After = add, after
	return g, nil
}

func sortedNames(m map[string]*Project) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// generatedPath normalizes one declaration and rejects what sweep should never treat as output.
func generatedPath(raw string) (string, error) {
	p := strings.TrimSuffix(raw, "/")
	anchored := strings.HasPrefix(p, "/")
	body := strings.TrimPrefix(p, "/")
	switch {
	case body == "" || body == ".":
		return "", fmt.Errorf("would declare the whole repository generated")
	case strings.ContainsAny(body, "\"\\\n\r\t") || strings.ContainsRune(body, 0):
		return "", fmt.Errorf("contains a quote, backslash or control character")
	case path.Clean(body) != body:
		return "", fmt.Errorf("is not a clean relative path")
	}
	wild := true
	for _, s := range strings.Split(body, "/") {
		switch s {
		case "..":
			return "", fmt.Errorf("escapes the repository")
		case ".git", ".aw", ".worktrees":
			return "", fmt.Errorf("names aw's or Git's own %s", s)
		}
		if strings.Trim(s, "*?") != "" {
			wild = false
		}
	}
	if wild {
		return "", fmt.Errorf("is so broad it would declare every ignored path generated")
	}
	if anchored {
		return "/" + body, nil
	}
	return body, nil
}

// appendStrings adds values to the array key in table, editing only the text it must: it appends
// inside an existing array, before any trailing comment or bracket, or adds one key line after the
// table's header. The result is parsed again, and refused unless it decodes to exactly the old
// array plus values with every other setting unchanged.
func appendStrings(data []byte, table Path, key string, values []string) ([]byte, error) {
	target := table.child(key).key()
	var p unstable.Parser
	p.Reset(data)
	var current Path
	headerEnd, valueStart := -1, -1
	for p.NextExpression() {
		e := p.Expression()
		switch e.Kind {
		case unstable.Table, unstable.ArrayTable:
			current = nil
			it := e.Key()
			last := 0
			for it.Next() {
				k := it.Node()
				current = current.child(string(k.Data))
				last = int(p.Shape(k.Raw).End.Offset)
			}
			if e.Kind == unstable.Table && current.key() == table.key() {
				headerEnd = lineEnd(data, last)
			}
		case unstable.KeyValue:
			kp := current
			it := e.Key()
			last := 0
			for it.Next() {
				k := it.Node()
				kp = kp.child(string(k.Data))
				last = int(p.Shape(k.Raw).End.Offset)
			}
			if kp.key() == target {
				if e.Value().Kind != unstable.Array {
					return nil, &Error{Key: table.child(key).String(), Msg: "is not an array in workspace.toml", Fix: "edit it by hand to an array of paths"}
				}
				valueStart = last
			}
		}
	}
	if err := p.Error(); err != nil {
		return nil, &Error{Msg: "invalid TOML: " + err.Error(), Fix: "correct the TOML syntax first; aw config validate shows where"}
	}
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = `"` + v + `"`
	}
	var out []byte
	switch {
	case valueStart >= 0:
		open := bytes.IndexByte(data[valueStart:], '[')
		if open < 0 {
			return nil, &Error{Key: table.child(key).String(), Msg: "array not found", Fix: "edit it by hand"}
		}
		open += valueStart
		closeAt, lastValue, trailingComma, multiline, ok := scanArray(data, open)
		if !ok {
			return nil, &Error{Key: table.child(key).String(), Msg: "array could not be read", Fix: "edit it by hand"}
		}
		var insert string
		at := lastValue
		switch {
		case lastValue < 0: // empty
			insert, at = strings.Join(quoted, ", "), open+1
		case trailingComma && multiline:
			indent := lineIndent(data, lastValue)
			insert = "\n" + indent + strings.Join(quoted, ",\n"+indent) + ","
			at = lastValue + 1 // after the comma
			if c := bytes.IndexByte(data[at:closeAt], '\n'); c >= 0 {
				// Keep a comment that follows the last value's comma on its line.
				at = at + c
			}
		case trailingComma:
			insert, at = " "+strings.Join(quoted, ", ")+",", lastValue+1
		default:
			insert, at = ", "+strings.Join(quoted, ", "), lastValue
		}
		out = append(append(append([]byte{}, data[:at]...), insert...), data[at:]...)
	case headerEnd >= 0:
		line := key + " = [" + strings.Join(quoted, ", ") + "]\n"
		if headerEnd == len(data) && (len(data) == 0 || data[len(data)-1] != '\n') {
			line = "\n" + line
		}
		out = append(append(append([]byte{}, data[:headerEnd]...), line...), data[headerEnd:]...)
	default:
		return nil, &Error{Key: table.String(), Msg: "has no [" + table.String() + "] table header in workspace.toml to add to", Fix: "add generated = [...] under its table by hand"}
	}
	return out, checkAppended(data, out, table, key, values)
}

// scanArray finds the closing bracket of the array opening at open, skipping strings and comments.
// lastValue is the offset just past the last element (or of its trailing comma), or -1 if empty.
func scanArray(data []byte, open int) (closeAt, lastValue int, trailingComma, multiline, ok bool) {
	lastValue = -1
	depth := 0
	for i := open; i < len(data); i++ {
		c := data[i]
		switch {
		case c == '#':
			for i < len(data) && data[i] != '\n' {
				i++
			}
			multiline = true
		case c == '\n':
			multiline = true
		case c == '"' || c == '\'':
			q := []byte{c}
			if bytes.HasPrefix(data[i:], []byte{c, c, c}) {
				q = []byte{c, c, c}
			}
			j := i + len(q)
			for j < len(data) && !bytes.HasPrefix(data[j:], q) {
				if c == '"' && data[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(data) {
				return 0, 0, false, false, false
			}
			i = j + len(q) - 1
			lastValue, trailingComma = i+1, false
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			depth--
			if depth == 0 {
				if lastValue >= 0 && !trailingComma {
					return i, lastValue, false, multiline, true
				}
				return i, lastValue, trailingComma, multiline, true
			}
			if depth == 1 {
				lastValue, trailingComma = i+1, false
			}
		case c == ',' && depth == 1:
			lastValue, trailingComma = i, true
		case c == ' ' || c == '\t' || c == '\r':
		default:
			if depth == 1 {
				lastValue, trailingComma = i+1, false
			}
		}
	}
	return 0, 0, false, false, false
}

func lineEnd(data []byte, from int) int {
	if i := bytes.IndexByte(data[from:], '\n'); i >= 0 {
		return from + i + 1
	}
	return len(data)
}

func lineIndent(data []byte, at int) string {
	start := bytes.LastIndexByte(data[:at], '\n') + 1
	end := start
	for end < len(data) && (data[end] == ' ' || data[end] == '\t') {
		end++
	}
	return string(data[start:end])
}

// checkAppended proves the edit did only what it says: the key gained exactly values, and every
// other decoded setting is identical.
func checkAppended(before, after []byte, table Path, key string, values []string) error {
	b, err := parseTOML("workspace.toml", before)
	if err != nil {
		return err
	}
	a, err := parseTOML("workspace.toml", after)
	if err != nil {
		return &Error{Msg: "the edit would not parse", Fix: "edit workspace.toml by hand; nothing was written"}
	}
	path := append(append(Path{}, table...), key)
	old, _ := nested(b.values, path...).([]any)
	now, _ := nested(a.values, path...).([]any)
	want := append(append([]any{}, old...), toAny(values)...)
	setNested(b.values, path, want)
	if fmt.Sprint(b.values) != fmt.Sprint(a.values) || len(now) != len(want) {
		return &Error{Msg: "the edit would change more than " + path.String(), Fix: "edit workspace.toml by hand; nothing was written"}
	}
	return nil
}

func toAny(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

func setNested(m map[string]any, path Path, v any) {
	for _, k := range path[:len(path)-1] {
		next, ok := m[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[k] = next
		}
		m = next
	}
	m[path[len(path)-1]] = v
}
