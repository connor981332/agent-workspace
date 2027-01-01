package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func testSignals(t *testing.T) (*signals, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fifo")
	s, err := openSignals(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.file.Close() })
	return s, path
}

func shell(fifo, script string, env ...string) *exec.Cmd {
	c := exec.Command("sh", "-c", script)
	c.Env = append(withoutAW(os.Environ()), append([]string{"AW_BENCH_FIFO=" + fifo}, env...)...)
	return c
}

func TestUntilTimesItsOwnSignal(t *testing.T) {
	s, fifo := testSignals(t)
	for range 3 {
		want := s.next("op")
		d, stderr, err := s.until(shell(fifo, `echo note >&2; sleep 0.05; echo "$AW_BENCH_SIGNAL" > "$AW_BENCH_FIFO"`, "AW_BENCH_SIGNAL="+want), want)
		if err != nil {
			t.Fatal(err)
		}
		if d < 50*time.Millisecond {
			t.Errorf("measured %s, less than the 50 ms before the signal", d)
		}
		if stderr != "note\n" {
			t.Errorf("stderr = %q", stderr)
		}
	}
}

// TestUntilRefusesAnotherSignal: each case once gave a duration, of nothing.
func TestUntilRefusesAnotherSignal(t *testing.T) {
	for _, c := range []struct{ name, script, want string }{
		{"from an earlier iteration", `echo op-0 > "$AW_BENCH_FIFO"; echo op-1 > "$AW_BENCH_FIFO"`, `got signal "op-0", want "op-1"`},
		{"from nowhere", `echo > "$AW_BENCH_FIFO"`, `got signal "", want "op-1"`},
		{"twice", `echo op-1 > "$AW_BENCH_FIFO"; echo op-1 > "$AW_BENCH_FIFO"; exec sleep 5`, `arrived after "op-1"`},
		{"none, and a failure", `exit 4`, "exit status 4"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, fifo := testSignals(t)
			if _, _, err := s.until(shell(fifo, c.script), s.next("op")); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// TestUntilRefusesAPendingSignal: a signal that is already there fails before the command runs, even
// when it is the one expected, as from a victim that died before it was evicted.
func TestUntilRefusesAPendingSignal(t *testing.T) {
	s, fifo := testSignals(t)
	want := s.next("op")
	s.seen <- signal{want, time.Now()}
	ran := filepath.Join(t.TempDir(), "ran")
	_, _, err := s.until(shell(fifo, fmt.Sprintf("touch %q", ran)), want)
	if err == nil || !strings.Contains(err.Error(), "before the command started") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the command ran")
	}
}

// TestOnlyTheEvictedServerSignals: the owner's copy of the victim reports nothing when it stops, even
// with a lane's variables around it, as when the bench runs through an aw command. Its signal was
// read as the next eviction's.
func TestOnlyTheEvictedServerSignals(t *testing.T) {
	// A sleep that sends its parent SIGTERM: by then the parent has set its trap.
	stubs := t.TempDir()
	if err := os.WriteFile(filepath.Join(stubs, "sleep"), []byte("#!/bin/sh\nkill -TERM $PPID\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := "PATH=" + stubs + string(os.PathListSeparator) + os.Getenv("PATH")
	s, fifo := testSignals(t)
	if out, err := shell(fifo, victimCommand, path, "AW_LANE=10").CombinedOutput(); err != nil {
		t.Fatalf("the owner's copy: %v\n%s", err, out)
	}
	// Had the owner's copy written, its signal would be first in the FIFO, and until would refuse it.
	want := s.next("preempt")
	if _, _, err := s.until(shell(fifo, victimCommand, path, "AW_BENCH_SIGNAL="+want), want); err != nil {
		t.Error(err)
	}
}

func TestFixtureEnvironmentLeavesOutAW(t *testing.T) {
	got := withoutAW([]string{"PATH=/bin", "AW_LANE=10", "AW_LANE_ROOT=/l", "AW_SESSION=x", "AW_OWNER=/o", "AW_BENCH_SIGNAL=s",
		"CLAUDECODE=1", "CODEX_THREAD_ID=t", "AWS_REGION=r", "LANG=C"})
	if want := []string{"PATH=/bin", "AWS_REGION=r", "LANG=C"}; !slices.Equal(got, want) {
		t.Errorf("env = %q, want %q", got, want)
	}
}
