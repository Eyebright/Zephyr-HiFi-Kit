// Package atomicfile replaces private agent files without exposing partial writes.
package atomicfile

import (
	"os"
	"path/filepath"
)

// Write syncs a new, private file in the destination directory before renaming it.
// A failed write or rename leaves the previous destination untouched.
func Write(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".agent-write-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
