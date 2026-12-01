package displaydeploy

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/galendai/homepi-mon/internal/config"
	"github.com/galendai/homepi-mon/internal/deviceacl"
	"github.com/galendai/homepi-mon/internal/displayconfig"
	"github.com/galendai/homepi-mon/internal/secretstore"
)

var (
	ErrHomeImageTargetChanged = errors.New("display deploy: home image target changed")
	ErrHomeImageUnsupported   = errors.New("display deploy: the running display needs a GUI build with home image support")
)

//go:embed homeimage.sh
var homeImageScript string

// HomeImageTarget returns the last applied, still-paired device. Drafts and
// suggested defaults are never destinations for a file transfer.
func (m *Manager) HomeImageTarget(ctx context.Context) (deviceID, revision string, err error) {
	p, token, err := m.homeImageProfile(ctx)
	if token == "" || err != nil {
		return "", "", err
	}
	return p.DeviceID, homeImageRevision(p, token), nil
}

func (m *Manager) homeImageProfile(ctx context.Context) (Profile, string, error) {
	p, saved, err := m.readSavedProfile()
	if !saved || err != nil {
		return Profile{}, "", err
	}
	if !safeHost.MatchString(p.SSHHost) || p.DataDir != displayconfig.DefaultDataDir {
		return Profile{}, "", errors.New("display deploy: invalid saved home image target")
	}
	cfg, err := config.Load(m.configPath)
	if err != nil {
		return Profile{}, "", err
	}
	for _, d := range cfg.Devices {
		if d.ID == p.DeviceID && d.TokenRef == p.DeviceTokenRef {
			token, err := m.store.Get(ctx, d.TokenRef)
			if errors.Is(err, secretstore.ErrNotFound) {
				return Profile{}, "", nil
			}
			if err != nil {
				return Profile{}, "", errors.New("display deploy: device credential unavailable")
			}
			acl, err := deviceacl.Load(m.revocationPath)
			if err != nil {
				return Profile{}, "", errors.New("display deploy: device revocations unavailable")
			}
			if acl.IsRevoked(token) {
				return Profile{}, "", nil
			}
			return p, token, nil
		}
	}
	return Profile{}, "", nil
}

// A re-pair can reuse both the ID and the keyring reference. Bind previews
// to the actual credential generation without exposing the bearer token.
func homeImageRevision(p Profile, token string) string {
	mac := hmac.New(sha256.New, []byte(token))
	fmt.Fprintf(mac, "home-image-profile-v1\x00%s", profileHash(p))
	return fmt.Sprintf("%x", mac.Sum(nil))
}

func homeImageProof(nonce, device, url, token string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(nonce+"\x00"+device+"\x00"+url+"\x00"+token)))
}

// SetHomeImage installs one complete image, or restores the built-in art when
// pixels is nil. Authorize the recipient before releasing any image bytes.
func (m *Manager) SetHomeImage(ctx context.Context, revision string, pixels []byte) error {
	if pixels != nil && len(pixels) != displayconfig.HomeImageSize {
		return errors.New("display deploy: invalid home image size")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, token, err := m.homeImageProfile(ctx)
	if err != nil {
		return err
	}
	if token == "" || homeImageRevision(p, token) != revision {
		return ErrHomeImageTargetChanged
	}
	runner, ok := m.runner.(interface {
		sendHomeImage(context.Context, string, string, func(string) ([]byte, error)) error
	})
	if !ok {
		return errors.New("display deploy: verified image transfer unavailable")
	}
	var random [32]byte
	rand.Read(random[:])
	nonce := fmt.Sprintf("%x", random)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return runner.sendHomeImage(ctx, p.SSHHost, nonce, func(proof string) ([]byte, error) {
		expected := homeImageProof(nonce, p.DeviceID, p.NodeURL, token)
		if subtle.ConstantTimeCompare([]byte(proof), []byte(expected)) != 1 {
			return nil, ErrHomeImageTargetChanged
		}
		_, current, err := m.HomeImageTarget(ctx)
		if err != nil {
			return nil, err
		}
		if current != revision {
			return nil, ErrHomeImageTargetChanged
		}
		digest := "default"
		if pixels != nil {
			digest = fmt.Sprintf("%x", sha256.Sum256(pixels))
		}
		return append([]byte(digest+"\n"), pixels...), nil
	})
}

var errImageTransfer = errors.New("display deploy: could not confirm the home image operation over SSH")

func (SSHRunner) sendHomeImage(ctx context.Context, host, nonce string, authorize func(string) ([]byte, error)) error {
	cmd, err := sshCommand(ctx, host, homeImageScript)
	if err != nil {
		return err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return errImageTransfer
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return errImageTransfer
	}
	if err := cmd.Start(); err != nil {
		return errImageTransfer
	}
	err = exchangeHomeImage(in, out, nonce, authorize)
	in.Close()
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	if cmd.Wait() != nil {
		return errImageTransfer
	}
	return nil
}

// Keep the challenge and the write in one SSH session under one deployment
// lock. A changed SSH alias cannot receive the second half of the transfer.
func exchangeHomeImage(in io.WriteCloser, out io.Reader, nonce string, authorize func(string) ([]byte, error)) error {
	if _, err := io.WriteString(in, nonce+"\n"); err != nil {
		return errImageTransfer
	}
	reader := bufio.NewReaderSize(out, 128)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return errImageTransfer
	}
	switch string(line) {
	case "unsupported\n":
		return ErrHomeImageUnsupported
	case "target_changed\n":
		return ErrHomeImageTargetChanged
	}
	payload, err := authorize(string(line[:len(line)-1]))
	if err != nil {
		return err
	}
	if _, err := in.Write(payload); err != nil {
		return errImageTransfer
	}
	if err := in.Close(); err != nil {
		return errImageTransfer
	}
	line, err = reader.ReadSlice('\n')
	if err != nil || string(line) != "applied\n" {
		return errImageTransfer
	}
	return nil
}
