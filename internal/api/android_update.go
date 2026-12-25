package api

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	androidUpdateManifestName = "android-update.json"
	androidPackageName        = "hk.zephyr.terminal"
)

var (
	androidVersionRE = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+){1,2}$`)
	// Zephyr Connect is what the Android terminal app is called from 1.16, but the
	// old file name stays legal: releases before it publish under it and the APKs
	// already installed out there still describe those assets. A validator that
	// rejects its own history turns every OTA check into "invalid metadata".
	androidAPKNameRE = regexp.MustCompile(`^(?:Zephyr-Connect|Zephyr-HiFi-Kit-terminal)-[0-9]+(?:\.[0-9]+){1,2}\.apk$`)
	androidSHA256RE  = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
)

type androidUpdateManifest struct {
	PackageName       string   `json:"package_name"`
	VersionName       string   `json:"version_name"`
	VersionCode       int64    `json:"version_code"`
	APKName           string   `json:"apk_name"`
	Size              int64    `json:"size"`
	SHA256            string   `json:"sha256"`
	SigningCertSHA256 string   `json:"signing_cert_sha256"`
	ABIs              []string `json:"abis"`
	ReleaseNotes      string   `json:"release_notes"`
}

type androidUpdateResponse struct {
	androidUpdateManifest
	DownloadURL string `json:"download_url"`
}

func (a *API) androidUpdate(w http.ResponseWriter, r *http.Request) {
	m, err := a.loadAndroidUpdate()
	if err != nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "android_update_unavailable", "安卓升级暂不可用")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, androidUpdateResponse{
		androidUpdateManifest: m,
		DownloadURL:           "/api/v1/android/update/apk/" + url.PathEscape(m.APKName),
	})
}

func (a *API) downloadAndroidUpdate(w http.ResponseWriter, r *http.Request) {
	m, err := a.loadAndroidUpdate()
	if err != nil || r.PathValue("name") != m.APKName {
		writeErrorCode(w, http.StatusNotFound, "android_update_not_found", "安卓升级包不存在")
		return
	}
	apkPath, err := a.androidAPKPath(m)
	if err != nil {
		writeErrorCode(w, http.StatusNotFound, "android_update_not_found", "安卓升级包不存在")
		return
	}
	f, err := os.Open(apkPath)
	if err != nil {
		writeErrorCode(w, http.StatusNotFound, "android_update_not_found", "安卓升级包不存在")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != m.Size {
		writeErrorCode(w, http.StatusNotFound, "android_update_not_found", "安卓升级包不存在")
		return
	}
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("Content-Disposition", `attachment; filename="`+m.APKName+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, m.APKName, fi.ModTime(), f)
}

func (a *API) loadAndroidUpdate() (androidUpdateManifest, error) {
	var m androidUpdateManifest
	f, err := os.Open(filepath.Join(a.cfg.DistDir, androidUpdateManifestName))
	if err != nil {
		return m, err
	}
	defer f.Close()
	if err := json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&m); err != nil {
		return m, err
	}
	if err := validateAndroidUpdateManifest(m); err != nil {
		return m, err
	}
	if _, err := a.androidAPKPath(m); err != nil {
		return m, err
	}
	return m, nil
}

func (a *API) androidAPKPath(m androidUpdateManifest) (string, error) {
	if m.APKName == "" || filepath.Base(m.APKName) != m.APKName || !androidAPKNameRE.MatchString(m.APKName) {
		return "", fmt.Errorf("invalid apk name")
	}
	root, err := filepath.EvalSymlinks(a.cfg.DistDir)
	if err != nil {
		return "", err
	}
	p, err := filepath.EvalSymlinks(filepath.Join(root, m.APKName))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("apk escapes dist")
	}
	fi, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() != m.Size {
		return "", fmt.Errorf("apk size mismatch")
	}
	return p, nil
}

func validateAndroidUpdateManifest(m androidUpdateManifest) error {
	if m.PackageName != androidPackageName || !androidVersionRE.MatchString(m.VersionName) {
		return fmt.Errorf("invalid package or version")
	}
	parts := strings.Split(m.VersionName, ".")
	var major, minor, patch int64
	if _, err := fmt.Sscanf(m.VersionName, "%d.%d", &major, &minor); err != nil {
		return err
	}
	if len(parts) == 3 {
		if _, err := fmt.Sscanf(parts[2], "%d", &patch); err != nil {
			return err
		}
	}
	// The manifest must carry the same number the APK was built with, i.e. one 1000-wide slot
	// per version part, as releaseVersionCode in android/app/build.gradle.kts does. A different
	// width makes the package the terminal installs look newer than the manifest advertises, so
	// the OTA check silently declines to offer it. scripts/versioncode-audit.cjs pins all copies.
	if major > 999 || minor > 999 || patch > 999 || m.VersionCode != major*1_000_000+minor*1_000+patch {
		return fmt.Errorf("version code mismatch")
	}
	if !androidAPKNameRE.MatchString(m.APKName) ||
		(m.APKName != "Zephyr-Connect-"+m.VersionName+".apk" && m.APKName != "Zephyr-HiFi-Kit-terminal-"+m.VersionName+".apk") {
		return fmt.Errorf("apk name mismatch")
	}
	if m.Size <= 0 || m.Size > 1<<30 || !androidSHA256RE.MatchString(m.SHA256) || !androidSHA256RE.MatchString(m.SigningCertSHA256) {
		return fmt.Errorf("invalid artifact metadata")
	}
	if len(m.ABIs) == 0 {
		return fmt.Errorf("missing abis")
	}
	for _, abi := range m.ABIs {
		if abi != "arm64-v8a" && abi != "armeabi-v7a" {
			return fmt.Errorf("unsupported abi")
		}
	}
	if _, err := hex.DecodeString(m.SHA256); err != nil {
		return err
	}
	if _, err := hex.DecodeString(m.SigningCertSHA256); err != nil {
		return err
	}
	return nil
}
