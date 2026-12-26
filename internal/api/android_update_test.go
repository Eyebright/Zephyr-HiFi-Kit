package api

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAndroidUpdateFixture(t *testing.T, dir string, mutate func(*androidUpdateManifest)) {
	t.Helper()
	m := androidUpdateManifest{
		PackageName:       androidPackageName,
		VersionName:       "0.85.2",
		VersionCode:       85002,
		APKName:           "Zephyr-HiFi-Kit-terminal-0.85.2.apk",
		Size:              4,
		SHA256:            strings.Repeat("a", 64),
		SigningCertSHA256: strings.Repeat("b", 64),
		ABIs:              []string{"arm64-v8a", "armeabi-v7a"},
		ReleaseNotes:      "自动升级",
	}
	if mutate != nil {
		mutate(&m)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, androidUpdateManifestName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, m.APKName), []byte("apk!"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAndroidUpdateMetadataAndDownload(t *testing.T) {
	base, root, dir := setupFull(t, "dev")
	writeAndroidUpdateFixture(t, filepath.Join(dir, "dist"), nil)

	resp, err := http.Get(base + "/android/update")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("metadata status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	var metadata androidUpdateResponse
	if err := json.NewDecoder(resp.Body).Decode(&metadata); err != nil {
		t.Fatal(err)
	}
	if metadata.VersionName != "0.85.2" || metadata.VersionCode != 85002 || metadata.DownloadURL == "" {
		t.Fatalf("unexpected metadata: %+v", metadata)
	}
	if strings.Contains(metadata.DownloadURL, "://") || !strings.HasPrefix(metadata.DownloadURL, "/api/v1/android/update/apk/") {
		t.Fatalf("unsafe download url %q", metadata.DownloadURL)
	}

	resp, err = http.Get(root + metadata.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || string(body) != "apk!" {
		t.Fatalf("download = %d %q", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/vnd.android.package-archive" {
		t.Fatalf("Content-Type = %q", got)
	}

	req, _ := http.NewRequest(http.MethodGet, root+metadata.DownloadURL, nil)
	req.Header.Set("Range", "bytes=0-1")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusPartialContent || string(body) != "ap" {
		t.Fatalf("range download = %d %q", resp.StatusCode, body)
	}
}

// setAndroidVersion rewrites the three manifest fields a version change moves together,
// so a case can pin one rule instead of re-stating the naming scheme every time.
func setAndroidVersion(name string, code int64) func(*androidUpdateManifest) {
	return func(m *androidUpdateManifest) {
		m.VersionName = name
		m.VersionCode = code
		m.APKName = "Zephyr-HiFi-Kit-terminal-" + name + ".apk"
	}
}

func TestAndroidUpdateUnavailableAndRejected(t *testing.T) {
	base, root, dir := setupFull(t, "dev")
	dist := filepath.Join(dir, "dist")
	if resp, err := http.Get(base + "/android/update"); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("missing manifest status = %d", resp.StatusCode)
		}
	}

	cases := []struct {
		name   string
		mutate func(*androidUpdateManifest)
	}{
		{"version code", func(m *androidUpdateManifest) { m.VersionCode++ }},
		// The pre-1000-wide arithmetic (0.85.2 -> 8502) must stay rejected: it is the drift that
		// left every shipped android-update.json below the installed APK's versionCode.
		{"legacy 100-wide code", func(m *androidUpdateManifest) { m.VersionCode = 8502 }},
		{"part beyond slot", setAndroidVersion("0.1000.2", 1_000_002)},
		{"slot-width code", setAndroidVersion("1.2.3", 123)},
		{"apk name", func(m *androidUpdateManifest) { m.APKName = "other.apk" }},
		{"digest", func(m *androidUpdateManifest) { m.SHA256 = "bad" }},
		{"certificate", func(m *androidUpdateManifest) { m.SigningCertSHA256 = "" }},
		{"abi", func(m *androidUpdateManifest) { m.ABIs = []string{"x86"} }},
		{"size", func(m *androidUpdateManifest) { m.Size++ }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeAndroidUpdateFixture(t, dist, tc.mutate)
			resp, err := http.Get(base + "/android/update")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("status = %d", resp.StatusCode)
			}
		})
	}

	writeAndroidUpdateFixture(t, dist, nil)
	for _, name := range []string{"other.apk", "..%2fother.apk", "Zephyr-HiFi-Kit-terminal-9.9.9.apk"} {
		resp, err := http.Get(root + "/api/v1/android/update/apk/" + name)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d", name, resp.StatusCode)
		}
	}
}

