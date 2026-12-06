//go:build windows

package metrics

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// diskUsage asks Windows about the volume that serves the path. The volume root in
// its trailing-separator form is the shape GetDiskFreeSpaceEx documents, and the
// numbers answer for the volume rather than for the folder.
func diskUsage(path string) (total, free int64, ok bool) {
	name, err := windows.UTF16PtrFromString(volumeRoot(path))
	if err != nil {
		return 0, 0, false
	}
	var available, bytes, freeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(name, &available, &bytes, &freeBytes); err != nil {
		return 0, 0, false
	}
	return int64(bytes), int64(available), bytes > 0
}

// volumeKey is the drive or share holding the path, so several folders on D: report
// one disk.
func volumeKey(path string) string { return strings.ToLower(volumeRoot(path)) }

func volumeRoot(path string) string {
	if volume := filepath.VolumeName(path); volume != "" {
		return volume + `\`
	}
	return filepath.Clean(path) + `\`
}
