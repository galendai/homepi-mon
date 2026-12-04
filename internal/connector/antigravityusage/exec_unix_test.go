//go:build darwin || linux

package antigravityusage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/galendai/homepi-mon/internal/connector"
	"github.com/galendai/homepi-mon/internal/protocol"
)

func TestTrustedOwner(t *testing.T) {
	for _, tc := range []struct {
		uid  uint32
		want bool
	}{
		{0, true},
		{uint32(os.Getuid()), true},
		{uint32(os.Getuid()) + 1, false},
	} {
		if got := trustedOwner(tc.uid); got != tc.want {
			t.Fatalf("trustedOwner(%d) = %v", tc.uid, got)
		}
	}
}

// fakeCLI writes an executable shell script, the same shape as the real binary
// for discovery and execution purposes.
func fakeCLI(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// os.WriteFile applies the umask, so the mode is set afterwards to keep
	// the unsafe-permission cases honest.
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestLookupBinaryRejectsUnsafeFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agy")

	// 0o601 passes a "some execute bit" test but the owner cannot run it.
	for _, mode := range []os.FileMode{0o600, 0o601, 0o777, 0o770} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		fakeCLI(t, path, "exit 0", mode)
		if _, err := lookupBinaryIn([]string{path}); connector.Classify(err) != protocol.ErrInvalidConfig {
			t.Fatalf("mode %v accepted: %v", mode, err)
		}
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	fakeCLI(t, path, "exit 0", 0o755)
	want, evalErr := filepath.EvalSymlinks(path)
	if got, err := lookupBinaryIn([]string{path, path}); evalErr != nil || err != nil || got != want {
		t.Fatalf("safe binary = %q, %v (want %q, %v)", got, err, want, evalErr)
	}

	// A symlink is followed to a safe target but never to an unsafe one.
	link := filepath.Join(t.TempDir(), "agy")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if got, err := lookupBinaryIn([]string{link}); err != nil || got != want {
		t.Fatalf("symlinked binary = %q, %v", got, err)
	}
	unsafe := filepath.Join(t.TempDir(), "agy")
	fakeCLI(t, unsafe, "exit 0", 0o777)
	unsafeLink := filepath.Join(t.TempDir(), "agy")
	if err := os.Symlink(unsafe, unsafeLink); err != nil {
		t.Fatal(err)
	}
	if _, err := lookupBinaryIn([]string{unsafeLink}); connector.Classify(err) != protocol.ErrInvalidConfig {
		t.Fatalf("unsafe symlink target accepted: %v", err)
	}

	// A directory named like the CLI is never executed.
	misdir := filepath.Join(t.TempDir(), "agy")
	if err := os.Mkdir(misdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := lookupBinaryIn([]string{misdir}); connector.Classify(err) != protocol.ErrInvalidConfig {
		t.Fatalf("directory accepted as the CLI: %v", err)
	}
	if _, err := lookupBinaryIn([]string{filepath.Join(t.TempDir(), "missing")}); connector.Classify(err) != protocol.ErrInvalidConfig {
		t.Fatalf("missing CLI = %v", err)
	}
}

func TestBinaryCandidatesPreferPATHThenHome(t *testing.T) {
	pathDir := t.TempDir()
	home := t.TempDir()
	fakeCLI(t, filepath.Join(pathDir, "agy"), "exit 0", 0o755)
	fakeCLI(t, filepath.Join(home, ".local", "bin", "agy"), "exit 0", 0o755)
	t.Setenv("PATH", pathDir)
	t.Setenv("HOME", home)

	got := binaryCandidates()
	if len(got) == 0 || got[0] != filepath.Join(pathDir, "agy") {
		t.Fatalf("PATH candidate first = %v", got)
	}
	want := []string{filepath.Join(home, ".local", "bin", "agy"), "/opt/homebrew/bin/agy", "/usr/local/bin/agy"}
	if len(got) != 1+len(want) {
		t.Fatalf("candidates = %v", got)
	}
	for i, candidate := range want {
		if got[i+1] != candidate {
			t.Fatalf("candidate %d = %q, want %q", i+1, got[i+1], candidate)
		}
	}

	// A service PATH without the CLI still finds the per-user install.
	t.Setenv("PATH", t.TempDir())
	resolved, err := filepath.EvalSymlinks(want[0])
	if err != nil {
		t.Fatal(err)
	}
	if found, err := lookupBinary(); err != nil || found != resolved {
		t.Fatalf("home fallback = %q, %v (want %q)", found, err, resolved)
	}
}

func TestRunUsageDiscoversAndExecutesCLI(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	pathDir := t.TempDir()
	fakeCLI(t, filepath.Join(pathDir, "agy"), "printf '%s' '"+usageJSON+"'", 0o755)
	t.Setenv("PATH", pathDir)

	raw, err := runUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	obs, err := parseUsage(raw, observed)
	if err != nil || obs.FiveHour == nil || obs.Weekly == nil {
		t.Fatalf("parsed CLI output = %+v, %v", obs, err)
	}
}

func TestExecuteUsageTimeoutKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "fake-agy")
	fakeCLI(t, script, "sleep 60 &\necho \"$!\" > '"+pidFile+"'\nwait", 0o700)

	// Cancel as soon as the CLI's child is running: the kill must reclaim the
	// whole group without depending on how fast a shell starts on this host.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() {
		for range 500 {
			if _, err := os.Stat(pidFile); err == nil {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	started := time.Now()
	if _, err := executeUsage(ctx, script); connector.Classify(err) != protocol.ErrTimeout {
		t.Fatalf("timed out CLI = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("cancellation took %v", elapsed)
	}

	waitProcessGone(t, waitPID(t, pidFile))
}

func TestExecuteUsageDeadlineKillsHelperHoldingOutput(t *testing.T) {
	// Keep the drain timer well past the deadline so only the context can fire.
	setDrainTimeout(t, 10*time.Second)
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "fake-agy")
	// The CLI exits immediately while its helper inherits stdout and keeps the
	// pipe open: os/exec alone would only reach WaitDelay after the deadline.
	fakeCLI(t, script, "sleep 30 &\necho \"$!\" > '"+pidFile+"'\nexit 0", 0o700)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := time.Now()
	if _, err := executeUsage(ctx, script); connector.Classify(err) != protocol.ErrTimeout {
		t.Fatalf("deadline with a lingering helper = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("cleanup took %v", elapsed)
	}
	waitProcessGone(t, waitPID(t, pidFile))
}

// TestExecuteUsageKillsHelperAfterDrainTimeout covers the case where the CLI
// exits on its own but a helper keeps stdout open. The drain timeout closes the
// pipes without signalling the helper, so the connector must reclaim the group
// for both a successful and a failed CLI exit.
func TestExecuteUsageKillsHelperAfterDrainTimeout(t *testing.T) {
	for _, tc := range []struct{ name, exit string }{
		{"success", "exit 0"},
		{"failure", "exit 3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setDrainTimeout(t, 150*time.Millisecond)
			dir := t.TempDir()
			pidFile := filepath.Join(dir, "child.pid")
			script := filepath.Join(dir, "fake-agy")
			fakeCLI(t, script, "sleep 30 &\necho \"$!\" > '"+pidFile+"'\n"+tc.exit, 0o700)

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			started := time.Now()
			if _, err := executeUsage(ctx, script); connector.Classify(err) != protocol.ErrNetwork {
				t.Fatalf("draining CLI = %v", err)
			}
			if elapsed := time.Since(started); elapsed > 5*time.Second {
				t.Fatalf("drain cleanup took %v", elapsed)
			}
			waitProcessGone(t, waitPID(t, pidFile))
		})
	}
}

func setDrainTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	previous := drainTimeout
	drainTimeout = d
	t.Cleanup(func() { drainTimeout = previous })
}

func waitPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if raw, err := os.ReadFile(path); err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("process ID file %s never appeared", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("process %d survived cancellation", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestExecuteUsageDeadlineStopsLongRunningCLI(t *testing.T) {
	script := filepath.Join(t.TempDir(), "fake-agy")
	fakeCLI(t, script, "sleep 60", 0o700)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := executeUsage(ctx, script); connector.Classify(err) != protocol.ErrTimeout {
		t.Fatalf("deadline kill = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("deadline cancellation took %v", elapsed)
	}
}

func TestExecuteUsageRejectsOversizedOutput(t *testing.T) {
	script := filepath.Join(t.TempDir(), "fake-agy")
	// 2 MiB of output must trip the cap and stop the CLI.
	fakeCLI(t, script, "head -c 2000000 /dev/zero | tr '\\0' x", 0o700)
	if _, err := executeUsage(context.Background(), script); connector.Classify(err) != protocol.ErrSchemaChanged {
		t.Fatalf("oversized output = %v", err)
	}
}

func TestCappedBufferKeepsPrefixAndStopsOnce(t *testing.T) {
	var overflow int
	b := &cappedBuffer{max: 4, onOverflow: func() { overflow++ }}
	if n, err := b.Write([]byte("abcdef")); err != nil || n != 6 {
		t.Fatalf("write = %d, %v", n, err)
	}
	if !b.overflow || b.buf.String() != "abcd" || overflow != 1 {
		t.Fatalf("buffer = %+v, overflow calls = %d", b, overflow)
	}
	if n, err := b.Write([]byte("gh")); err != nil || n != 2 || b.buf.String() != "abcd" || overflow != 1 {
		t.Fatalf("late write = %d, %v, %q", n, err, b.buf.String())
	}
}

func TestCLIEnvForcesNonInteractiveTerminal(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "0")
	var term, noColor int
	for _, kv := range cliEnv() {
		switch {
		case strings.HasPrefix(kv, "TERM="):
			term++
			if kv != "TERM=dumb" {
				t.Fatalf("TERM entry = %q", kv)
			}
		case strings.HasPrefix(kv, "NO_COLOR="):
			noColor++
			if kv != "NO_COLOR=1" {
				t.Fatalf("NO_COLOR entry = %q", kv)
			}
		}
	}
	if term != 1 || noColor != 1 {
		t.Fatalf("TERM entries = %d, NO_COLOR entries = %d", term, noColor)
	}
}

func TestClassifyUsageError(t *testing.T) {
	for _, tc := range []struct {
		name           string
		stdout, stderr string
		want           protocol.ErrorClass
	}{
		{"unknown flag", "", "Incorrect Usage: flag provided but not defined: -json", protocol.ErrUnsupported},
		{"unknown command", "", `unknown command "usage" for "agy"`, protocol.ErrUnsupported},
		{"unauthorized", "", "auth failed: 401 Unauthorized", protocol.ErrAuth},
		{"forbidden", "", "HTTP 403 forbidden", protocol.ErrAuth},
		{"suspended account", "", "account suspended", protocol.ErrAuth},
		{"rate limited", "", "429 Too Many Requests", protocol.ErrRateLimited},
		{"resource exhausted", `{"error":"RESOURCE_EXHAUSTED"}`, "", protocol.ErrRateLimited},
		{"generic failure", "", "connection reset by peer", protocol.ErrNetwork},
		{"decimal is not a status", `{"remaining_fraction":0.403}`, "boom", protocol.ErrNetwork},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := classifyUsageError(context.Background(), []byte(tc.stdout), []byte(tc.stderr), errors.New("exit status 1"))
			if connector.Classify(err) != tc.want {
				t.Fatalf("class = %v, want %v", err, tc.want)
			}
			for _, leaked := range []string{"boom", "RESOURCE_EXHAUSTED", "Unauthorized", "suspended"} {
				if strings.Contains(err.Error(), leaked) {
					t.Fatalf("error leaked CLI output: %v", err)
				}
			}
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := classifyUsageError(ctx, nil, nil, context.Canceled); connector.Classify(err) != protocol.ErrTimeout {
		t.Fatalf("cancelled run = %v", err)
	}
	expired, done := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer done()
	if err := classifyUsageError(expired, nil, nil, context.DeadlineExceeded); connector.Classify(err) != protocol.ErrTimeout {
		t.Fatalf("expired deadline = %v", err)
	}
}
