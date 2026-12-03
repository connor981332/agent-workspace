package problem

import (
	"errors"
	"fmt"
	"testing"
)

func TestText(t *testing.T) {
	for _, c := range []struct {
		p    *Problem
		want string
	}{
		{New("the lane is held", "run aw lanes"), "the lane is held → run aw lanes"},
		{New("nothing to do", ""), "nothing to do"},
		{New("servers wait for each other in a cycle: a → b → a", "remove one"), "servers wait for each other in a cycle: a → b → a → remove one"},
		{Errorf("lane %s is held", "03").WithFix("run aw lanes"), "lane 03 is held → run aw lanes"},
	} {
		if got := c.p.Error(); got != c.want {
			t.Errorf("Error() = %q, want %q", got, c.want)
		}
	}
}

func TestErrorfWraps(t *testing.T) {
	cause := errors.New("disk full")
	p := Errorf("writing the state: %w", cause).WithFix("free some space")
	if !errors.Is(p, cause) {
		t.Fatal("Errorf lost the cause")
	}
	if p.What != "writing the state: disk full" {
		t.Errorf("What = %q", p.What)
	}
}

type carrier struct{ pos, msg, fix string }

func (c carrier) Error() string    { return c.pos + ": " + c.msg + Arrow + c.fix }
func (c carrier) Problem() Problem { return Problem{What: c.msg, Fix: c.fix} }

func TestFrom(t *testing.T) {
	cycle := New("servers wait for each other in a cycle: a → b → a", "remove one")
	for name, c := range map[string]struct {
		err       error
		what, fix string
	}{
		"nil":                 {nil, "", ""},
		"plain":               {errors.New("no workspace here"), "no workspace here", ""},
		"legacy":              {errors.New("the lane is held → run aw lanes"), "the lane is held", "run aw lanes"},
		"legacy, two arrows":  {errors.New("a → b → c"), "a", "b → c"},
		"problem":             {New("the lane is held", "run aw lanes"), "the lane is held", "run aw lanes"},
		"arrow in message":    {cycle, "servers wait for each other in a cycle: a → b → a", "remove one"},
		"wrapped":             {fmt.Errorf("claiming lane 03: %w", New("the lane is held", "run aw lanes")), "claiming lane 03: the lane is held", "run aw lanes"},
		"wrapped, arrow":      {fmt.Errorf("checking: %w", cycle), "checking: servers wait for each other in a cycle: a → b → a", "remove one"},
		"wrapped, text after": {fmt.Errorf("%w (twice)", New("held", "wait")), "held", "wait (twice)"},
		"no fix, wrapped":     {fmt.Errorf("ctx: %w", New("held", "")), "ctx: held", ""},
		"carrier":             {carrier{"workspace.toml:3", "bad key", "remove it"}, "workspace.toml:3: bad key", "remove it"},
	} {
		got := From(c.err)
		if got.What != c.what || got.Fix != c.fix {
			t.Errorf("%s: From = (%q, %q), want (%q, %q)", name, got.What, got.Fix, c.what, c.fix)
		}
	}
}

func TestFromKeepsProtects(t *testing.T) {
	err := fmt.Errorf("ctx: %w", New("would discard work", "commit it").Protecting("lane 03's uncommitted work"))
	if got := From(err).Protects; got != "lane 03's uncommitted work" {
		t.Errorf("Protects = %q", got)
	}
}