func writeAndroidFeedFixture(t *testing.T, dir string, feed androidFeed, m androidUpdateManifest) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, feed.manifestName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, m.APKName), []byte("apk!"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func endpointFixture() androidUpdateManifest {
	return androidUpdateManifest{
		PackageName: androidEndpointPackageName, VersionName: "1.20", VersionCode: 1_020_000,
		APKName: "Zephyr-Connect-Endpoint-1.20.apk", Size: 4,
		SHA256: strings.Repeat("c", 64), SigningCertSHA256: strings.Repeat("d", 64),
		ABIs: []string{"arm64-v8a", "armeabi-v7a"}, ReleaseNotes: "队列面板",
	}
}

// The endpoint app is a different package from the terminal, so its feed must serve
// its own sidecar and refuse to answer from the terminal's — a client that installed
// whatever the shared route offered would be signing up for a foreign package.
func TestAndroidEndpointUpdateFeed(t *testing.T) {
	base, root, dir := setupFull(t, "dev")
	dist := filepath.Join(dir, "dist")
	writeAndroidFeedFixture(t, dist, androidEndpointFeed, endpointFixture())

	resp, err := http.Get(base + "/android/endpoint/update")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("endpoint metadata status = %d", resp.StatusCode)
	}
	var metadata androidUpdateResponse
	if err := json.NewDecoder(resp.Body).Decode(&metadata); err != nil {
		t.Fatal(err)
	}
	if metadata.PackageName != androidEndpointPackageName || metadata.VersionName != "1.20" || metadata.VersionCode != 1_020_000 {
		t.Fatalf("unexpected endpoint metadata: %+v", metadata)
	}
	if !strings.HasPrefix(metadata.DownloadURL, "/api/v1/android/endpoint/update/apk/") {
		t.Fatalf("endpoint download url %q", metadata.DownloadURL)
	}

	resp, err = http.Get(root + metadata.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || string(body) != "apk!" {
		t.Fatalf("endpoint download = %d %q", resp.StatusCode, body)
	}

	// Terminal feed: no android-update.json in dist, so it stays unavailable
	// rather than borrowing the endpoint offer.
	resp, err = http.Get(base + "/android/update")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("terminal feed status = %d, want 503 without its own manifest", resp.StatusCode)
	}

	// Each route only serves the artifact its own feed advertises.
	resp, err = http.Get(root + "/api/v1/android/update/apk/Zephyr-Connect-Endpoint-1.20.apk")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-feed download status = %d, want 404", resp.StatusCode)
	}
}

func TestValidateAndroidEndpointManifest(t *testing.T) {
	if err := validateAndroidUpdateManifestFor(androidEndpointFeed, endpointFixture()); err != nil {
		t.Fatalf("endpoint manifest rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*androidUpdateManifest)
	}{
		{"terminal package", func(m *androidUpdateManifest) { m.PackageName = androidPackageName }},
		{"terminal artifact name", func(m *androidUpdateManifest) { m.APKName = "Zephyr-Connect-1.20.apk" }},
		{"name version drift", func(m *androidUpdateManifest) { m.APKName = "Zephyr-Connect-Endpoint-1.21.apk" }},
		{"legacy 100-wide code", func(m *androidUpdateManifest) { m.VersionCode = 1200 }},
		{"missing abi", func(m *androidUpdateManifest) { m.ABIs = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := endpointFixture()
			tc.mutate(&m)
			if err := validateAndroidUpdateManifestFor(androidEndpointFeed, m); err == nil {
				t.Fatalf("%s accepted on the endpoint feed", tc.name)
			}
		})
	}
	// The terminal feed must refuse the endpoint manifest too, in both directions.
	if err := validateAndroidUpdateManifestFor(androidTerminalFeed, endpointFixture()); err == nil {
		t.Fatal("endpoint manifest accepted on the terminal feed")
	}
}

func TestValidateAndroidManifestAcceptsBothProductNames(t *testing.T) {
	base := androidUpdateManifest{
		PackageName: androidPackageName, VersionName: "1.16", VersionCode: 1_016_000,
		Size: 4, SHA256: strings.Repeat("a", 64), SigningCertSHA256: strings.Repeat("b", 64),
		ABIs: []string{"arm64-v8a", "armeabi-v7a"},
	}
	// 1.16 起的新产物名与改名前的旧产物名都必须通过：旧 APK 读的还是历史上那些
	// android-update.json，拒绝旧名等于把已经发出去的升级说明变成非法元数据。
	for _, name := range []string{"Zephyr-Connect-1.16.apk", "Zephyr-HiFi-Kit-terminal-1.16.apk"} {
		m := base
		m.APKName = name
		if err := validateAndroidUpdateManifest(m); err != nil {
			t.Fatalf("%s rejected: %v", name, err)
		}
	}
	for _, bad := range []string{"Zephyr-Connect-1.17.apk", "Zephyr-Connect-1.16.txt", "Connect-1.16.apk", "Zephyr-Connect-1.16.apk.apk"} {
		m := base
		m.APKName = bad
		if err := validateAndroidUpdateManifest(m); err == nil {
			t.Fatalf("%s accepted, but the name does not match the version or the product", bad)
		}
	}
}
