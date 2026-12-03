package procs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStartAndStopTheWholeGroup(t *testing.T) {
	dir := t.TempDir()
	// The server leaves a child behind: stopping the group must end it too.
	p, err := Start(context.Background(), Spec{Command: "sleep 30 & echo $! > child; exec sleep 30", Dir: dir, Log: filepath.Join(dir, "logs", "server.log")})
	if err != nil {
		t.Fatal(err)
	}
	if !Alive(p) || p.Start == "" {
		t.Fatalf("started %+v, but it is not alive with an identity", p)
	}
	data, err := os.ReadFile(filepath.Join(dir, "child"))
	if err != nil {
		t.Fatal(err)
	}
	child := strings.TrimSpace(string(data))
	Stop(p, 2*time.Second)
	if groupExists(p.PID) {
		t.Errorf("group %d is still there after Stop", p.PID)
	}
	if _, err := os.Stat("/proc/" + child); err == nil {
		if stat, _ := os.ReadFile("/proc/" + child + "/stat"); !strings.Contains(string(stat), ") Z ") {
			t.Errorf("the server's child %s outlived Stop", child)
		}
	}
}

func TestStartEnvAndLog(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "server.log")
	p, err := Start(context.Background(), Spec{Command: `echo "said $AW_PROCS_TEST"; exec sleep 30`, Env: []string{"AW_PROCS_TEST=hello"}, Log: log, Ready: `grep -q said "` + log + `"`})
	if err != nil {
		t.Fatal(err)
	}
	defer Stop(p, time.Second)
	data, _ := os.ReadFile(log)
	if !strings.Contains(string(data), "said hello") {
		t.Errorf("log = %q", data)
	}
}

func TestStartFailuresNameTheLog(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "server.log")
	_, err := Start(context.Background(), Spec{Command: "exit 4", Log: log})
	if err == nil || !strings.Contains(err.Error(), "exited at once") || !strings.Contains(err.Error(), log) {
		t.Errorf("exiting at once: %v", err)
	}
	_, err = Start(context.Background(), Spec{Command: "exit 4", Log: log, Ready: "false"})
	if err == nil || !strings.Contains(err.Error(), "before it was ready") {
		t.Errorf("exiting before ready: %v", err)
	}
}

func TestStartStoppedWhileWaiting(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	p, err := Start(ctx, Spec{Command: "exec sleep 30", Log: filepath.Join(dir, "server.log"), Ready: "false"})
	if err == nil {
		t.Fatal("a server that never got ready was reported started")
	}
	time.Sleep(50 * time.Millisecond)
	if groupExists(p.PID) {
		syscall.Kill(-p.PID, syscall.SIGKILL)
		t.Errorf("the group of a server stopped while waiting is still there")
	}
}

func TestUnverifiedGroupIsNeverSignalled(t *testing.T) {
	for _, p := range []Proc{{PID: os.Getpid()}, {PID: 1, Start: "x"}, {PID: os.Getpid(), Start: "not its start"}} {
		if Signal(p) {
			t.Errorf("Signal(%+v) signalled a group whose identity it could not confirm", p)
		}
	}
}

func TestReapWithoutARecord(t *testing.T) {
	dir := t.TempDir()
	Reap("", 0)
	Reap(filepath.Join(dir, "none.log"), 0)
	log := filepath.Join(dir, "bad.log")
	if err := os.WriteFile(RecordPath(log), []byte(`{"pid":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	Reap(log, 0) // a record naming no process aw started is dropped, and nothing is signalled
	if _, err := os.Stat(RecordPath(log)); !os.IsNotExist(err) {
		t.Errorf("the unusable record is still there: %v", err)
	}
}

func TestInContainerChecksIdentity(t *testing.T) {
	s := inContainer(record{PID: 42, Start: "123"}, "TERM")
	for _, want := range []string{"/proc/42/stat", `"123"`, "kill -TERM -42"} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
}
