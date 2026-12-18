package procs

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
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

// freePort is a loopback port nothing listens on, at the time of asking.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func dialer(port int) func(context.Context) bool {
	return func(ctx context.Context) bool { return Dial(ctx, port) }
}

// listenAfter is a server that binds port after delay, in Python if present, else with nc.
func listenAfter(t *testing.T, delay string, port int) string {
	t.Helper()
	if _, err := exec.LookPath("python3"); err == nil {
		return fmt.Sprintf(`sleep %s; exec python3 -c 'import socket,time; s=socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1); s.bind(("127.0.0.1", %d)); s.listen(); time.sleep(60)'`, delay, port)
	}
	t.Skip("needs python3 to listen")
	return ""
}

func TestStartWaitsForADelayedListener(t *testing.T) {
	dir := t.TempDir()
	port := freePort(t)
	began := time.Now()
	st, err := StartChecked(context.Background(), Spec{Command: listenAfter(t, "1", port), Log: filepath.Join(dir, "server.log"), Listening: dialer(port)})
	if err != nil {
		t.Fatal(err)
	}
	defer Stop(st.Proc, time.Second)
	if !st.Verified || time.Since(began) < time.Second || !Dial(context.Background(), port) {
		t.Errorf("returned %+v after %v; want verified once listening, after at least 1s", st, time.Since(began))
	}
}

func TestStartReportsALateExit(t *testing.T) {
	// The case in #211: up past the old 100 ms settle, then gone without binding.
	dir := t.TempDir()
	log := filepath.Join(dir, "server.log")
	port := freePort(t)
	_, err := StartChecked(context.Background(), Spec{Command: "echo cannot find module; sleep 1; exit 1", Log: log, Listening: dialer(port)})
	if err == nil || !strings.Contains(err.Error(), "exited before it was listening") || !strings.Contains(err.Error(), log) {
		t.Errorf("late exit: %v", err)
	}
}

func TestStartTimesOutAndStops(t *testing.T) {
	defer func(d time.Duration) { readyLimit = d }(readyLimit)
	readyLimit = 500 * time.Millisecond
	dir := t.TempDir()
	port := freePort(t)
	st, err := StartChecked(context.Background(), Spec{Command: "exec sleep 30", Log: filepath.Join(dir, "server.log"), Listening: dialer(port)})
	if err == nil || !strings.Contains(err.Error(), "not listening on its port within 500ms") {
		t.Errorf("timeout: %v", err)
	}
	if !gone(st.PID) {
		t.Errorf("the server outlived its timeout")
	}
}

func TestStartCancelledWhileWaitingStops(t *testing.T) {
	dir := t.TempDir()
	port := freePort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	st, err := StartChecked(ctx, Spec{Command: "exec sleep 30", Log: filepath.Join(dir, "server.log"), Listening: dialer(port)})
	if err == nil || ctx.Err() == nil {
		t.Errorf("cancelled: %v", err)
	}
	if !gone(st.PID) {
		t.Errorf("the server outlived cancellation")
	}
}

func TestStartPrefersTheReadyCommand(t *testing.T) {
	dir := t.TempDir()
	called := false
	st, err := StartChecked(context.Background(), Spec{Command: "exec sleep 30", Log: filepath.Join(dir, "server.log"), Ready: "true",
		Listening: func(context.Context) bool { called = true; return false }})
	if err != nil {
		t.Fatal(err)
	}
	defer Stop(st.Proc, time.Second)
	if called || !st.Verified {
		t.Errorf("listening check called = %v, verified = %v; want the ready command alone to decide", called, st.Verified)
	}
}

func TestStartWithNothingToCheckIsUnverified(t *testing.T) {
	dir := t.TempDir()
	st, err := StartChecked(context.Background(), Spec{Command: "exec sleep 30", Log: filepath.Join(dir, "server.log")})
	if err != nil {
		t.Fatal(err)
	}
	defer Stop(st.Proc, time.Second)
	if st.Verified {
		t.Errorf("a server with no probe and no endpoint was reported verified")
	}
}

// gone waits briefly for a killed group's leader to be reaped.
func gone(pgid int) bool {
	for range 50 {
		if !groupExists(pgid) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}
