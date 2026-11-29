package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestImportLocalVersion(t *testing.T) {
	base := setup(t, "dev")
	if s, b := doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"}); s != 201 {
		t.Fatalf("create app: %d %s", s, b)
	}
	dir := t.TempDir()
	pkg := filepath.Join(dir, "RoonBridge_linuxarmv8.tar.bz2")
	body := []byte("vendor-tarball-bytes")
	if err := os.WriteFile(pkg, body, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	want := hex.EncodeToString(sum[:])

	s, b := doJSON(t, "POST", base+"/apps/roonbridge/versions/import-local", map[string]any{
		"version": "2.70.1671", "arch": "arm64", "format": "tar.bz2",
		"local_path": pkg, "units": []string{"roonbridge.service"},
	})
	if s != 201 {
		t.Fatalf("import: %d %s", s, b)
	}
	v := mustJSON(t, b)
	if v["sha256"] != want || v["format"] != "tar.bz2" || v["signed"] != true {
		t.Fatalf("version fields: %s", b)
	}
	if _, b := doJSON(t, "GET", base+"/apps/roonbridge/versions", nil); !bytes.Contains(b, []byte("2.70.1671")) {
		t.Fatalf("version not listed: %s", b)
	}

	cases := []struct {
		name string
		body map[string]any
	}{
		{"relative path", map[string]any{"version": "1", "arch": "arm64", "format": "deb", "local_path": "relative.deb"}},
		{"missing file", map[string]any{"version": "1", "arch": "arm64", "format": "deb", "local_path": filepath.Join(dir, "nope.deb")}},
		{"directory", map[string]any{"version": "1", "arch": "arm64", "format": "deb", "local_path": dir}},
		{"bad format", map[string]any{"version": "1", "arch": "arm64", "format": "apt", "local_path": pkg}},
		{"empty version", map[string]any{"arch": "arm64", "format": "deb", "local_path": pkg}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if s, b := doJSON(t, "POST", base+"/apps/roonbridge/versions/import-local", c.body); s != 400 {
				t.Fatalf("got %d want 400 (%s)", s, b)
			}
		})
	}
	if s, _ := doJSON(t, "POST", base+"/apps/missing/versions/import-local", map[string]any{
		"version": "1", "arch": "arm64", "format": "deb", "local_path": pkg,
	}); s != 404 {
		t.Fatalf("unknown app: %d", s)
	}
}

func TestImportLocalDuplicateCleansNewArtifact(t *testing.T) {
	base, _, dir := setupFull(t, "dev")
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	pkgDir := t.TempDir()
	for _, name := range []string{"first.tar.bz2", "second.tar.bz2"} {
		pkg := filepath.Join(pkgDir, name)
		if err := os.WriteFile(pkg, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		s, b := doJSON(t, "POST", base+"/apps/roonbridge/versions/import-local", map[string]any{
			"version": "1.0", "arch": "arm64", "format": "tar.bz2", "local_path": pkg,
		})
		if name == "first.tar.bz2" && s != 201 {
			t.Fatalf("first import: %d %s", s, b)
		}
		if name == "second.tar.bz2" && s == 201 {
			t.Fatal("duplicate import unexpectedly succeeded")
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "artifacts", "roonbridge", "1.0", "arm64", "second.tar.bz2")); !os.IsNotExist(err) {
		t.Fatalf("duplicate artifact not cleaned: %v", err)
	}
	stored, err := os.ReadFile(filepath.Join(dir, "artifacts", "roonbridge", "1.0", "arm64", "first.tar.bz2"))
	if err != nil || string(stored) != "first.tar.bz2" {
		t.Fatalf("original artifact changed: %q %v", stored, err)
	}
}

func TestImportLocalSignaturePath(t *testing.T) {
	base := setup(t, "dev")
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	dir := t.TempDir()
	pkg := filepath.Join(dir, "vendor.tar.bz2")
	if err := os.WriteFile(pkg, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, sigPath := range []string{"enforce", "dev", "vendor.tar.bz2.asc"} {
		s, b := doJSON(t, "POST", base+"/apps/roonbridge/versions/import-local", map[string]any{
			"version": "1", "arch": "arm64", "format": "tar.bz2", "local_path": pkg, "signature_path": sigPath,
		})
		if s != 400 {
			t.Fatalf("signature path %q: got %d want 400 (%s)", sigPath, s, b)
		}
		if got := mustJSON(t, b)["code"]; got != "signature_path_absolute_required" {
			t.Fatalf("signature path %q: code=%v (%s)", sigPath, got, b)
		}
	}

	sigPath := filepath.Join(dir, "vendor.tar.bz2.asc")
	if err := os.WriteFile(sigPath, []byte("detached-signature"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, b := doJSON(t, "POST", base+"/apps/roonbridge/versions/import-local", map[string]any{
		"version": "2", "arch": "arm64", "format": "tar.bz2", "local_path": pkg, "signature_path": sigPath,
	})
	if s != 201 {
		t.Fatalf("absolute signature path: %d %s", s, b)
	}
	if v := mustJSON(t, b); v["signed"] != true {
		t.Fatalf("signed version fields: %s", b)
	}
}

func TestImportLocalEnforceRequiresSignature(t *testing.T) {
	base := setup(t, "enforce")
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	pkg := filepath.Join(t.TempDir(), "vendor.tar.bz2")
	os.WriteFile(pkg, []byte("x"), 0o644)
	s, b := doJSON(t, "POST", base+"/apps/roonbridge/versions/import-local", map[string]any{
		"version": "2.70.1671", "arch": "arm64", "format": "tar.bz2", "local_path": pkg,
	})
	if s != 400 {
		t.Fatalf("enforce unsigned: %d %s", s, b)
	}
}
