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
	androidUpdateManifestName   = "android-update.json"
	androidPackageName          = "hk.zephyr.terminal"
	androidEndpointManifestName = "android-endpoint-update.json"
	androidEndpointPackageName  = "hk.zephyr.connect"
)

var androidVersionRE = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+){1,2}$`)
var androidSHA256RE = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)

// androidFeed is one Android product line the server can offer: the sidecar
// manifest it reads, the package its APKs carry, and the artifact prefixes its
// releases publish under. The terminal app and the stream endpoint are separate
// packages, so an offer that crossed them would either be refused by the
// client's own package check or install a foreign app over a legitimate one.
type androidFeed struct {
	manifestName string
	packageName  string
	apkPrefixes  []string
	downloadPath string
	apkNameRE    *regexp.Regexp
}

func newAndroidFeed(manifestName, packageName, downloadPath string, prefixes ...string) androidFeed {
	parts := make([]string, len(prefixes))
	for i, p := range prefixes {
		parts[i] = regexp.QuoteMeta(p)
	}
	return androidFeed{
		manifestName: manifestName,
		packageName:  packageName,
		apkPrefixes:  prefixes,
		downloadPath: downloadPath,
		apkNameRE:    regexp.MustCompile("^(" + strings.Join(parts, "|") + `)-[0-9]+(?:\.[0-9]+){1,2}\.apk$`),
	}
}

var (
	// Zephyr Connect is what the Android terminal app is called from 1.16, but the
	// old file name stays legal: releases before it publish under it and the APKs
	// already installed out there still describe those assets. A validator that
	// rejects its own history turns every OTA check into "invalid metadata".
	androidTerminalFeed = newAndroidFeed(
		androidUpdateManifestName, androidPackageName,
		"/api/v1/android/update/apk/",
		"Zephyr-Connect", "Zephyr-HiFi-Kit-terminal",
	)
	// The endpoint app ships under its own product name because a release carries
	// both APKs in one directory; reusing Zephyr-Connect-<v>.apk would collide.
	androidEndpointFeed = newAndroidFeed(
		androidEndpointManifestName, androidEndpointPackageName,
		"/api/v1/android/endpoint/update/apk/",
		"Zephyr-Connect-Endpoint",
	)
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

func (a *API) androidUpdateFor(feed androidFeed) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		m, err := a.loadAndroidUpdate(feed)
		if err != nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "android_update_unavailable", "安卓升级暂不可用")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, androidUpdateResponse{
			androidUpdateManifest: m,
			DownloadURL:           feed.downloadPath + url.PathEscape(m.APKName),
		})
	}
}

func (a *API) downloadAndroidUpdateFor(feed androidFeed) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		m, err := a.loadAndroidUpdate(feed)
		if err != nil || r.PathValue("name") != m.APKName {
			writeErrorCode(w, http.StatusNotFound, "android_update_not_found", "安卓升级包不存在")
			return
		}
		apkPath, err := a.androidAPKPath(feed, m)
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
}

func (a *API) loadAndroidUpdate(feed androidFeed) (androidUpdateManifest, error) {
	var m androidUpdateManifest
	f, err := os.Open(filepath.Join(a.cfg.DistDir, feed.manifestName))
	if err != nil {
		return m, err
	}
	defer f.Close()
	if err := json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&m); err != nil {
		return m, err
	}
	if err := validateAndroidUpdateManifestFor(feed, m); err != nil {
		return m, err
	}
	if _, err := a.androidAPKPath(feed, m); err != nil {
		return m, err
	}
	return m, nil
}

func (a *API) androidAPKPath(feed androidFeed, m androidUpdateManifest) (string, error) {
	if m.APKName == "" || filepath.Base(m.APKName) != m.APKName || !feed.apkNameRE.MatchString(m.APKName) {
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

// validateAndroidUpdateManifest keeps the terminal feed callable under its
// original name; the release sidecar for it predates the feed split.
func validateAndroidUpdateManifest(m androidUpdateManifest) error {
	return validateAndroidUpdateManifestFor(androidTerminalFeed, m)
}

func validateAndroidUpdateManifestFor(feed androidFeed, m androidUpdateManifest) error {
	if m.PackageName != feed.packageName || !androidVersionRE.MatchString(m.VersionName) {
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
	named := false
	for _, prefix := range feed.apkPrefixes {
		if m.APKName == prefix+"-"+m.VersionName+".apk" {
			named = true
			break
		}
	}
	if !named || !feed.apkNameRE.MatchString(m.APKName) {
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
