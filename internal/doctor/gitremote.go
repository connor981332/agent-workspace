package doctor

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/connor981332/agent-workspace/internal/gitx/run"
)

// Bounds of aw doctor git's --timeout. The whole run, SSH and credential helpers included, ends
// within it.
const (
	GitRemoteDefaultTimeout = 20 * time.Second
	GitRemoteMaxTimeout     = 5 * time.Minute
)

// GitRemote outcomes.
const (
	RemoteReachable = "reachable"
	RemoteMissing   = "missing-remote"
	RemoteAuth      = "authentication"
	RemoteNetwork   = "network"
	RemoteNotFound  = "repository-not-found"
	RemoteTimeout   = "timeout"
	RemoteCancelled = "cancelled"
	RemoteFailed    = "failed"
)

// RemoteResult is what aw doctor git found for one project.
type RemoteResult struct {
	Project string `json:"project"`
	Remote  string `json:"remote"`
	// URL is the remote's address, with any password or token in it hidden.
	URL       string `json:"url,omitempty"`
	OK        bool   `json:"ok"`
	Status    string `json:"status"`
	ElapsedMS int64  `json:"elapsed_ms"`
	Timeout   string `json:"timeout"`
	Message   string `json:"message"`
	Fix       string `json:"fix,omitempty"`
	// Detail is the end of what Git said, redacted, when it failed.
	Detail string `json:"detail,omitempty"`
}

// CheckGitRemote asks a project's origin for its HEAD with git ls-remote, and nothing else: fixed
// arguments, no prompts, and the whole process tree ended at timeout or when ctx is cancelled. It
// is the only doctor check that touches the network, and it runs only when asked for (R14).
func CheckGitRemote(ctx context.Context, project, dir string, timeout time.Duration) RemoteResult {
	const remote = "origin"
	r := RemoteResult{Project: project, Remote: remote, Timeout: timeout.String()}
	g := run.In(dir)
	raw, err := g.Line(ctx, "config", "--get", "remote."+remote+".url")
	if err != nil || strings.TrimSpace(raw) == "" {
		r.Status = RemoteMissing
		r.Message = fmt.Sprintf("project %s has no remote %s", project, remote)
		r.Fix = fmt.Sprintf("add it with git -C %s remote add %s <url>, then run aw doctor git %s again", dir, remote, project)
		return r
	}
	r.URL = RedactURL(raw)

	// The user's own SSH setting, from core.sshCommand, GIT_SSH or GIT_SSH_COMMAND, is theirs and
	// stays as it is. Otherwise SSH runs in batch mode, so that it fails instead of asking, with a
	// connection timeout inside the whole bound.
	env := []string{
		"GIT_ASKPASS=false", "SSH_ASKPASS=false", "SSH_ASKPASS_REQUIRE=never", "GCM_INTERACTIVE=never",
	}
	custom, _ := g.Line(ctx, "config", "--get", "core.sshCommand")
	if custom == "" && !envSet("GIT_SSH") && !envSet("GIT_SSH_COMMAND") {
		secs := int(timeout / time.Second)
		if secs < 1 {
			secs = 1
		}
		env = append(env, fmt.Sprintf("GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ConnectTimeout=%d", secs))
	}
	probe := run.Git{Dir: dir, Env: env, Detach: true, Config: []string{"credential.interactive=never"}}
	bounded, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	_, err = probe.Run(bounded, "ls-remote", "--quiet", remote, "HEAD")
	r.ElapsedMS = time.Since(start).Milliseconds()
	if err == nil {
		r.OK, r.Status = true, RemoteReachable
		r.Message = fmt.Sprintf("%s answered for project %s in %s", r.URL, project, roundDuration(time.Since(start)))
		return r
	}
	var stderr string
	var ge *run.Error
	if errors.As(err, &ge) {
		stderr = ge.Stderr
	}
	r.Detail = lastLines(RedactText(stderr, raw), 4)
	switch {
	case ctx.Err() != nil:
		r.Status = RemoteCancelled
		r.Message = fmt.Sprintf("the check of %s was cancelled", r.URL)
		r.Fix = fmt.Sprintf("run aw doctor git %s again", project)
	case errors.Is(bounded.Err(), context.DeadlineExceeded):
		r.Status = RemoteTimeout
		r.Message = fmt.Sprintf("%s did not answer within %s; Git and everything it started were stopped", r.URL, timeout)
		r.Fix = "check the network, VPN or proxy and the host's status; aw doctor git " + project + " --timeout 1m allows longer"
	default:
		r.Status, r.Message, r.Fix = classify(stderr, r.URL, project)
	}
	return r
}

