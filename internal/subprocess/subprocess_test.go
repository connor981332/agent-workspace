package subprocess

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestOutputAndEnv(t *testing.T) {
	out, err := Cmd{Argv: []string{"sh", "-c", `printf '%s' "$AW_SUBPROCESS_TEST"`}, Env: []string{"AW_SUBPROCESS_TEST=yes"}}.Output(context.Background())
	if err != nil || out != "yes" {
		t.Fatalf("Output = %q, %v", out, err)
	}
}

func TestFailureKeepsStderrAndCode(t *testing.T) {
	_, err := New("sh", "-c", "echo out; echo '  why it failed  ' >&2; exit 3").Output(context.Background())
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("err = %v, want *Error", err)
	}
	if e.Code != 3 || e.Stderr != "why it failed" || e.Missing || e.Detail() != "why it failed" {
		t.Errorf("Error = %+v", e)
	}
	if !strings.Contains(err.Error(), "why it failed") {
		t.Errorf("Error() = %q", err.Error())
	}
}

func TestMissingProgram(t *testing.T) {
	err := New("aw-no-such-program-anywhere").Run(context.Background())
	var e *Error
	if !errors.As(err, &e) || !e.Missing {
		t.Fatalf("err = %v, want a missing program", err)
	}
}

func TestTimeout(t *testing.T) {
	start := time.Now()
	err := Cmd{Argv: []string{"sleep", "5"}, Timeout: 50 * time.Millisecond}.Run(context.Background())
	if err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("err = %v after %s, want a timeout", err, time.Since(start))
	}
}

func TestStreamAndCombined(t *testing.T) {
	var b bytes.Buffer
	if err := (Cmd{Argv: []string{"sh", "-c", "echo a; echo b >&2"}, Stdout: &b, Stderr: &b}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b.String() != "a\nb\n" {
		t.Errorf("streamed %q", b.String())
	}
	out, _ := Cmd{Argv: []string{"sh", "-c", "echo a; echo b >&2; exit 1"}, Combined: true}.Output(context.Background())
	if out != "a\nb\n" {
		t.Errorf("combined %q", out)
	}
}

func TestTail(t *testing.T) {
	if got := Tail("  abcdef  ", 3); got != "…def" {
		t.Errorf("Tail = %q", got)
	}
	if got := Tail("abc", 3); got != "abc" {
		t.Errorf("Tail = %q", got)
	}
}

func TestEnvironReplaces(t *testing.T) {
	t.Setenv("AW_SUBPROCESS_INHERITED", "yes")
	out, err := Cmd{Argv: []string{"/bin/sh", "-c", `printf '%s|%s' "$AW_SUBPROCESS_INHERITED" "$ONLY"`}, Environ: []string{"ONLY=this"}}.Output(context.Background())
	if err != nil || out != "|this" {
		t.Fatalf("Output = %q, %v", out, err)
	}
}
