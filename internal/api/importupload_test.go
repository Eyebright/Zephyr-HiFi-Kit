package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/repo"
	"hifihub/server/internal/signature"
)

const importRoonFixture = "QlpoOTFBWSZTWesMnCQAAQP/gcOQEABoYf+AFqmbAH/lnkAAKIAIMAEYKhpQJgJgAmjEwAAammMBoDQAAaaDQDQBoEUkmag1NMmmCaA0epoeUMhtS/h3e2Yzmoio90isgBjEip17ZyiFdkog6SWuMaTepIESSctfRbTUnFJ0N0HHsvnmy3bF7Y5VNYmmASzhZb35xLBNshOnNRk3JCQkV0pBZBNMshMKU6JTTyJGJIxm+dGGsxk5Q4hKUok0iZCJxTKyqpIhMAlTCUpo3wEEYLougbYtyTwfHX/VTwcQrF5ClHRWmExiAxIDRSExxDfMgPyLZA587UrPtYTjIZ6x0pq9f5DPWlOVL8t6bNygOxdyRThQkOsMnCQ="

func TestImportUploadAnalyzeAndCommit(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	artifact, err := base64.StdEncoding.DecodeString(importRoonFixture)
	if err != nil {
		t.Fatal(err)
	}
	s, body := doImportUpload(t, base, "roonbridge", "RoonBridge_linuxarmv8.tar.bz2", artifact, []byte("detached-signature"))
	if s != http.StatusOK {
		t.Fatalf("analyze: %d %s", s, body)
	}
	analysis := mustJSON(t, body)
	if analysis["version"] != "2.70.1671" || analysis["arch"] != "arm64" || analysis["format"] != "tar.bz2" {
		t.Fatalf("analysis: %s", body)
	}
	if analysis["signature_provided"] != true || analysis["signature_required"] != false {
		t.Fatalf("signature analysis: %s", body)
	}
	token, _ := analysis["token"].(string)
	if token == "" {
		t.Fatalf("missing token: %s", body)
	}
	if _, b := doJSON(t, "GET", base+"/apps/roonbridge/versions", nil); !bytes.Equal(bytes.TrimSpace(b), []byte("[]")) {
		t.Fatalf("analysis created a version: %s", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "artifacts", "roonbridge")); !os.IsNotExist(err) {
		t.Fatalf("analysis committed an artifact: %v", err)
	}

	s, body = doJSON(t, "POST", base+"/apps/roonbridge/versions/import-upload/commit", map[string]any{
		"token": token, "version": "2.70.1671-fixed", "arch": "arm64", "format": "tar.bz2",
		"units": []string{"roonbridge.service"}, "deps_pkgs": []string{"libasound2"}, "lifecycle": "available",
	})
	if s != http.StatusCreated {
		t.Fatalf("commit: %d %s", s, body)
	}
	v := mustJSON(t, body)
	if v["version"] != "2.70.1671-fixed" || v["signed"] != true {
		t.Fatalf("version: %s", body)
	}
	sum := sha256.Sum256(artifact)
	if v["sha256"] != hex.EncodeToString(sum[:]) || v["size"] != float64(len(artifact)) {
		t.Fatalf("integrity fields: %s", body)
	}
	artifactPath, _ := v["artifact_path"].(string)
	stored, err := os.ReadFile(filepath.Join(dir, "artifacts", filepath.FromSlash(artifactPath)))
	if err != nil || !bytes.Equal(stored, artifact) {
		t.Fatalf("stored artifact: %v", err)
	}
	sigPath, _ := v["signature"].(string)
	sig, err := os.ReadFile(filepath.Join(dir, "artifacts", filepath.FromSlash(sigPath)))
	if err != nil || string(sig) != "detached-signature" {
		t.Fatalf("stored signature: %q %v", sig, err)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "artifacts", ".imports")); err != nil || len(entries) != 0 {
		t.Fatalf("staging not cleaned: %v %v", entries, err)
	}
	if s, _ := doJSON(t, "POST", base+"/apps/roonbridge/versions/import-upload/commit", map[string]any{
		"token": token, "version": "2.70.1671-fixed", "arch": "arm64", "format": "tar.bz2",
	}); s != http.StatusBadRequest {
		t.Fatalf("token replay: %d", s)
	}
}

