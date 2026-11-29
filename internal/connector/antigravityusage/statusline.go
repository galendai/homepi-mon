package antigravityusage

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/galendai/homepi-mon/internal/config"
	"github.com/galendai/homepi-mon/internal/connector"
	"github.com/galendai/homepi-mon/internal/protocol"
)

const cacheName = "quota.json"

func cacheDir() (string, error) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return "", connector.Errorf(protocol.ErrUnsupported, "Antigravity quota collection requires macOS or Linux")
	}
	if dir := os.Getenv("HOMEPI_NODE_DATA_DIR"); dir != "" {
		if !filepath.IsAbs(dir) {
			return "", connector.Errorf(protocol.ErrInvalidConfig, "Antigravity status line requires an absolute HOMEPI_NODE_DATA_DIR")
		}
		return filepath.Join(dir, "antigravity"), nil
	}
	root, err := os.UserCacheDir()
	if err != nil {
		return "", connector.Errorf(protocol.ErrInvalidConfig, "cannot locate the user cache directory")
	}
	return filepath.Join(root, "homepi-node", "antigravity"), nil
}

// RecordStatusLine accepts one event on stdin. Empty quota updates during CLI
// startup succeed silently so the CLI continues invoking its status line.
func RecordStatusLine(input io.Reader) error {
	dir, err := cacheDir()
	if err != nil {
		return err
	}
	return record(dir, input, time.Now().UTC())
}

func record(dir string, input io.Reader, at time.Time) error {
	const maxInput = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(input, maxInput+1))
	if err != nil || len(raw) > maxInput {
		return connector.Errorf(protocol.ErrSchemaChanged, "cannot read a bounded Antigravity status line event")
	}
	obs, err := parseStatusLine(raw, at)
	if err != nil || (obs.Gemini == nil && obs.Claude == nil) {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return connector.Errorf(protocol.ErrInvalidConfig, "cannot create the Antigravity quota directory")
	}
	if err := checkDir(dir); err != nil {
		return err
	}
	// Independent CLI sessions may publish concurrently. The directory lock
	// is released by the kernel if the hook exits during publication.
	lock, err := lockDir(dir)
	if err != nil {
		return connector.Errorf(protocol.ErrInvalidConfig, "cannot lock the Antigravity quota directory")
	}
	defer lock.Close()
	path := filepath.Join(dir, cacheName)
	previous, _, err := readObservation(path)
	switch {
	case err == nil:
		age := obs.ObservedAt.Sub(previous.ObservedAt)
		// A future timestamp after a wall-clock correction must not block a new event.
		newerAlreadySaved := age < 0 && !previous.ObservedAt.After(time.Now())
		unchanged := age >= 0 && age < config.AntigravityMinInterval &&
			obs.Gemini.equal(previous.Gemini) && obs.Claude.equal(previous.Claude)
		if newerAlreadySaved || unchanged {
			return nil
		}
	case errors.Is(err, os.ErrNotExist), connector.Classify(err) == protocol.ErrSchemaChanged:
		// A valid callback also repairs a corrupt cache.
	default:
		return err
	}
	if err := replaceObservation(path, obs); err != nil {
		return connector.Errorf(protocol.ErrInvalidConfig, "cannot write the Antigravity quota file")
	}
	return nil
}

func checkDir(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return os.ErrNotExist
	}
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return connector.Errorf(protocol.ErrInvalidConfig, "Antigravity quota directory must be private")
	}
	return nil
}

func readObservation(path string) (observation, os.FileInfo, error) {
	f, err := openQuota(path)
	if errors.Is(err, os.ErrNotExist) {
		return observation{}, nil, os.ErrNotExist
	}
	if err != nil {
		return observation{}, nil, connector.Errorf(protocol.ErrInvalidConfig, "cannot open the Antigravity quota file")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return observation{}, nil, connector.Errorf(protocol.ErrInvalidConfig, "Antigravity quota file must be a private regular file")
	}
	const maxCache = 4096
	raw, err := io.ReadAll(io.LimitReader(f, maxCache+1))
	var obs observation
	if err != nil || len(raw) > maxCache || json.Unmarshal(raw, &obs) != nil ||
		obs.ObservedAt.IsZero() || (obs.Gemini == nil && obs.Claude == nil) || !obs.Gemini.valid() || !obs.Claude.valid() {
		return observation{}, nil, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity quota file")
	}
	return obs, info, nil
}

func replaceObservation(path string, obs observation) error {
	tmp := path + ".tmp"
	// The writer holds the directory lock, so any previous temp was interrupted.
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := json.NewEncoder(f).Encode(obs); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
