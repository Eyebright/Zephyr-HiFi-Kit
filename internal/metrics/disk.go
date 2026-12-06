package metrics

import (
	"math"
	"path/filepath"
	"strings"
)

// Disk is one filesystem the server writes to, read where it is mounted.
// The console renders the entries in order, so the data directory leads.
type Disk struct {
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	TotalBytes int64  `json:"total_bytes"`
	UsedBytes  int64  `json:"used_bytes"`
	FreeBytes  int64  `json:"free_bytes"`
	Percent    int    `json:"percent"`
}

// DiskTarget names a path to measure. Kind labels the entry for the console:
// "data" for the directory holding the database, "music" for a library mount.
type DiskTarget struct {
	Path string
	Kind string
}

// Disks measures every target and keeps the first entry of each filesystem, so a
// data directory and a music library that share a volume read as one row.
func Disks(targets []DiskTarget) []Disk {
	return disks(targets, filepath.Abs, volumeKey, diskUsage)
}

// abs, key and usage are the per-call hooks behind Disks: a path resolver, the
// filesystem identity of a path and its capacity. Tests pass their own so the
// ordering and de-duplication rules are checked without touching a real volume.
func disks(targets []DiskTarget, abs func(string) (string, error), key func(string) string, usage func(string) (int64, int64, bool)) []Disk {
	out := []Disk{}
	seen := map[string]bool{}
	for _, t := range targets {
		path := strings.TrimSpace(t.Path)
		if path == "" {
			continue
		}
		if full, err := abs(path); err == nil {
			path = filepath.Clean(full)
		}
		volume := key(path)
		if volume == "" {
			volume = path
		}
		if seen[volume] {
			continue
		}
		total, free, ok := usage(path)
		if !ok || total <= 0 || free < 0 || free > total {
			continue
		}
		seen[volume] = true
		used := total - free
		out = append(out, Disk{
			Path:       path,
			Kind:       t.Kind,
			TotalBytes: total,
			UsedBytes:  used,
			FreeBytes:  free,
			Percent:    int(math.Round(float64(used) / float64(total) * 100)),
		})
	}
	return out
}
