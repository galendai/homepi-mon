//go:build !linux

package localinput

import (
	"context"
	"log/slog"
	"time"
)

// WatchButtons returns a nil channel on non-Linux hosts so the kiosk runs
// identically without local evdev hardware.
func WatchButtons(context.Context, *slog.Logger) <-chan Action {
	return nil
}

// WatchPowerButton blocks until ctx is cancelled on non-Linux hosts.
func WatchPowerButton(ctx context.Context, _ time.Duration, _ *slog.Logger) bool {
	<-ctx.Done()
	return false
}