func TestImportUploadEnforceRequiresSignature(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "enforce")
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	artifact, _ := base64.StdEncoding.DecodeString(importRoonFixture)
	s, body := doImportUpload(t, base, "roonbridge", "RoonBridge_linuxarmv8.tar.bz2", artifact, nil)
	if s != http.StatusOK {
		t.Fatalf("analyze: %d %s", s, body)
	}
	analysis := mustJSON(t, body)
	if analysis["signature_required"] != true || analysis["signature_provided"] != false {
		t.Fatalf("signature analysis: %s", body)
	}
	s, body = doJSON(t, "POST", base+"/apps/roonbridge/versions/import-upload/commit", map[string]any{
		"token": analysis["token"], "version": analysis["version"], "arch": analysis["arch"], "format": analysis["format"],
		"units": analysis["units"], "deps_pkgs": analysis["deps_pkgs"],
	})
	if s != http.StatusBadRequest || mustJSON(t, body)["code"] != "artifact_rejected" {
		t.Fatalf("unsigned commit: %d %s", s, body)
	}
	if _, b := doJSON(t, "GET", base+"/apps/roonbridge/versions", nil); !bytes.Equal(bytes.TrimSpace(b), []byte("[]")) {
		t.Fatalf("unsigned version created: %s", b)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "artifacts", ".imports")); err != nil || len(entries) != 1 {
		t.Fatalf("staging should remain available for a signature retry: %v %v", entries, err)
	}
	s, body = doJSON(t, "POST", base+"/apps/roonbridge/versions/import-upload/commit", map[string]any{
		"token": analysis["token"], "version": analysis["version"], "arch": analysis["arch"], "format": analysis["format"],
	})
	if s != http.StatusBadRequest || mustJSON(t, body)["code"] != "artifact_rejected" {
		t.Fatalf("unsigned retry: %d %s", s, body)
	}
}

// TestImportUploadAutoSignsUnsignedArtifact covers the enforce-mode path where
// the operator supplies no signature: the server signs with its instance key and
// the committed artifact still verifies against the same keyring.
func TestImportUploadAutoSignsUnsignedArtifact(t *testing.T) {
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg not installed")
	}
	base, _, dir, a := setupFullAPI(t, "enforce")
	home := shortKeyring(t)
	verifier := signature.New("enforce", home)
	a.repo = repo.New(filepath.Join(dir, "artifacts"), verifier, repo.WithSigner(signature.NewSigner("enforce", home, "")))
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	artifact, _ := base64.StdEncoding.DecodeString(importRoonFixture)
	s, body := doImportUpload(t, base, "roonbridge", "RoonBridge_linuxarmv8.tar.bz2", artifact, nil)
	if s != http.StatusOK {
		t.Fatalf("analyze: %d %s", s, body)
	}
	analysis := mustJSON(t, body)
	if analysis["signature_auto_sign"] != true {
		t.Fatalf("auto-sign not advertised: %s", body)
	}
	s, body = doJSON(t, "POST", base+"/apps/roonbridge/versions/import-upload/commit", map[string]any{
		"token": analysis["token"], "version": analysis["version"], "arch": analysis["arch"], "format": analysis["format"],
		"units": analysis["units"], "deps_pkgs": analysis["deps_pkgs"],
	})
	if s != http.StatusCreated {
		t.Fatalf("auto-signed commit: %d %s", s, body)
	}
	v := mustJSON(t, body)
	if v["signed"] != true {
		t.Fatalf("version not marked signed: %s", body)
	}
	artPath := filepath.Join(dir, "artifacts", filepath.FromSlash(v["artifact_path"].(string)))
	sigPath := filepath.Join(dir, "artifacts", filepath.FromSlash(v["signature"].(string)))
	armor, err := os.ReadFile(sigPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(armor, []byte("-----BEGIN PGP SIGNATURE-----")) {
		t.Fatalf("stored signature is not an armored gpg signature: %q", armor)
	}
	if err := verifier.Verify(artPath, sigPath); err != nil {
		t.Fatalf("auto signature does not verify: %v", err)
	}
}

