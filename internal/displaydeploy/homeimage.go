package displaydeploy

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/galendai/homepi-mon/internal/config"
	"github.com/galendai/homepi-mon/internal/displayconfig"
)

var (
	ErrHomeImageTargetChanged = errors.New("display deploy: home image target changed")
	ErrHomeImageUnsupported   = errors.New("display deploy: the running display needs a GUI build with home image support")
)

//go:embed homeimage.sh
var homeImageScript string

// HomeImageTarget returns the last applied, still-paired device. Drafts and
// suggested defaults are never destinations for a file transfer.
func (m *Manager) HomeImageTarget(_ context.Context) (deviceID, revision string, err error) {
	p, ok, err := m.homeImageProfile()
	if !ok || err != nil {
		return "", "", err
	}
	return p.DeviceID, profileHash(p), nil
}

func (m *Manager) homeImageProfile() (Profile, bool, error) {
	p, saved, err := m.readSavedProfile()
	if !saved || err != nil {
		return Profile{}, false, err
	}
	if !safeHost.MatchString(p.SSHHost) || p.DataDir != displayconfig.DefaultDataDir {
		return Profile{}, false, errors.New("display deploy: invalid saved home image target")
	}
	cfg, err := config.Load(m.configPath)
	if err != nil {
		return Profile{}, false, err
	}
	for _, d := range cfg.Devices {
		if d.ID == p.DeviceID && d.TokenRef == p.DeviceTokenRef {
			return p, true, nil
		}
	}
	return Profile{}, false, nil
}

// SetHomeImage installs one complete image, or restores the built-in art when
// pixels is nil. The caller's revision binds the action to a saved profile.
func (m *Manager) SetHomeImage(ctx context.Context, revision string, pixels []byte) error {
	if pixels != nil && len(pixels) != displayconfig.HomeImageSize {
		return errors.New("display deploy: invalid home image size")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, saved, err := m.homeImageProfile()
	if err != nil {
		return err
	}
	if !saved || profileHash(p) != revision {
		return ErrHomeImageTargetChanged
	}
	digest := "default"
	if pixels != nil {
		digest = fmt.Sprintf("%x", sha256.Sum256(pixels))
	}
	// Hash the binding before transit. The remote process resolves its effective
	// command-line/environment values locally and never returns them over SSH.
	binding := sha256.Sum256([]byte(p.DeviceID + "\n" + p.NodeURL))
	request := append(fmt.Appendf(nil, "%x\n%s\n", binding, digest), pixels...)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := m.runner.Run(ctx, p.SSHHost, homeImageScript, request)
	if err != nil {
		return errors.New("display deploy: could not confirm the home image operation over SSH")
	}
	switch strings.TrimSpace(string(out)) {
	case "applied":
		return nil
	case "target_changed":
		return ErrHomeImageTargetChanged
	case "unsupported":
		return ErrHomeImageUnsupported
	default:
		return errors.New("display deploy: unexpected home image response")
	}
}
