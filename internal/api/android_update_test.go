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
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	var metadata androidUpdateResponse
	if err := json.NewDecoder(resp.Body).Decode(&metadata); err != nil {
		t.Fatal(err)
	}
	if metadata.PackageName != androidEndpointPackageName || metadata.VersionName != "1.20" || metadata.VersionCode != 1_020_000 {
		t.Fatalf("unexpected endpoint metadata: %+v", metadata)
	}
	if strings.Contains(metadata.DownloadURL, "://") || !strings.HasPrefix(metadata.DownloadURL, "/api/v1/android/endpoint/update/apk/") {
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
		t.Fatalf("endpoint download = %d %q", resp.StatusCode, body)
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

// The retired terminal channel must be gone, not merely empty: a stale
// android-update.json in dist can no longer resurrect offers for the old
// hk.zephyr.terminal package.
func TestAndroidTerminalChannelRetired(t *testing.T) {
	base, root, dir := setupFull(t, "dev")
	writeAndroidFeedFixture(t, filepath.Join(dir, "dist"), androidEndpointFeed, endpointFixture())
	for _, url := range []string{
		base + "/android/update",
		base + "/android/update/apk",
		root + "/api/v1/android/update",
		root + "/api/v1/android/update/apk/Zephyr-Connect-Endpoint-1.20.apk",
	} {
		resp, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", url, resp.StatusCode)
		}
	}
}

func TestAndroidEndpointUpdateUnavailableAndRejected(t *testing.T) {
	base, root, dir := setupFull(t, "dev")
	dist := filepath.Join(dir, "dist")
	if resp, err := http.Get(base + "/android/endpoint/update"); err != nil {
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
		// The pre-1000-wide arithmetic (1.20 -> 1200) must stay rejected: it is the drift that
		// left every shipped android-update.json below the installed APK's versionCode.
		{"legacy 100-wide code", func(m *androidUpdateManifest) { m.VersionCode = 1200 }},
		{"part beyond slot", func(m *androidUpdateManifest) {
			m.VersionName = "1.1000"
			m.VersionCode = 1_000_000
			m.APKName = "Zephyr-Connect-Endpoint-1.1000.apk"
		}},
		{"apk name", func(m *androidUpdateManifest) { m.APKName = "other.apk" }},
		{"digest", func(m *androidUpdateManifest) { m.SHA256 = "bad" }},
		{"certificate", func(m *androidUpdateManifest) { m.SigningCertSHA256 = "" }},
		{"abi", func(m *androidUpdateManifest) { m.ABIs = []string{"x86"} }},
		{"size", func(m *androidUpdateManifest) { m.Size++ }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := endpointFixture()
			tc.mutate(&m)
			writeAndroidFeedFixture(t, dist, androidEndpointFeed, m)
			resp, err := http.Get(base + "/android/endpoint/update")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("status = %d", resp.StatusCode)
			}
		})
	}

	m := endpointFixture()
	writeAndroidFeedFixture(t, dist, androidEndpointFeed, m)
	for _, name := range []string{"other.apk", "..%2fother.apk", "Zephyr-Connect-Endpoint-9.9.9.apk"} {
		resp, err := http.Get(root + "/api/v1/android/endpoint/update/apk/" + name)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d", name, resp.StatusCode)
		}
	}
}

// The endpoint package is distinct from the retired terminal app, so its feed must
// refuse terminal artifacts by name or package: a client that installed whatever a
// shared route offered would be signing up for a foreign package.
func TestValidateAndroidEndpointManifest(t *testing.T) {
	if err := validateAndroidUpdateManifestFor(androidEndpointFeed, endpointFixture()); err != nil {
		t.Fatalf("endpoint manifest rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*androidUpdateManifest)
	}{
		{"terminal package", func(m *androidUpdateManifest) { m.PackageName = "hk.zephyr.terminal" }},
		{"terminal artifact name", func(m *androidUpdateManifest) { m.APKName = "Zephyr-Connect-1.20.apk" }},
		{"old terminal artifact name", func(m *androidUpdateManifest) { m.APKName = "Zephyr-HiFi-Kit-terminal-1.20.apk" }},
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
}