// shortKeyring returns an isolated GPG keyring location. The gpg shipped with Git
// for Windows refuses to start gpg-agent when its socket path exceeds roughly 100
// characters, which t.TempDir() does by nesting the test name and its counter
// under the Windows TEMP directory, so the keyring lives directly in TEMP.
func shortKeyring(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(os.TempDir(), "hfg")
	if err != nil {
		t.Skipf("cannot create a short keyring path: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestImportUploadCommitSupplementsSignature(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	artifact, _ := base64.StdEncoding.DecodeString(importRoonFixture)
	s, body := doImportUpload(t, base, "roonbridge", "RoonBridge_linuxarmv8.tar.bz2", artifact, nil)
	if s != http.StatusOK {
		t.Fatalf("analyze: %d %s", s, body)
	}
	analysis := mustJSON(t, body)
	s, body = doImportCommit(t, base, "roonbridge", map[string]any{
		"token": analysis["token"], "version": analysis["version"], "arch": analysis["arch"], "format": analysis["format"],
		"units": analysis["units"], "deps_pkgs": analysis["deps_pkgs"],
	}, []byte("supplemental-signature"))
	if s != http.StatusCreated {
		t.Fatalf("commit with supplemental signature: %d %s", s, body)
	}
	v := mustJSON(t, body)
	sigPath, _ := v["signature"].(string)
	sig, err := os.ReadFile(filepath.Join(dir, "artifacts", filepath.FromSlash(sigPath)))
	if err != nil || string(sig) != "supplemental-signature" {
		t.Fatalf("supplemental signature not committed: %q %v", sig, err)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "artifacts", ".imports")); err != nil || len(entries) != 0 {
		t.Fatalf("staging not cleaned: %v %v", entries, err)
	}
}

func TestImportUploadDuplicateVersionDoesNotOverwrite(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	artifact, _ := base64.StdEncoding.DecodeString(importRoonFixture)
	s, body := doImportUpload(t, base, "roonbridge", "RoonBridge_linuxarmv8.tar.bz2", artifact, []byte("original-signature"))
	if s != http.StatusOK {
		t.Fatalf("first analyze: %d %s", s, body)
	}
	first := mustJSON(t, body)
	s, body = doJSON(t, "POST", base+"/apps/roonbridge/versions/import-upload/commit", map[string]any{
		"token": first["token"], "version": first["version"], "arch": first["arch"], "format": first["format"],
		"units": first["units"], "deps_pkgs": first["deps_pkgs"],
	})
	if s != http.StatusCreated {
		t.Fatalf("first commit: %d %s", s, body)
	}
	originalVersion := mustJSON(t, body)
	originalPath := filepath.Join(dir, "artifacts", filepath.FromSlash(originalVersion["artifact_path"].(string)))
	originalSigPath := filepath.Join(dir, "artifacts", filepath.FromSlash(originalVersion["signature"].(string)))

	replacement := append(append([]byte(nil), artifact...), []byte("replacement")...)
	s, body = doImportUpload(t, base, "roonbridge", "RoonBridge_linuxarmv8.tar.bz2", replacement, []byte("replacement-signature"))
	if s != http.StatusOK {
		t.Fatalf("second analyze: %d %s", s, body)
	}
	second := mustJSON(t, body)
	s, body = doJSON(t, "POST", base+"/apps/roonbridge/versions/import-upload/commit", map[string]any{
		"token": second["token"], "version": second["version"], "arch": second["arch"], "format": second["format"],
		"units": second["units"], "deps_pkgs": second["deps_pkgs"],
	})
	if s != http.StatusConflict || mustJSON(t, body)["code"] != "artifact_version_exists" {
		t.Fatalf("duplicate commit: %d %s", s, body)
	}
	stored, err := os.ReadFile(originalPath)
	if err != nil || !bytes.Equal(stored, artifact) {
		t.Fatalf("existing artifact changed: %v", err)
	}
	storedSig, err := os.ReadFile(originalSigPath)
	if err != nil || string(storedSig) != "original-signature" {
		t.Fatalf("existing signature changed: %q %v", storedSig, err)
	}
	if _, b := doJSON(t, "GET", base+"/apps/roonbridge/versions", nil); !bytes.Contains(b, []byte(originalVersion["sha256"].(string))) {
		t.Fatalf("catalog integrity changed: %s", b)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "artifacts", ".imports")); err != nil || len(entries) != 2 {
		t.Fatalf("duplicate staging should remain retryable: %v %v", entries, err)
	}
	s, body = doJSON(t, "POST", base+"/apps/roonbridge/versions/import-upload/commit", map[string]any{
		"token": second["token"], "version": "2.70.1672", "arch": second["arch"], "format": second["format"],
		"units": second["units"], "deps_pkgs": second["deps_pkgs"],
	})
	if s != http.StatusCreated {
		t.Fatalf("retry with new version: %d %s", s, body)
	}
}

