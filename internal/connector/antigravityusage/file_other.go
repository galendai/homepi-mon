//go:build !darwin && !linux

package antigravityusage

import (
	"errors"
	"os"
)

func lockDir(string) (*os.File, error)   { return nil, errors.ErrUnsupported }
func openQuota(string) (*os.File, error) { return nil, errors.ErrUnsupported }
