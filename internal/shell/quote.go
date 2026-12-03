package shell

import "strings"

// Quote writes s as one shell word: as it is when no shell would split or expand it, and in single
// quotes otherwise. Every command aw prints or writes for a shell quotes through it, so a message
// never suggests a command that splits or expands a path.
func Quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`*?[]{}()<>|&;#~!=") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
