// Package problem is how aw states something it cannot or will not do, and what the reader does
// next (AGENTS.md: every message names its fix, and says what it protects). It replaces the
// convention of writing the fix after an arrow inside the message's text.
//
// It is a leaf that imports only the standard library, so the hot path may use it.
package problem

import (
	"errors"
	"fmt"
	"strings"
)

// Arrow separates a message from its fix in rendered text.
const Arrow = " → "

// Problem is something aw cannot or will not do, and what the reader does next.
type Problem struct {
	// What is wrong or refused, in the reader's terms. It may itself contain an arrow.
	What string
	// Protects is, for a refusal, what it protects ("lane 03's uncommitted work"). It is recorded,
	// and checked by tests, but not rendered: the text says it in its own words.
	Protects string
	// Fix is the one next step, an exact command where one exists, or "" when there is none.
	Fix string
	// Err is the cause, for errors.Is and errors.As. It is never rendered.
	Err error
}

// New is a problem with its fix.
func New(what, fix string) *Problem { return &Problem{What: what, Fix: fix} }

// Errorf is a problem whose What is formatted as fmt.Errorf would; a %w verb's error becomes Err.
func Errorf(format string, args ...any) *Problem {
	e := fmt.Errorf(format, args...)
	return &Problem{What: e.Error(), Err: errors.Unwrap(e)}
}

// WithFix sets the fix and returns p.
func (p *Problem) WithFix(fix string) *Problem { p.Fix = fix; return p }

// Protecting records what a refusal protects and returns p.
func (p *Problem) Protecting(what string) *Problem { p.Protects = what; return p }

// Error renders What, then the arrow and Fix when there is one.
func (p *Problem) Error() string { return p.Text() }

// Unwrap returns the cause.
func (p *Problem) Unwrap() error { return p.Err }

// Text renders the problem as one line: What, then the arrow and Fix when there is one.
func (p Problem) Text() string {
	if p.Fix == "" {
		return p.What
	}
	return p.What + Arrow + p.Fix
}

// Carrier is a type that keeps its own shape, for --json, but can state its problem.
type Carrier interface{ Problem() Problem }

// From reads any error as a Problem. A *Problem or Carrier in the chain gives the fix; the message
// is the error's whole text without that fix, so context added by wrapping is kept. An error that
// carries neither is read the old way, split at its first arrow.
func From(err error) Problem {
	if err == nil {
		return Problem{}
	}
	text := err.Error()
	var p *Problem
	if errors.As(err, &p) {
		return fromText(text, *p, err)
	}
	var c Carrier
	if errors.As(err, &c) {
		return fromText(text, c.Problem(), err)
	}
	return Parse(text, err)
}

func fromText(text string, p Problem, err error) Problem {
	if p.Fix == "" {
		if p.Err == nil {
			p.Err = err
		}
		p.What = text
		return p
	}
	if what, ok := strings.CutSuffix(text, Arrow+p.Fix); ok {
		p.What = what
		return p
	}
	return Parse(text, err) // wrapped with text after the fix: read it as before
}

// Parse reads text written in the old convention, a message and then its fix after the first arrow.
// It is the one place that splits text at the arrow, until every message is a Problem.
func Parse(text string, cause error) Problem {
	what, fix, _ := strings.Cut(text, Arrow)
	return Problem{What: what, Fix: fix, Err: cause}
}
