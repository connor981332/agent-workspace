// Package extproto is the client of the extension protocol (architecture.md, "Extension protocol"):
// aw runs an executable with a verb, writes a JSON request to its standard input, and reads one JSON
// object from its standard output.
package extproto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/subprocess"
)

// Version is the protocol version aw speaks.
const Version = 1

// Timeout is how long an extension may take.
const Timeout = time.Minute

// Call runs command with the verb, and returns the fields of its reply. The request gains the
// protocol version. A non-zero exit, unparseable output, a timeout or {"ok": false} is an error.
func Call(ctx context.Context, dir, command, verb string, request map[string]any) (map[string]any, error) {
	return CallWithin(ctx, Timeout, dir, command, verb, request)
}

// CallWithin is Call with its own time limit.
func CallWithin(ctx context.Context, limit time.Duration, dir, command, verb string, request map[string]any) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	body := map[string]any{"protocol": Version}
	for k, v := range request {
		body[k] = v
	}
	input, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	stdout, err := subprocess.Cmd{Argv: []string{"sh", "-c", command + ` "$@"`, "sh", verb}, Dir: dir, Stdin: bytes.NewReader(input), WaitDelay: time.Second}.Output(ctx)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("%s %s took longer than %s", command, verb, limit)
		}
		var stderr string
		if e := (*subprocess.Error)(nil); errors.As(err, &e) {
			stderr = e.Stderr
		}
		return nil, fmt.Errorf("%s %s failed: %v: %s", command, verb, subprocess.Reason(err), stderr)
	}
	var reply map[string]any
	if err := json.Unmarshal(bytes.TrimSpace([]byte(stdout)), &reply); err != nil {
		return nil, fmt.Errorf("%s %s did not write one JSON object (%v)", command, verb, err)
	}
	if ok, _ := reply["ok"].(bool); !ok {
		msg, _ := reply["error"].(string)
		fix, _ := reply["fix"].(string)
		return nil, problem.Errorf("%s %s: %s", command, verb, msg).WithFix(fix)
	}
	return reply, nil
}
