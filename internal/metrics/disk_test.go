package metrics

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const gib = int64(1024 * 1024 * 1024)

// stubs replaces the three OS hooks so the ordering, de-duplication and arithmetic
// rules can be pinned without a real volume.
type stubs struct {
	volumes map[string]string
	sizes   map[string][2]int64
}

// abs resolves a target the way the server does, so a relative data directory becomes an
// absolute path under this host's separator.
func (s stubs) abs(path string) (string, error) { return filepath.Join("/root", path), nil }

func (s stubs) key(path string) string {
	if volume, ok := s.volumes[path]; ok {
		return volume
	}
	return ""
}

func (s stubs) usage(path string) (int64, int64, bool) {
	u, ok := s.sizes[path]
	if !ok {
		return 0, 0, false
	}
	return u[0], u[1], true
}

func TestDisksKeepsOneRowPerFilesystemInTargetOrder(t *testing.T) {
	data := filepath.Join("/root", "data")
	shared := filepath.Join("/root", "mnt", "music")
	other := filepath.Join("/root", "mnt", "other")
	unmounted := filepath.Join("/root", "mnt", "unmounted")
	s := stubs{
		volumes: map[string]string{
			data:      "dev-a",
			shared:    "dev-a",
			other:     "dev-b",
			unmounted: "dev-c",
		},
		sizes: map[string][2]int64{
			data:  {100 * gib, 39 * gib},
			other: {2 * gib, 3 * gib / 2},
		},
	}
	got := disks([]DiskTarget{
		{Path: "data", Kind: "data"},
		{Path: filepath.Join("mnt", "music"), Kind: "music"},
		{Path: "  ", Kind: "music"},
		{Path: filepath.Join("mnt", "unmounted"), Kind: "music"},
		{Path: filepath.Join("mnt", "other"), Kind: "music"},
	}, s.abs, s.key, s.usage)
	if len(got) != 2 {
		t.Fatalf("rows: %+v", got)
	}
	if got[0].Kind != "data" || got[0].Path != data {
		t.Fatalf("data row leads: %+v", got[0])
	}
	if got[0].TotalBytes != 100*gib || got[0].UsedBytes != 61*gib || got[0].FreeBytes != 39*gib || got[0].Percent != 61 {
		t.Fatalf("data arithmetic: %+v", got[0])
	}
	if got[1].Path != other || got[1].Percent != 25 {
		t.Fatalf("second volume: %+v", got[1])
	}
	for _, d := range got {
		if d.UsedBytes+d.FreeBytes != d.TotalBytes {
			t.Fatalf("used plus free must equal total: %+v", d)
		}
	}
}

func TestDisksRetriesAFailedVolumeAndClampsRounding(t *testing.T) {
	first := filepath.Join("/root", "first")
	second := filepath.Join("/root", "second")
	full := filepath.Join("/root", "full")
	empty := filepath.Join("/root", "empty")
	s := stubs{
		volumes: map[string]string{first: "dev-x", second: "dev-x", full: "dev-y", empty: "dev-z"},
		sizes: map[string][2]int64{
			second: {10 * gib, 5 * gib},
			full:   {10 * gib, 0},
			empty:  {10 * gib, 10 * gib},
		},
	}
	got := disks([]DiskTarget{
		{Path: "first", Kind: "data"},
		{Path: "second", Kind: "music"},
		{Path: "full", Kind: "music"},
		{Path: "empty", Kind: "music"},
	}, s.abs, s.key, s.usage)
	if len(got) != 3 {
		t.Fatalf("a volume that could not be read must not hide its later twin: %+v", got)
	}
	if got[0].Path != second || got[0].Percent != 50 {
		t.Fatalf("retry row: %+v", got[0])
	}
	if got[1].Percent != 100 || got[2].Percent != 0 {
		t.Fatalf("percent bounds: %+v %+v", got[1], got[2])
	}
}

// TestDisksReadsRealVolumes exercises the platform hooks: the data directory of a
// running server always sits on a filesystem that can be measured on Linux and
// Windows, which are the two supported server hosts.
func TestDisksReadsRealVolumes(t *testing.T) {
	got := Disks([]DiskTarget{{Path: t.TempDir(), Kind: "data"}})
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skipf("no disk reader on %s", runtime.GOOS)
	}
	if len(got) != 1 {
		t.Fatalf("one data directory, one row: %+v", got)
	}
	d := got[0]
	if !filepath.IsAbs(d.Path) || d.Kind != "data" {
		t.Fatalf("absolute data path: %+v", d)
	}
	if d.TotalBytes <= 0 || d.UsedBytes < 0 || d.FreeBytes < 0 || d.UsedBytes+d.FreeBytes != d.TotalBytes {
		t.Fatalf("bytes must add up: %+v", d)
	}
	if d.Percent < 0 || d.Percent > 100 {
		t.Fatalf("percent bounds: %+v", d)
	}
}

func TestDisksFieldNamesMatchTheConsoleContract(t *testing.T) {
	body := string(mustJSON(t, Disk{Path: "/srv/hifihub/data", Kind: "data", TotalBytes: 4 * gib, UsedBytes: 3 * gib, FreeBytes: gib, Percent: 75}))
	for _, want := range []string{`"path"`, `"kind"`, `"total_bytes"`, `"used_bytes"`, `"free_bytes"`, `"percent"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("field %s missing from %s", want, body)
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
