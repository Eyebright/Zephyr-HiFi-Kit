package atomicfile

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteReplacesInPlaceAndLeavesNoScratch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := Write(path, []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, []byte(`{"a":2}`)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != `{"a":2}` {
		t.Fatalf("content = %q (%v)", raw, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "state.json" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("scratch files left behind: %v", names)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, credentials must not be group readable", info.Mode().Perm())
		}
	}
}

func TestWriteKeepsTheOldFileWhenItCannotStart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := Write(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "absent", "state.json")
	if err := Write(missing, []byte("new")); err == nil {
		t.Fatal("write into a missing directory succeeded")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "old" {
		t.Fatalf("unrelated file changed: %q (%v)", raw, err)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("failed write created %s", missing)
	}
	if err := Write(filepath.Join(dir, strings.Repeat("..", 1), "state.json"), []byte("x")); err != nil {
		t.Fatalf("normalised path rejected: %v", err)
	}
}
