package doctor

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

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
	// Git's errors name the address after url.<base>.insteadOf, which can hold a credential too.
	// This reads configuration only.
	rewritten, _ := g.Line(ctx, "ls-remote", "--get-url", remote)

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
	r.Detail = lastLines(RedactText(stderr, raw, rewritten), 4)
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

const hidden = "xxxxx"

// RedactURL hides a password or token in a remote address, one that is malformed included.
// Addresses without one are unchanged.
func RedactURL(raw string) string {
	shown, _ := redact(raw)
	return shown
}

var addressScheme = regexp.MustCompile(`^\s*(?:[a-zA-Z][a-zA-Z0-9+.-]*::)?(?:([a-zA-Z][a-zA-Z0-9+.-]*):)?//`)

// redact returns the address as it may be shown, and the part of it that was hidden. It reads the
// text itself, because the addresses most likely to leak are those that do not parse, or that parse
// with part of an unescaped password in the host or the path. Where it cannot tell a credential
// from a path with an @ in it, it hides both.
func redact(raw string) (shown, secret string) {
	prefix := addressScheme.FindString(raw)
	web := false
	if m := addressScheme.FindStringSubmatch(raw); m != nil {
		web = strings.HasPrefix(strings.ToLower(m[1]), "http")
	}
	rest := raw[len(prefix):]
	authority := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority = rest[:i]
	}
	u, err := url.Parse(raw)

	last := strings.LastIndex(rest, "@")
	if last < 0 {
		// Without an @, what stands where the port goes may be a password whose host was left out.
		if name, port, ok := strings.Cut(authority, ":"); ok && prefix != "" && err != nil {
			return prefix + name + ":" + hidden + rest[len(authority):], port
		}
		return raw, ""
	}
	user, _, _ := strings.Cut(authority, "@")
	name, _, hasPassword := strings.Cut(user, ":")
	// user@host/path, without a scheme, is no address Git knows: its scheme was left out, and the
	// user may be a token. An absolute path has no authority, and is left alone.
	schemeless := prefix == "" && authority != "" && !strings.Contains(rest, ":")
	if !web && !hasPassword && !schemeless {
		return raw, ""
	}
	secret = rest[:last]
	if err == nil && u.User != nil && u.Host != "" && last < len(authority) {
		// The user name helps to find the credential, unless it is the token itself.
		if pw, has := u.User.Password(); has && pw != "" && pw != "x-oauth-basic" {
			return prefix + name + ":" + hidden + rest[last:], secret[len(name)+1:]
		}
	}
	return prefix + hidden + rest[last:], secret
}

var (
	urlInText     = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://\S+`)
	percentEscape = regexp.MustCompile(`%[0-9a-fA-F]{2}`)
)

// RedactText hides the credentials of the remote's addresses, and any other URL's, in what Git
// printed. Git, curl and SSH also print parts of an address they misread, so the parts of a hidden
// credential are hidden on their own too, both as written and percent-decoded.
func RedactText(text string, addresses ...string) string {
	var parts []string
	for _, raw := range addresses {
		shown, secret := redact(raw)
		if secret == "" {
			continue
		}
		text = strings.ReplaceAll(text, raw, shown)
		decoded := percentEscape.ReplaceAllStringFunc(secret, func(e string) string {
			b, _ := strconv.ParseUint(e[1:], 16, 8)
			return string([]byte{byte(b)})
		})
		for _, s := range []string{secret, decoded} {
			parts = append(parts, s)
			parts = append(parts, strings.FieldsFunc(s, func(r rune) bool {
				return unicode.IsSpace(r) || strings.ContainsRune(":/?#@", r)
			})...)
		}
	}
	slices.SortFunc(parts, func(a, b string) int { return len(b) - len(a) })
	for _, part := range parts {
		// Hiding one or two characters everywhere would only garble the message.
		if len(part) > 2 {
			text = strings.ReplaceAll(text, part, hidden)
		}
	}
	return urlInText.ReplaceAllStringFunc(text, RedactURL)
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