func TestImportUploadCommitRejectsFormatMismatch(t *testing.T) {
	base, _, _, _ := setupFullAPI(t, "dev")
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	artifact, _ := base64.StdEncoding.DecodeString(importRoonFixture)
	s, body := doImportUpload(t, base, "roonbridge", "RoonBridge_linuxarmv8.tar.bz2", artifact, nil)
	if s != http.StatusOK {
		t.Fatalf("analyze: %d %s", s, body)
	}
	analysis := mustJSON(t, body)
	s, body = doJSON(t, "POST", base+"/apps/roonbridge/versions/import-upload/commit", map[string]any{
		"token": analysis["token"], "version": analysis["version"], "arch": analysis["arch"], "format": "deb",
	})
	if s != http.StatusBadRequest || mustJSON(t, body)["code"] != "artifact_metadata_invalid" {
		t.Fatalf("format mismatch: %d %s", s, body)
	}
	s, body = doJSON(t, "POST", base+"/apps/roonbridge/versions/import-upload/commit", map[string]any{
		"token": analysis["token"], "version": analysis["version"], "arch": analysis["arch"], "format": analysis["format"],
	})
	if s != http.StatusCreated {
		t.Fatalf("format retry: %d %s", s, body)
	}
}

func TestImportUploadConcurrencyLimit(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	a.importSem <- struct{}{}
	a.importSem <- struct{}{}
	defer func() { <-a.importSem; <-a.importSem }()
	artifact, _ := base64.StdEncoding.DecodeString(importRoonFixture)
	s, body := doImportUpload(t, base, "roonbridge", "RoonBridge_linuxarmv8.tar.bz2", artifact, nil)
	if s != http.StatusTooManyRequests || mustJSON(t, body)["code"] != "import_upload_busy" {
		t.Fatalf("concurrency limit: %d %s", s, body)
	}
}

