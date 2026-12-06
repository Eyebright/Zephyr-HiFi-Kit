//go:build linux

package metrics

import (
	"strconv"
	"syscall"
)

// diskUsage reads a filesystem the way df does: free counts what an unprivileged
// process may still allocate, so the reserved blocks fall into used and used plus
// free always adds up to total.
func diskUsage(path string) (total, free int64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, false
	}
	total = int64(st.Blocks) * int64(st.Bsize)
	free = int64(st.Bavail) * int64(st.Bsize)
	return total, free, total > 0 && free <= total
}

// volumeKey is the device that serves the path, which is what makes two mount points
// on the same filesystem collapse into one entry.
func volumeKey(path string) string {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return ""
	}
	return strconv.FormatUint(uint64(st.Dev), 16)
}
