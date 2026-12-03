package config

import (
	"fmt"
	"sort"
	"strings"

	"github.com/connor981332/agent-workspace/internal/problem"
)

// Error is one configuration problem. Every error names the file, the line and the fix (R9).
type Error struct {
	Pos Pos    `json:"position"`
	Key string `json:"key,omitempty"`
	Msg string `json:"message"`
	Fix string `json:"fix"`
}

func (e *Error) Error() string { return e.Problem().Text() }

// Problem is the error with its position and key leading the message, as Error prints it.
func (e *Error) Problem() problem.Problem {
	what := e.Pos.String() + ": "
	if e.Key != "" {
		what += e.Key + ": "
	}
	return problem.Problem{What: what + e.Msg, Fix: e.Fix}
}

// Errors is every problem found, in file and line order.
type Errors []*Error

func (es Errors) Error() string {
	lines := make([]string, len(es))
	for i, e := range es {
		lines[i] = e.Error()
	}
	if len(es) == 1 {
		return lines[0]
	}
	return fmt.Sprintf("%d configuration problems:\n  %s", len(es), strings.Join(lines, "\n  "))
}

func (es Errors) sorted() Errors {
	sort.SliceStable(es, func(i, j int) bool {
		a, b := es[i].Pos, es[j].Pos
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Col < b.Col
	})
	return es
}