var (
	authFailure = regexp.MustCompile(`(?i)permission denied|authentication failed|could not read (username|password)|terminal prompts disabled|host key verification failed|invalid username or password|access denied|HTTP 40[13]|returned error: 40[13]`)
	netFailure  = regexp.MustCompile(`(?i)could not resolve|connection refused|connection timed out|operation timed out|network is unreachable|no route to host|failed to connect|connection reset|ssl|tls`)
	notFound    = regexp.MustCompile(`(?i)repository not found|does not appear to be a git repository|not found|HTTP 404|returned error: 404`)
)

func classify(stderr, shown, project string) (status, msg, fix string) {
	switch {
	case authFailure.MatchString(stderr):
		return RemoteAuth, fmt.Sprintf("%s refused the credentials, or needs credentials Git could not supply without asking", shown),
			"the human sets them up in a terminal: for SSH, load the key into ssh-agent (ssh-add) and accept the host key once with ssh -T <host>; for HTTPS, store a token in the credential helper. Then run aw doctor git " + project + " again"
	case netFailure.MatchString(stderr):
		return RemoteNetwork, fmt.Sprintf("Git could not connect to %s", shown),
			"check the network, VPN, proxy and the host name, then run aw doctor git " + project + " again"
	case notFound.MatchString(stderr):
		return RemoteNotFound, fmt.Sprintf("%s answered, but has no such repository, or hides it from these credentials", shown),
			"check the address with git remote get-url origin, and that these credentials can read it"
	}
	return RemoteFailed, fmt.Sprintf("git ls-remote %s failed", shown), "read the detail below, and run git ls-remote origin in a terminal to see it in full"
}

func envSet(name string) bool { return strings.TrimSpace(os.Getenv(name)) != "" }

// RedactURL hides a password or token in a remote address. Addresses without one are unchanged.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil || u.Host == "" {
		return raw
	}
	if _, has := u.User.Password(); has {
		u.User = url.UserPassword(u.User.Username(), "xxxxx")
	} else if strings.Contains(u.Scheme, "http") && u.User.Username() != "" {
		// https://<token>@host puts the token where the user name goes.
		u.User = url.User("xxxxx")
	}
	return u.String()
}

var urlCredentials = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^/@\s]+@`)

// RedactText hides the remote's credentials, and any other URL's, in what Git printed.
func RedactText(text, raw string) string {
	if shown := RedactURL(raw); shown != raw {
		text = strings.ReplaceAll(text, raw, shown)
	}
	return urlCredentials.ReplaceAllStringFunc(text, func(m string) string {
		scheme, _, _ := strings.Cut(m, "://")
		if strings.Contains(strings.ToLower(scheme), "http") || strings.Contains(strings.TrimPrefix(m, scheme+"://"), ":") {
			return scheme + "://xxxxx@"
		}
		return m
	})
}

// gitBoilerplate is what Git adds after every failed connection, which says nothing about why.
var gitBoilerplate = []string{
	"fatal: Could not read from remote repository.",
	"Please make sure you have the correct access rights",
	"and the repository exists.",
}

func lastLines(text string, n int) string {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" && !slices.Contains(gitBoilerplate, l) {
			lines = append(lines, l)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func roundDuration(d time.Duration) time.Duration {
	if d < time.Second {
		return d.Round(time.Millisecond)
	}
	return d.Round(100 * time.Millisecond)
}
