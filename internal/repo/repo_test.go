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

// testSigner mimics the GPG-backed signer: it signs whatever the store handed it
// before the artifact is committed under its final name.
type testSigner struct{ err error }

func (s testSigner) Sign(path string) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return []byte("auto signature over " + string(raw)), nil
}

func TestPutAutoSignsUnsignedArtifactInEnforceMode(t *testing.T) {
	dir := t.TempDir()
	svc := New(dir, testVerifier{mode: "enforce"}, WithSigner(testSigner{}))
	res, err := svc.Put("demo", "1.0", "amd64", "demo.deb", strings.NewReader("artifact"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Signed || res.SigPath != "demo/1.0/amd64/demo.deb.asc" {
		t.Fatalf("auto-signed result = %+v", res)
	}
	assertFileContents(t, svc.AbsPath(res.SigPath), []byte("auto signature over artifact"))
}

func TestPutWithoutSignerStillRejectsUnsigned(t *testing.T) {
	dir := t.TempDir()
	svc := New(dir, testVerifier{mode: "enforce"}, WithSigner(nil))
	_, err := svc.Put("demo", "1.0", "amd64", "demo.deb", strings.NewReader("artifact"), nil)
	if err == nil || !strings.Contains(err.Error(), "NFR-S2") {
		t.Fatalf("expected NFR-S2 rejection, got %v", err)
	}
}

func TestPutAutoSignFailureLeavesNoReleaseFiles(t *testing.T) {
	dir := t.TempDir()
	svc := New(dir, testVerifier{mode: "enforce"}, WithSigner(testSigner{err: errors.New("gpg missing")}))
	if _, err := svc.Put("demo", "1.0", "amd64", "demo.deb", strings.NewReader("artifact"), nil); err == nil {
		t.Fatal("expected auto-sign failure")
	}
	entries, err := os.ReadDir(filepath.Join(dir, "demo", "1.0", "amd64"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary release files left behind: %v", entries)
	}
}

func TestPutOperatorSignaturePreferredOverAutoSign(t *testing.T) {
	dir := t.TempDir()
	svc := New(dir, testVerifier{mode: "enforce"}, WithSigner(testSigner{}))
	res, err := svc.Put("demo", "1.0", "amd64", "demo.deb", strings.NewReader("artifact"), []byte("vendor signature"))
	if err != nil {
		t.Fatal(err)
	}
	assertFileContents(t, svc.AbsPath(res.SigPath), []byte("vendor signature"))
}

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
