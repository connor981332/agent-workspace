// Package ui holds terminal concerns. Commands render through Out, which draws progress and tables
// for a person at a terminal and plain text for everyone else. Ask and Confirm put a question to a
// person, and Terminal says whether a stream is one. It also decides whether to use color, and makes
// untrusted text (names, paths, values from configuration) safe to print.
package ui

import (
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"
)

// Color reports whether output to f may use color: f is a terminal and NO_COLOR is not set
// (https://no-color.org).
func Color(f *os.File) bool {
	if _, set := os.LookupEnv("NO_COLOR"); set {
		return false
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	return IsTerminal(f)
}

// IsTerminal reports whether f is a terminal. (A character device is not enough: /dev/null is one.)
func IsTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

// Clean removes control characters (C0, DEL and C1), so that text from configuration or the file
// system cannot move the cursor, change colors or hide output. Tabs become spaces.
func Clean(s string) string {
	if !strings.ContainsFunc(s, unicode.IsControl) {
		return s
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
}

// CleanLines is Clean for text of several lines, such as Git's error output relayed under aw's own
// line: it keeps the line breaks and indents every line after the first by indent, so that
// "…not fully merged" and Git's "hint:" lines that follow do not run together.
func CleanLines(s, indent string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(Clean(l), " ")
	}
	return strings.Join(lines, "\n"+indent)
}

// Width is the width output should fit: $COLUMNS, else the terminal's, else 0 (no limit).
func Width(f *os.File) int {
	if c, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && c > 0 {
		return c
	}
	if w, _, err := term.GetSize(int(f.Fd())); err == nil && w > 0 {
		return w
	}
	return 0
}

// Fit cuts a line to width runes, ending it with "…". A width of 0 or less means no limit.
func Fit(s string, width int) string {
	if width <= 0 || utf8.RuneCountInString(s) <= width {
		return s
	}
	r := []rune(s)
	if width == 1 {
		return "…"
	}
	return string(r[:width-1]) + "…"
}

// Brief shortens text to at most max runes, cutting at the last clause boundary (". ", "; ", ", ")
// that keeps at least half of it, else at the last space, and ending with "…".
func Brief(s string, max int) string {
	s = strings.Join(strings.Fields(Clean(s)), " ")
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	cut := string(r[:max-1])
	for _, sep := range []string{". ", "; ", ", "} {
		if i := strings.LastIndex(cut, sep); i >= utf8.RuneCountInString(cut)/2 {
			return strings.TrimRight(cut[:i+len(sep)-1], ",;") + " …"
		}
	}
	if i := strings.LastIndex(cut, " "); i > 0 {
		return cut[:i] + "…"
	}
	return cut + "…"
}

// Plural is "s" unless n is 1, for a count in a message.
func Plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// FirstLine is the first line of s once leading and trailing space is gone.
func FirstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