func TestImportCleanupPreservesActiveUploads(t *testing.T) {
	_, _, dir, a := setupFullAPI(t, "dev")
	stageDir := filepath.Join(dir, "artifacts", ".imports")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	activePath := filepath.Join(stageDir, "upload-active")
	if err := os.WriteFile(activePath, []byte("active"), 0o600); err != nil {
		t.Fatal(err)
	}
	orphanPath := filepath.Join(stageDir, "upload-orphan")
	if err := os.WriteFile(orphanPath, []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * importStageTTL)
	if err := os.Chtimes(activePath, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(orphanPath, old, old); err != nil {
		t.Fatal(err)
	}
	a.imports["active"] = &stagedImport{path: activePath, expiresAt: time.Now().Add(time.Hour)}
	a.cleanupStagedImports(stageDir)
	if _, err := os.Stat(activePath); err != nil {
		t.Fatalf("active upload removed: %v", err)
	}
	if _, err := os.Stat(orphanPath); !os.IsNotExist(err) {
		t.Fatalf("orphan upload retained: %v", err)
	}
	a.importMu.Lock()
	a.imports["active"].expiresAt = time.Now().Add(-time.Minute)
	a.importMu.Unlock()
	a.cleanupStagedImports(stageDir)
	if _, err := os.Stat(activePath); !os.IsNotExist(err) {
		t.Fatalf("expired upload retained: %v", err)
	}
}

func TestImportUploadExpiredToken(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	artifact, _ := base64.StdEncoding.DecodeString(importRoonFixture)
	s, body := doImportUpload(t, base, "roonbridge", "RoonBridge_linuxarmv8.tar.bz2", artifact, nil)
	if s != http.StatusOK {
		t.Fatalf("analyze: %d %s", s, body)
	}
	analysis := mustJSON(t, body)
	token, _ := analysis["token"].(string)
	a.importMu.Lock()
	a.imports[token].expiresAt = time.Now().Add(-time.Minute)
	a.importMu.Unlock()
	s, body = doJSON(t, "POST", base+"/apps/roonbridge/versions/import-upload/commit", map[string]any{
		"token": token, "version": "2.70.1671", "arch": "arm64", "format": "tar.bz2",
	})
	if s != http.StatusGone || mustJSON(t, body)["code"] != "import_upload_expired" {
		t.Fatalf("expired token: %d %s", s, body)
	}
}

func TestImportUploadRejectsMalformedArtifact(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	s, body := doImportUpload(t, base, "roonbridge", "broken.tar.bz2", []byte("not an archive"), nil)
	if s != http.StatusBadRequest || mustJSON(t, body)["code"] != "artifact_analysis_failed" {
		t.Fatalf("malformed artifact: %d %s", s, body)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "artifacts", ".imports")); err != nil || len(entries) != 0 {
		t.Fatalf("malformed staging not cleaned: %v %v", entries, err)
	}
}

func TestImportUploadRoutesRequireRemoteAdmin(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	doJSON(t, "POST", base+"/apps", map[string]any{"app_id": "roonbridge", "name": "Roon Bridge", "category": "renderer"})
	for _, path := range []string{
		"/apps/roonbridge/versions/import-upload",
		"/apps/roonbridge/versions/import-upload/commit",
	} {
		if status := remoteGateCall(t, a, "POST", path, "{}"); status != http.StatusUnauthorized {
			t.Fatalf("%s: got %d want 401", path, status)
		}
	}
}

func doImportCommit(t *testing.T, base, appID string, meta map[string]any, sig []byte) (int, []byte) {
	t.Helper()
	if sig == nil {
		return doJSON(t, "POST", base+"/apps/"+appID+"/versions/import-upload/commit", meta)
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("meta", string(metaJSON)); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("signature", "package.tar.bz2.asc")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(sig); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	target := base + "/apps/" + appID + "/versions/import-upload/commit"
	req, err := http.NewRequest("POST", target, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Origin", "http://"+req.URL.Host)
	resp, err := testClient(target).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, data
}

func doImportUpload(t *testing.T, base, appID, filename string, artifact, sig []byte) (int, []byte) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("artifact", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(artifact); err != nil {
		t.Fatal(err)
	}
	if sig != nil {
		part, err = writer.CreateFormFile("signature", filename+".asc")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(sig); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	target := base + "/apps/" + appID + "/versions/import-upload"
	req, err := http.NewRequest("POST", target, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Origin", "http://"+req.URL.Host)
	resp, err := testClient(target).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, data
}

func TestImportCommitValidation(t *testing.T) {
	valid := []string{"roonbridge.service"}
	deps := []string{"libasound2 | libasound2t64 (>= 1)"}
	if !validImportCommit("0123456789abcdef0123456789abcdef", "2.70.1671", "arm64", "tar.bz2", "available", valid, deps) {
		t.Fatal("valid metadata rejected")
	}
	for _, version := range []string{"", "../escape", "a/b", `a\b`, "line\nbreak"} {
		if validImportCommit("0123456789abcdef0123456789abcdef", version, "arm64", "tar.bz2", "", valid, deps) {
			t.Fatalf("unsafe version accepted: %q", version)
		}
	}
	for _, unit := range []string{"../bad.service", "-bad.service", "bad"} {
		if validImportCommit("0123456789abcdef0123456789abcdef", "1.2", "arm64", "tar.bz2", "", []string{unit}, deps) {
			t.Fatalf("unsafe unit accepted: %q", unit)
		}
	}
}
