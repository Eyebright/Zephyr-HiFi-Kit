package repo

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testVerifier struct {
	mode string
	err  error
}

func (v testVerifier) Mode() string             { return v.mode }
func (v testVerifier) Verify(_, _ string) error { return v.err }

func TestPutDoesNotOverwriteExistingRelease(t *testing.T) {
	dir := t.TempDir()
	svc := New(dir, testVerifier{mode: "dev"})
	original := []byte("original artifact")
	originalSig := []byte("original signature")
	res, err := svc.Put("demo", "1.0", "amd64", "demo.deb", bytes.NewReader(original), originalSig)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Put("demo", "1.0", "amd64", "demo.deb", strings.NewReader("replacement"), []byte("replacement signature")); err == nil {
		t.Fatal("expected duplicate artifact rejection")
	}
	assertFileContents(t, svc.AbsPath(res.RelPath), original)
	assertFileContents(t, svc.AbsPath(res.SigPath), originalSig)
}

func TestPutVerificationFailureLeavesNoReleaseFiles(t *testing.T) {
	dir := t.TempDir()
	svc := New(dir, testVerifier{mode: "enforce", err: errors.New("bad signature")})
	if _, err := svc.Put("demo", "1.0", "amd64", "demo.deb", strings.NewReader("artifact"), []byte("signature")); err == nil {
		t.Fatal("expected signature rejection")
	}
	releaseDir := filepath.Join(dir, "demo", "1.0", "amd64")
	entries, err := os.ReadDir(releaseDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary release files left behind: %v", entries)
	}
}

func TestPutRejectsOrphanSignatureWithoutCreatingArtifact(t *testing.T) {
	dir := t.TempDir()
	svc := New(dir, testVerifier{mode: "enforce", err: errors.New("bad signature")})
	releaseDir := filepath.Join(dir, "demo", "1.0", "amd64")
	if err := os.MkdirAll(releaseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sigPath := filepath.Join(releaseDir, "demo.deb.asc")
	if err := os.WriteFile(sigPath, []byte("existing signature"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Put("demo", "1.0", "amd64", "demo.deb", strings.NewReader("artifact"), []byte("new signature")); err == nil {
		t.Fatal("expected existing signature rejection")
	}
	assertFileContents(t, sigPath, []byte("existing signature"))
	if _, err := os.Stat(filepath.Join(releaseDir, "demo.deb")); !os.IsNotExist(err) {
		t.Fatalf("artifact unexpectedly created: %v", err)
	}
}

func assertFileContents(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}
