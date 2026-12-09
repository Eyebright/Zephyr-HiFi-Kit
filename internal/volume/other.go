//go:build !linux && !windows

package volume

import (
	"context"
	"fmt"
)

// NewWatcher returns an error on unsupported platforms.
func NewWatcher() (Watcher, error) {
	return nil, fmt.Errorf("USB volume monitoring not supported on this platform")
}
