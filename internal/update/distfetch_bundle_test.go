package update

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The signed channel pins the audio tar.gz line to the published terminal
// bundle, because the release carries no standalone inner agent archive. An
// older build staged those bundle bytes under the inner package name, so the
// terminal downloaded "successfully" and then found no hifihub-agent inside.
// ensureDistPackage must unwrap the bundle and self-heal poisoned entries.
func TestEnsureDistPackageUnwrapsPinnedBundle(t *testing.T) {
	inner := tarGz(t, []tarEntry{
		{name: "hifihub-agent", flag: tar.TypeReg, content: []byte("AGENT-BINARY")},
		{name: "hifihub-agent.service", flag: tar.TypeReg, content: []byte("[Unit]\n")},
	})
	innerSum := sha256Hex(inner)
	installSh := []byte("#!/bin/sh\n")
	bundleSums := []byte(innerSum + "  hifihub-agent_1.13_linux_amd64_audio.tar.gz\n" +
		sha256Hex(installSh) + "  agent-install.sh\n")
	root := "Zephyr-HiFi-Kit-terminal-1.13-audio-amd64"
	bundle := tarGz(t, []tarEntry{
		{name: root + "/", flag: tar.TypeDir},
		{name: root + "/agent/", flag: tar.TypeDir},
		{name: root + "/agent/hifihub-agent_1.13_linux_amd64_audio.tar.gz", flag: tar.TypeReg, content: inner},
		{name: root + "/agent/agent-install.sh", flag: tar.TypeReg, content: installSh},
		{name: root + "/agent/SHA256SUMS", flag: tar.TypeReg, content: bundleSums},
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/"+root+".tar.gz") {
			w.Write(bundle)
			return
		}
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	priv, trust := testKey(t, "test-2026a")
	man := publishedManifest(time.Now().Unix())
	man.Server.Recommended = "1.13"
	man.Server.MinSupported = "1.10.0"
	man.Server.Versions = append(man.Server.Versions, ServerRelease{Version: "1.13", MinFrom: "1.10.0", Artifacts: []ManifestArtifact{
		{OS: "linux", Arch: "amd64", Format: FormatTarGz, URL: srv.URL + "/Zephyr-HiFi-Kit-server-1.13.tar.gz", SHA256: hex64('a')},
	}})
	man.Terminals = []TerminalRelease{{
		Platform: "linux", Arch: "amd64", Flavor: FlavorAudio, Format: FormatTarGz,
		Version: "1.13", MinServer: "1.10.0",
		Name: root + ".tar.gz", URL: srv.URL + "/" + root + ".tar.gz",
		SHA256: sha256Hex(bundle), Size: int64(len(bundle)),
	}}
	payload, sig := signedManifest(t, man, priv, "test-2026a")
	ch := &manifestChannel{payload: payload, sig: sig}
	mux.Handle("/update/v1/stable.json", http.HandlerFunc(ch.handler))
	mux.Handle("/update/v1/stable.json.sig", http.HandlerFunc(ch.handler))

	dir := t.TempDir()
	dist := filepath.Join(dir, "dl")
	if err := os.MkdirAll(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	feed := NewManifestFeed(ManifestConfig{URL: srv.URL + "/update/v1/stable.json", Channel: "stable", Trust: trust})
	h := newHarness(t, feed, Options{Current: "1.12", DistDir: dist, StageDir: filepath.Join(dir, "stage"),
		ManifestURL: srv.URL + "/update/v1/stable.json"})
	if _, err := feed.Latest(context.Background()); err != nil {
		t.Fatal(err)
	}

	pkg := "hifihub-agent_1.13_linux_amd64_audio.tar.gz"
	got, err := h.sv.ensureDistPackage(context.Background(), "1.13", "amd64", FlavorAudio, FormatTarGz)
	if err != nil {
		t.Fatal(err)
	}
	if got != innerSum {
		t.Fatalf("staged sum=%s want inner %s", got, innerSum)
	}
	data, err := os.ReadFile(filepath.Join(dist, pkg))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(inner) {
		t.Fatal("dist carries the outer bundle again")
	}
	if !strings.Contains(string(mustRead(t, filepath.Join(dist, "SHA256SUMS"))), innerSum+"  "+pkg) {
		t.Fatal("SHA256SUMS does not register the inner digest")
	}

	// Poison the entry the way the old build did, then ask again: the bad file
	// must be replaced without any manual cleanup on the operator's side.
	if err := os.WriteFile(filepath.Join(dist, pkg), bundle, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := upsertDistSum(dist, pkg, sha256Hex(bundle)); err != nil {
		t.Fatal(err)
	}
	got, err = h.sv.ensureDistPackage(context.Background(), "1.13", "amd64", FlavorAudio, FormatTarGz)
	if err != nil {
		t.Fatal(err)
	}
	if got != innerSum {
		t.Fatalf("self-heal staged %s want %s", got, innerSum)
	}
	data, _ = os.ReadFile(filepath.Join(dist, pkg))
	if string(data) != string(inner) {
		t.Fatal("self-heal left the bundle in place")
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
