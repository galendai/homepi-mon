package displaydeploy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/galendai/homepi-mon/internal/displayconfig"
)

type imageRunner struct {
	host, script string
	input        []byte
	reply        string
}

func (r *imageRunner) Run(_ context.Context, host, script string, input []byte) ([]byte, error) {
	r.host, r.script, r.input = host, script, input
	return []byte(r.reply), nil
}

func TestHomeImageUsesSavedPairedProfile(t *testing.T) {
	m, _, _ := newTestManager(t)
	r := &imageRunner{reply: "applied"}
	m.runner = r
	ctx := t.Context()
	p, _, err := m.savedProfile()
	if err != nil {
		t.Fatal(err)
	}
	draft := p
	draft.SSHHost = "draft-target"
	m.candidate = &draft
	if id, rev, err := m.HomeImageTarget(ctx); id != "" || rev != "" || err != nil {
		t.Fatalf("unsaved target %q %q %v", id, rev, err)
	}
	if err := m.saveProfile(p); err != nil {
		t.Fatal(err)
	}
	id, rev, err := m.HomeImageTarget(ctx)
	if err != nil || id != p.DeviceID || rev != profileHash(p) {
		t.Fatalf("saved target %q %q %v", id, rev, err)
	}
	pixels := bytes.Repeat([]byte{0x23, 0xda}, displayconfig.HomeImageSize/2)
	if err := m.SetHomeImage(ctx, profileHash(draft), pixels); !errors.Is(err, ErrHomeImageTargetChanged) {
		t.Fatalf("accepted stale target: %v", err)
	}
	if err := m.SetHomeImage(ctx, rev, pixels[:10]); err == nil || r.script != "" {
		t.Fatal("invalid operation reached SSH")
	}
	if err := m.SetHomeImage(ctx, rev, pixels); err != nil {
		t.Fatal(err)
	}
	if r.host != p.SSHHost || r.script != homeImageScript {
		t.Fatal("transfer did not use the saved host and fixed script")
	}
	header := fmt.Sprintf("%x\n%x\n", sha256.Sum256([]byte(p.DeviceID+"\n"+p.NodeURL)), sha256.Sum256(pixels))
	if !bytes.Equal(r.input, append([]byte(header), pixels...)) {
		t.Fatal("unexpected transfer envelope")
	}
	for reply, want := range map[string]error{"unsupported": ErrHomeImageUnsupported, "target_changed": ErrHomeImageTargetChanged, "applied": nil} {
		r.reply = reply
		if err := m.SetHomeImage(ctx, rev, nil); !errors.Is(err, want) || !bytes.HasSuffix(r.input, []byte("\ndefault\n")) {
			t.Fatalf("restore %q: %v", reply, err)
		}
	}
	p.DeviceID = "no-longer-paired"
	if err := m.saveProfile(p); err != nil {
		t.Fatal(err)
	}
	if id, rev, err := m.HomeImageTarget(ctx); id != "" || rev != "" || err != nil {
		t.Fatalf("unpaired target %q %q %v", id, rev, err)
	}
	if err := m.SetHomeImage(ctx, rev, nil); !errors.Is(err, ErrHomeImageTargetChanged) {
		t.Fatalf("unpaired restore: %v", err)
	}
}

// Exercise the production shell transaction with a synthetic process tree and
// systemd response. The test user stands in for the kiosk account.
func TestHomeImageSSHTransaction(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the DietPi script uses GNU coreutils and flock")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	proc := filepath.Join(dir, "proc", "42")
	if err := os.MkdirAll(proc, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write("systemctl", "#!/bin/sh\necho 42\n")
	write("runuser", "#!/bin/sh\n[ \"$1 $2 $3\" = '-u homepi-display --' ] || exit 1\nshift 3\nexec \"$@\"\n")
	write("homepi-display", "#!/bin/sh\n[ \"$*\" = 'config home-image-capability' ] || exit 1\necho "+displayconfig.HomeImageCapability+"\n")
	if err := os.Symlink(filepath.Join(dir, "homepi-display"), filepath.Join(proc, "exe")); err != nil {
		t.Fatal(err)
	}
	write("proc/42/environ", "HOMEPI_DEVICE_ID=old\x00HOMEPI_NODE_URL=https://example.test\x00HOMEPI_DISPLAY_DATA_DIR="+dir+"\x00")
	args := "homepi-display\x00run\x00--pages=HOME,API\x00-device-id\x00pi-kiosk\x00"
	write("proc/42/cmdline", args)
	binding := sha256.Sum256([]byte("pi-kiosk\nhttps://example.test"))
	script := strings.NewReplacer("/proc/$pid", dir+"/proc/$pid", "/etc/homepi-display", dir,
		"/usr/local/bin/homepi-display", dir+"/homepi-display", displayconfig.DefaultDataDir, dir).Replace(homeImageScript)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	run := func(digest string, pixels []byte) (string, error) {
		cmd := exec.CommandContext(t.Context(), "sh", "-c", script)
		cmd.Stdin = bytes.NewReader(append(fmt.Appendf(nil, "%x\n%s\n", binding, digest), pixels...))
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	pixels := bytes.Repeat([]byte{0, 10, 240, 255}, displayconfig.HomeImageSize/4)
	digest := fmt.Sprintf("%x", sha256.Sum256(pixels))
	if out, err := run(digest, pixels); err != nil || out != "applied" {
		t.Fatalf("install: %q %v", out, err)
	}
	for _, bad := range [][]byte{pixels[:15], append(bytes.Clone(pixels), 1), make([]byte, len(pixels))} {
		if _, err := run(digest, bad); err == nil {
			t.Fatal("accepted invalid transfer")
		}
	}
	write("proc/42/cmdline", args+"--data-dir=/tmp\x00")
	if out, err := run("default", nil); err != nil || out != "target_changed" {
		t.Fatalf("mismatched target: %q %v", out, err)
	}
	path := filepath.Join(dir, displayconfig.HomeImageFilename)
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, pixels) {
		t.Fatal("failed transfer changed saved image")
	}
	write("proc/42/cmdline", args)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run("default", nil); err == nil {
		t.Fatal("accepted unexpected file permissions")
	}
	backup := filepath.Join(dir, "backup")
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(backup, path); err != nil {
		t.Fatal(err)
	}
	if _, err := run(digest, pixels); err == nil {
		t.Fatal("accepted a symlink destination")
	}
	if got, err := os.ReadFile(backup); err != nil || !bytes.Equal(got, pixels) {
		t.Fatal("changed an unexpected destination")
	}
	if err := os.Rename(backup, path); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run("default", nil); err != nil || out != "applied" {
		t.Fatalf("restore: %q %v", out, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("custom image remained after restore")
	}
	write("homepi-display", "#!/bin/sh\nexit 1\n")
	if out, err := run(digest, pixels); err != nil || out != "unsupported" {
		t.Fatalf("old binary: %q %v", out, err)
	}
}
