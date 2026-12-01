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
	"time"

	"github.com/galendai/homepi-mon/internal/deviceacl"
	"github.com/galendai/homepi-mon/internal/displayconfig"
)

// The runner records exactly what the exchange writes into SSH stdin. The
// callback receives the same bounded response stream used by production.
type imageRunner struct {
	Runner
	host, token, device, url, reply string
	input                           bytes.Buffer
	waiting                         func()
}

type fixtureInput struct{ *bytes.Buffer }

func (fixtureInput) Close() error { return nil }

func (r *imageRunner) sendHomeImage(_ context.Context, host, nonce string, authorize func(string) ([]byte, error)) error {
	r.host = host
	r.input.Reset()
	proof := homeImageProof(nonce, r.device, r.url, r.token)
	if r.waiting != nil {
		r.waiting()
	}
	replies := strings.NewReader(proof + "\n" + r.reply + "\n")
	return exchangeHomeImage(fixtureInput{&r.input}, replies, nonce, authorize)
}

func TestHomeImageUsesSavedPairedProfile(t *testing.T) {
	m, _, _ := newTestManager(t)
	r := &imageRunner{reply: "applied", token: "device-secret"}
	m.runner = r
	ctx := t.Context()
	p, _, err := m.savedProfile()
	if err != nil {
		t.Fatal(err)
	}
	r.device, r.url = p.DeviceID, p.NodeURL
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
	if err != nil || id != p.DeviceID || rev != homeImageRevision(p, r.token) {
		t.Fatalf("saved target %q %q %v", id, rev, err)
	}
	pixels := bytes.Repeat([]byte{0x23, 0xda}, displayconfig.HomeImageSize/2)
	if err := m.SetHomeImage(ctx, profileHash(draft), pixels); !errors.Is(err, ErrHomeImageTargetChanged) {
		t.Fatalf("accepted stale target: %v", err)
	}
	if err := m.SetHomeImage(ctx, rev, pixels[:10]); err == nil || r.host != "" {
		t.Fatal("invalid operation reached SSH")
	}
	if err := m.SetHomeImage(ctx, rev, pixels); err != nil {
		t.Fatal(err)
	}
	if r.host != p.SSHHost {
		t.Fatal("transfer did not use the saved host")
	}
	_, payload, ok := bytes.Cut(r.input.Bytes(), []byte("\n"))
	header := fmt.Sprintf("%x\n", sha256.Sum256(pixels))
	if !ok || !bytes.Equal(payload, append([]byte(header), pixels...)) {
		t.Fatal("unexpected transfer envelope")
	}
	if err := m.SetHomeImage(ctx, rev, nil); err != nil || !bytes.HasSuffix(r.input.Bytes(), []byte("\ndefault\n")) {
		t.Fatalf("restore: %v", err)
	}

	// Re-pair under the same ID and credential reference. An old browser
	// revision may not target the new Pi, and an old Pi cannot receive pixels
	// even when the operator reloads and has the current target revision.
	if err := m.store.Set(ctx, p.DeviceTokenRef, "new-pairing"); err != nil {
		t.Fatal(err)
	}
	_, current, err := m.HomeImageTarget(ctx)
	if err != nil || current == rev {
		t.Fatal("revision survived a re-pair")
	}
	r.host = ""
	if err := m.SetHomeImage(ctx, rev, pixels); !errors.Is(err, ErrHomeImageTargetChanged) || r.host != "" {
		t.Fatal("stale browser contacted the new pairing")
	}
	if err := m.SetHomeImage(ctx, current, pixels); !errors.Is(err, ErrHomeImageTargetChanged) || r.input.Len() != 65 {
		t.Fatal("old kiosk received more than a random challenge")
	}
	r.token = "new-pairing"
	if err := m.SetHomeImage(ctx, current, pixels); err != nil {
		t.Fatal(err)
	}
	acl := deviceacl.New()
	acl.Add(r.token)
	r.waiting = func() {
		if err := acl.Save(m.revocationPath); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.SetHomeImage(ctx, current, pixels); !errors.Is(err, ErrHomeImageTargetChanged) || r.input.Len() != 65 {
		t.Fatal("revocation during challenge released pixels")
	}
	r.host = ""
	if err := m.SetHomeImage(ctx, current, nil); !errors.Is(err, ErrHomeImageTargetChanged) || r.host != "" {
		t.Fatal("revoked credential authorized a restore")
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
	// Minimal DietPi runs systemd without a system bus for the kiosk user.
	write("main-pid", "42\n")
	write("systemctl", "#!/bin/sh\n[ -z \"$HOMEPI_TEST_KIOSK_USER\" ] || exit 1\ncat \"${0%/*}/main-pid\"\n")
	write("runuser", "#!/bin/sh\n[ \"$1 $2 $3\" = '-u homepi-display --' ] || exit 1\nshift 3\nexport HOMEPI_TEST_KIOSK_USER=1\nexec \"$@\"\n")
	write("homepi-display", "#!/bin/sh\n[ \"$*\" = 'config home-image-capability' ] || exit 1\necho "+displayconfig.HomeImageCapability+"\n")
	if err := os.Symlink(filepath.Join(dir, "homepi-display"), filepath.Join(proc, "exe")); err != nil {
		t.Fatal(err)
	}
	write("proc/42/environ", "HOMEPI_DEVICE_TOKEN=env-test-token\x00HOMEPI_DEVICE_ID=old\x00HOMEPI_NODE_URL=https://example.test\x00HOMEPI_DISPLAY_DATA_DIR="+dir+"\x00")
	args := "homepi-display\x00run\x00--token=flag-test-token\x00--pages=HOME,API\x00-device-id\x00pi-kiosk\x00"
	write("proc/42/cmdline", args)
	nonce := strings.Repeat("ac", 32)
	proof := homeImageProof(nonce, "pi-kiosk", "https://example.test", "env-test-token")
	script := strings.NewReplacer("/proc/$pid", dir+"/proc/$pid", "/etc/homepi-display", dir,
		"/usr/local/bin/homepi-display", dir+"/homepi-display", displayconfig.DefaultDataDir, dir).Replace(homeImageScript)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	run := func(digest string, pixels []byte) (string, error) {
		cmd := exec.CommandContext(t.Context(), "sh", "-c", script)
		cmd.Stdin = bytes.NewReader(append(fmt.Appendf(nil, "%s\n%s\n", nonce, digest), pixels...))
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(strings.TrimPrefix(string(out), proof+"\n")), err
	}
	pixels := bytes.Repeat([]byte{0, 10, 240, 255}, displayconfig.HomeImageSize/4)
	digest := fmt.Sprintf("%x", sha256.Sum256(pixels))
	// Drive a real half-duplex exchange: wait for the script's challenge
	// response before sending any pixels and closing stdin.
	exchange := func(payload []byte, restart bool) error {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", "-c", script)
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		err = exchangeHomeImage(stdin, stdout, nonce, func(received string) ([]byte, error) {
			if received != proof {
				return nil, errors.New("incorrect live credential proof")
			}
			if restart {
				write("main-pid", "43\n")
			}
			return payload, nil
		})
		stdin.Close()
		return errors.Join(err, cmd.Wait())
	}
	payload := append([]byte(digest+"\n"), pixels...)
	if err := exchange(payload, false); err != nil {
		t.Fatalf("live exchange: %v", err)
	}
	for _, action := range [][]byte{payload, []byte("default\n")} {
		if err := exchange(action, true); err == nil {
			t.Fatal("committed an image operation after the paired service restarted")
		}
		write("main-pid", "42\n")
	}
	if files, err := filepath.Glob(filepath.Join(dir, ".home-image.*")); err != nil || len(files) != 0 {
		t.Fatalf("aborted transfer left staging files: %v, %v", files, err)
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
