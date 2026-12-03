//go:build !darwin && !linux

package antigravityusage

import (
	"context"

	"github.com/galendai/homepi-mon/internal/connector"
	"github.com/galendai/homepi-mon/internal/protocol"
)

// runUsage reports that scheduled CLI quota collection is unavailable here.
// Windows stays unsupported until the CLI's process handling is verified there.
func runUsage(context.Context) ([]byte, error) {
	return nil, connector.Errorf(protocol.ErrUnsupported, "Antigravity quota collection requires macOS or Linux")
}
