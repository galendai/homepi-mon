//go:build darwin || linux

package antigravityusage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/galendai/homepi-mon/internal/connector"
	"github.com/galendai/homepi-mon/internal/protocol"
)

// maxCLIOutput bounds stdout and stderr independently. The daemon never keeps
// or logs the raw response, so nothing larger than this is ever in memory.
const maxCLIOutput = 1 << 20

// accessExecute is X_OK. syscall does not export it on every platform.
const accessExecute = 0x1

// drainTimeout bounds how long a finished CLI may keep its output pipes open
// through an inherited child. Tests shorten it; the daemon never changes it.
var drainTimeout = 2 * time.Second

// runUsage performs the fixed read-only query `agy usage --json`. The CLI is
// never given a prompt, so it does not start a conversation or consume quota.
func runUsage(ctx context.Context) ([]byte, error) {
	bin, err := lookupBinary()
	if err != nil {
		return nil, err
	}
	return executeUsage(ctx, bin)
}

// lookupBinary finds the official CLI without trusting a command string from
// configuration. A daemon started by launchd or systemd --user usually has a
// PATH without the user's local bin, so fixed fallbacks follow LookPath.
func lookupBinary() (string, error) {
	return lookupBinaryIn(binaryCandidates())
}

// lookupBinaryIn validates candidates in order and returns the first safe
// absolute path.
func lookupBinaryIn(candidates []string) (string, error) {
	seen := make(map[string]bool, len(candidates))
	unsafe := false
	for _, candidate := range candidates {
		if candidate == "" || seen[candidate] {
			continue
		}
		seen[candidate] = true
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			continue
		}
		info, err := os.Stat(resolved)
		if err != nil {
			continue
		}
		if !binaryAllowed(resolved, info) {
			unsafe = true
			continue
		}
		return resolved, nil
	}
	if unsafe {
		return "", connector.Errorf(protocol.ErrInvalidConfig,
			"the Antigravity CLI binary must be a regular executable owned by the current user or root and not writable by others")
	}
	return "", connector.Errorf(protocol.ErrInvalidConfig,
		"cannot find the Antigravity CLI (agy 1.5.22+); add it to PATH or install it under ~/.local/bin")
}

func binaryCandidates() []string {
	var out []string
	if path, err := exec.LookPath("agy"); err == nil {
		out = append(out, path)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		out = append(out, filepath.Join(home, ".local", "bin", "agy"))
	}
	return append(out, "/opt/homebrew/bin/agy", "/usr/local/bin/agy")
}

// binaryAllowed rejects anything a different local user could replace: the
// binary must be a regular file owned by the service user or root, executable
// by that user, and not group- or world-writable.
func binaryAllowed(path string, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
		return false
	}
	// access(2) evaluates owner/group/other classes for the service user, so a
	// root-owned 0750 file is accepted exactly when the user is in its group.
	return trustedOwner(stat.Uid) && syscall.Access(path, accessExecute) == nil
}

// trustedOwner reports whether uid may own the executed binary.
func trustedOwner(uid uint32) bool {
	return uid == 0 || uid == uint32(os.Getuid())
}

// executeUsage runs `bin usage --json` in its own process group. agy starts an
// internal language server, so cancellation kills the group instead of leaving
// a child behind with the output pipe still open.
func executeUsage(ctx context.Context, bin string) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.Command(bin, "usage", "--json")
	var stdout, stderr cappedBuffer
	stdout.max, stderr.max = maxCLIOutput, maxCLIOutput
	// A runaway CLI is stopped as soon as either cap trips.
	stdout.onOverflow, stderr.onOverflow = cancel, cancel
	cmd.Stdin = nil
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Env = cliEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = drainTimeout

	if err := cmd.Start(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxError(ctxErr)
		}
		return nil, connector.Errorf(protocol.ErrNetwork, "cannot start the Antigravity CLI")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		// The deadline or a cap fired while the CLI was running. Kill the
		// group: agy's helpers inherit stdout, and a surviving child would
		// keep the output pipe open past the deadline.
		killGroup(cmd)
		err = <-done
	}
	if stdout.overflow || stderr.overflow {
		return nil, connector.Errorf(protocol.ErrSchemaChanged, "Antigravity CLI output exceeded the 1 MiB limit")
	}
	// The CLI may exit successfully before the deadline while a helper keeps
	// the pipes open; finishing after the deadline is still a timeout.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxError(ctxErr)
	}
	if err != nil {
		// The drain timeout closes the pipes but does not signal the CLI's
		// children, and a failed run may also leave helpers behind. The leader
		// is already reaped, so reclaim whatever remains in its group.
		killGroup(cmd)
		return nil, classifyUsageError(ctx, stdout.buf.Bytes(), stderr.buf.Bytes(), err)
	}
	return stdout.buf.Bytes(), nil
}

