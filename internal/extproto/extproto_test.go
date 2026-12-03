package extproto

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/connor981332/agent-workspace/internal/problem"
)

// script writes an executable shell script and returns the command that runs it.
func script(t *testing.T, body string) (dir, command string) {
	t.Helper()
	dir = t.TempDir()
	path := filepath.Join(dir, "ext")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, "./ext"
}

func TestCallSucceeds(t *testing.T) {
	dir, cmd := script(t, `read -r req; printf '{"ok": true, "verb": "%s", "req": %s}\n' "$1" "$req"`)
	reply, err := Call(context.Background(), dir, cmd, "env", map[string]any{"lane": "03"})
	if err != nil {
		t.Fatal(err)
	}
	if reply["verb"] != "env" {
		t.Errorf("verb = %v", reply["verb"])
	}
	req, _ := reply["req"].(map[string]any)
	if req["lane"] != "03" || req["protocol"] != float64(Version) {
		t.Errorf("request = %v, want the lane and the protocol version", req)
	}
}

func TestCallFailureNamesTheExtensionsFix(t *testing.T) {
	dir, cmd := script(t, `echo '{"ok": false, "error": "no database", "fix": "start postgres"}'`)
	_, err := Call(context.Background(), dir, cmd, "create", nil)
	if err == nil {
		t.Fatal("no error")
	}
	if want := "./ext create: no database → start postgres"; err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
	if p := problem.From(err); p.What != "./ext create: no database" || p.Fix != "start postgres" {
		t.Errorf("problem = %+v", p)
	}
}

func TestCallFailureWithoutFix(t *testing.T) {
	dir, cmd := script(t, `echo '{"ok": false, "error": "no database"}'`)
	_, err := Call(context.Background(), dir, cmd, "create", nil)
	if err == nil || err.Error() != "./ext create: no database" {
		t.Errorf("error = %v", err)
	}
}

func TestCallRejectsOutputThatIsNotJSON(t *testing.T) {
	dir, cmd := script(t, `echo hello`)
	_, err := Call(context.Background(), dir, cmd, "env", nil)
	if err == nil || !strings.Contains(err.Error(), "did not write one JSON object") {
		t.Errorf("error = %v", err)
	}
}

func TestCallReportsNonZeroExit(t *testing.T) {
	dir, cmd := script(t, `echo broken >&2; exit 4`)
	_, err := Call(context.Background(), dir, cmd, "env", nil)
	if err == nil || !strings.Contains(err.Error(), "./ext env failed") || !strings.Contains(err.Error(), "broken") {
		t.Errorf("error = %v", err)
	}
}

func TestCallWithinTimesOut(t *testing.T) {
	dir, cmd := script(t, `exec sleep 5`)
	_, err := CallWithin(context.Background(), 100*time.Millisecond, dir, cmd, "env", nil)
	if err == nil || !strings.Contains(err.Error(), "took longer than 100ms") {
		t.Errorf("error = %v", err)
	}
}
