package doctor

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// remoteFixture is a repository with origin set to url, and a recording ssh first on PATH that
// behaves as mode says.
func remoteFixture(t *testing.T, url, mode string) (dir, log string) {
	t.Helper()
	root := t.TempDir()
	dir = filepath.Join(root, "api")
	gitT(t, root, "init", "-q", "api")
	if url != "" {
		gitT(t, dir, "remote", "add", "origin", url)
	}
	bin := filepath.Join(root, "bin")
	os.Mkdir(bin, 0o755)
	log = filepath.Join(root, "ssh.log")
	script := `#!/bin/sh
echo "args: $*" >> "` + log + `"
if (: </dev/tty) 2>/dev/null; then echo "tty: available" >> "` + log + `"; fi
case "` + mode + `" in
auth) echo "git@example.invalid: Permission denied (publickey)." >&2; exit 255 ;;
hang) sleep 300 & echo "child: $!" >> "` + log + `"; wait ;;
esac
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, name := range []string{"GIT_SSH", "GIT_SSH_COMMAND"} {
		t.Setenv(name, "") // restores it afterwards
		os.Unsetenv(name)  // Git takes a set but empty one as the command
	}
	return dir, log
}

func readLog(t *testing.T, log string) string {
	data, _ := os.ReadFile(log)
	return string(data)
}

func TestGitRemoteReachable(t *testing.T) {
	root := t.TempDir()
	gitT(t, root, "init", "-q", "--bare", "origin.git")
	gitT(t, root, "--git-dir=origin.git", "symbolic-ref", "HEAD", "refs/heads/main")
	dir, _ := remoteFixture(t, filepath.Join(root, "origin.git"), "")
	gitT(t, root, "clone", "-q", filepath.Join(root, "origin.git"), "seed")
	gitT(t, filepath.Join(root, "seed"), "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x")
	gitT(t, filepath.Join(root, "seed"), "push", "-q", "origin", "HEAD:main")
	r := CheckGitRemote(context.Background(), "api", dir, 10*time.Second)
	if !r.OK || r.Status != RemoteReachable || r.Fix != "" {
		t.Fatalf("got %+v", r)
	}
}

func TestGitRemoteMissing(t *testing.T) {
	dir, _ := remoteFixture(t, "", "")
	r := CheckGitRemote(context.Background(), "api", dir, time.Second)
	if r.OK || r.Status != RemoteMissing || !strings.Contains(r.Fix, "remote add origin") {
		t.Fatalf("got %+v", r)
	}
}

func TestGitRemoteAuthFailureIsBatchAndPromptless(t *testing.T) {
	dir, log := remoteFixture(t, "ssh://git@example.invalid/team/api.git", "auth")
	r := CheckGitRemote(context.Background(), "api", dir, 7*time.Second)
	if r.OK || r.Status != RemoteAuth || !strings.Contains(r.Fix, "ssh-add") || !strings.Contains(r.Detail, "Permission denied") {
		t.Fatalf("got %+v", r)
	}
	got := readLog(t, log)
	if !strings.Contains(got, "-o BatchMode=yes -o ConnectTimeout=7") {
		t.Errorf("ssh was not run in batch mode with a connection timeout:\n%s", got)
	}
	if strings.Contains(got, "tty: available") {
		t.Errorf("ssh could open a terminal to prompt on:\n%s", got)
	}
}

func TestGitRemoteKeepsUsersOwnSSHCommand(t *testing.T) {
	dir, log := remoteFixture(t, "ssh://git@example.invalid/team/api.git", "auth")
	gitT(t, dir, "config", "core.sshCommand", "ssh -i /keys/team")
	CheckGitRemote(context.Background(), "api", dir, 5*time.Second)
	got := readLog(t, log)
	if !strings.Contains(got, "-i /keys/team") || strings.Contains(got, "BatchMode") {
		t.Errorf("the user's core.sshCommand was not kept as it is:\n%s", got)
	}
}

// childGone waits briefly for the stub's background child to be killed.
func childGone(t *testing.T, log string) {
	t.Helper()
	var pid int
	for _, l := range strings.Split(readLog(t, log), "\n") {
		if v, ok := strings.CutPrefix(l, "child: "); ok {
			pid, _ = strconv.Atoi(v)
		}
	}
	if pid == 0 {
		t.Fatalf("the stub did not start its child:\n%s", readLog(t, log))
	}
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("ssh's child %d outlived the check", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestGitRemoteHangingChildIsBounded(t *testing.T) {
	dir, log := remoteFixture(t, "ssh://git@example.invalid/team/api.git", "hang")
	start := time.Now()
	r := CheckGitRemote(context.Background(), "api", dir, 500*time.Millisecond)
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the check took %s, past its bound", took)
	}
	if r.OK || r.Status != RemoteTimeout || !strings.Contains(r.Fix, "--timeout") {
		t.Fatalf("got %+v", r)
	}
	childGone(t, log)
}

func TestGitRemoteCancellation(t *testing.T) {
	dir, log := remoteFixture(t, "ssh://git@example.invalid/team/api.git", "hang")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	r := CheckGitRemote(ctx, "api", dir, time.Minute)
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("cancelling took %s", took)
	}
	if r.OK || r.Status != RemoteCancelled {
		t.Fatalf("got %+v", r)
	}
	childGone(t, log)
}

func TestGitRemoteRedactsCredentials(t *testing.T) {
	dir, _ := remoteFixture(t, "https://bot:s3cr3t-token@127.0.0.1:1/team/api.git", "")
	r := CheckGitRemote(context.Background(), "api", dir, 5*time.Second)
	data, _ := json.Marshal(r)
	if strings.Contains(string(data), "s3cr3t-token") {
		t.Fatalf("the token is in the result: %s", data)
	}
	if r.OK || r.Status != RemoteNetwork || !strings.Contains(r.URL, "bot:xxxxx@127.0.0.1") {
		t.Fatalf("got %+v", r)
	}
}

func TestRedactURL(t *testing.T) {
	for in, want := range map[string]string{
		"git@github.com:team/api.git":       "git@github.com:team/api.git",
		"ssh://git@host/team/api.git":       "ssh://git@host/team/api.git",
		"https://host/team/api.git":         "https://host/team/api.git",
		"https://ghp_abc@host/team/api.git": "https://xxxxx@host/team/api.git",
		"https://user:pw@host/team/api.git": "https://user:xxxxx@host/team/api.git",
	} {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
	if got := RedactText("fatal: unable to access 'https://ghp_abc@host/x/': refused", "https://ghp_abc@host/x"); strings.Contains(got, "ghp_abc") {
		t.Errorf("RedactText kept the token: %s", got)
	}
}

func TestRedactTextSecondaryURLs(t *testing.T) {
	for _, addr := range []string{"HTTPS://secret@host/x", "ssh://bot:secret@host/x"} {
		if got := RedactText("fatal: "+addr, "origin"); strings.Contains(got, "secret") {
			t.Errorf("secondary URL leaked credentials in %q", got)
		}
	}
}