// killGroup terminates every process in the CLI's process group.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		_ = cmd.Process.Kill()
	}
}

// ctxError maps an expired context to the connector's timeout class.
func ctxError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return connector.Errorf(protocol.ErrTimeout, "Antigravity CLI usage timed out")
	}
	return err
}

// cliEnv keeps the daemon's environment but forces a non-interactive,
// colour-free CLI. Duplicate keys are removed first: execve passes the slice
// through unchanged, and a stale TERM would otherwise win.
func cliEnv() []string {
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "TERM=") || strings.HasPrefix(kv, "NO_COLOR=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "NO_COLOR=1", "TERM=dumb")
}

// cappedBuffer stores at most max bytes and drops the rest. Write never
// returns a short count, so a capped stream ends cleanly instead of blocking
// the child on a full pipe.
type cappedBuffer struct {
	buf        bytes.Buffer
	max        int
	overflow   bool
	onOverflow func()
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if b.overflow {
		return n, nil
	}
	if room := b.max - b.buf.Len(); len(p) > room {
		p = p[:room]
		b.overflow = true
		if b.onOverflow != nil {
			b.onOverflow()
		}
	}
	b.buf.Write(p)
	return n, nil
}

// Markers are matched against the lowercased, bounded stdout and stderr only.
// They are never logged or copied into an error message.
var (
	unsupportedMarkers = []string{
		"unknown command", "unknown subcommand", "unknown flag", "unrecognized command",
		"invalid command", "no such command", "no help topic", "flag provided but not defined",
		"incorrect usage",
	}
	authMarkers = []string{
		"unauthorized", "unauthenticated", "not logged in", "not signed in",
		"login required", "please log in", "please login", "authentication required",
		"forbidden", "suspended", "account restricted",
	}
	rateLimitMarkers = []string{
		"rate limit", "rate-limit", "rate_limit", "resource_exhausted", "too many requests",
	}
)

// classifyUsageError turns a failed CLI run into a redacted classification.
// Raw output can contain account or session data, so only the class leaves
// this function.
func classifyUsageError(ctx context.Context, stdout, stderr []byte, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxError(ctxErr)
	}
	text := strings.ToLower(string(stderr) + "\n" + string(stdout))
	switch {
	case containsAny(text, unsupportedMarkers):
		return connector.Errorf(protocol.ErrUnsupported, "Antigravity CLI does not support `usage --json`; upgrade agy to 1.5.22 or newer")
	case containsStatus(text, "401") || containsStatus(text, "403") || containsAny(text, authMarkers):
		return connector.Errorf(protocol.ErrAuth, "Antigravity CLI is not signed in; run agy on the node")
	case containsStatus(text, "429") || containsAny(text, rateLimitMarkers):
		return connector.Errorf(protocol.ErrRateLimited, "Antigravity CLI usage is rate limited")
	default:
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return connector.Errorf(protocol.ErrNetwork, "Antigravity CLI usage failed (exit %d)", exitErr.ExitCode())
		}
		return connector.Errorf(protocol.ErrNetwork, "cannot read Antigravity usage from the CLI")
	}
}

func containsAny(text string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// containsStatus matches an HTTP status code as a standalone token, so a
// quota value such as 0.403 is never mistaken for an authorization failure.
func containsStatus(text, code string) bool {
	for i := 0; ; {
		j := strings.Index(text[i:], code)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(code)
		before := start == 0 || !digitOrDot(text[start-1])
		after := end == len(text) || !digitOrDot(text[end])
		if before && after {
			return true
		}
		i = end
	}
}

func digitOrDot(b byte) bool {
	return (b >= '0' && b <= '9') || b == '.'
}
