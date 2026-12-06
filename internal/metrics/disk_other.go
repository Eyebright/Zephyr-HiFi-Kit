//go:build !linux && !windows

package metrics

import "path/filepath"

// diskUsage has no portable call outside Linux and Windows, so the system status
// card simply shows no disk rows where none can be read.
func diskUsage(string) (total, free int64, ok bool) { return 0, 0, false }

// volumeKey treats each path as its own filesystem, which is all that can be known here.
func volumeKey(path string) string { return filepath.Clean(path) }
