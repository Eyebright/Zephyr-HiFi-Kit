package airplay

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The sidecar is downloaded when a release is built, so nothing at runtime would notice a pin that
// drifted away from the code: the build would stage a binary the server then refuses, or stage a
// binary nobody decided to trust. These tests are the check that no other layer performs.

// pinDir is the committed pin: the version, the upstream checksums, and the license documents that
// travel with the binary.
const pinDir = "../../packaging/cliairplay"

func readPin(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(pinDir, name))
	if err != nil {
		t.Fatalf("the release pin needs packaging/cliairplay/%s: %v", name, err)
	}
	return string(b)
}

// pinnedAssets returns the checksummed files the pin names.
func pinnedAssets(t *testing.T) map[string]string {
	t.Helper()
	const hexDigits = "0123456789abcdefABCDEF"
	out := map[string]string{}
	for _, line := range strings.Split(readPin(t, "SHA256SUMS"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || len(fields[0]) != 64 || strings.Trim(fields[0], hexDigits) != "" {
			t.Fatalf("malformed line in the checksum pin: %q", line)
		}
		if !strings.HasPrefix(fields[1], BinaryName+"-linux-") {
			t.Fatalf("the pin names an asset this product does not ship: %q", fields[1])
		}
		out[fields[1]] = fields[0]
	}
	// Both Linux architectures are staged by one script into one bundle, so a pin that names only one
	// of them is a release that fails on the other machine at install time.
	for _, name := range []string{BinaryName + "-linux-x86_64", BinaryName + "-linux-aarch64"} {
		if _, ok := out[name]; !ok {
			t.Fatalf("the pin has no checksum for %s", name)
		}
	}
	return out
}

func TestPinnedSidecarVersionIsTheMinimum(t *testing.T) {
	version := strings.TrimSpace(readPin(t, "VERSION"))
	if version != MinVersion {
		t.Fatalf("the release pins cliairplay %s, but the server requires at least %s", version, MinVersion)
	}
	// A release that moves this constant without moving the pin ships a binary its own runtime check
	// rejects, so the pairing flow and every play request would answer "sidecar too old".
	if got := pinnedAssets(t); len(got) != 2 {
		t.Fatalf("pin names %d assets, want the two Linux sidecars", len(got))
	}
}

// TestPinnedSidecarCarriesItsLicense covers the distribution duty for a GPL binary that ships inside
// our release: the upstream license text and the upstream component inventory have to be in the pin
// directory, because that is what the installer and the image copy into the product.
func TestPinnedSidecarCarriesItsLicense(t *testing.T) {
	license := readPin(t, "LICENSE")
	if !strings.Contains(license, "GNU GENERAL PUBLIC LICENSE") {
		t.Fatal("packaging/cliairplay/LICENSE is not the upstream GPL text")
	}
	notices := readPin(t, "THIRD_PARTY_NOTICES.md")
	if !strings.Contains(notices, "cliairplay") || len(notices) < 2000 {
		t.Fatalf("the vendored upstream notices look truncated: %d bytes", len(notices))
	}
}

// TestDockerfilePinsTheSameSidecar is the one that keeps the two build paths honest: the tarball and
// the container image cannot ship different sidecars for one release.
func TestDockerfilePinsTheSameSidecar(t *testing.T) {
	path := filepath.Join(pinDir, "..", "docker", "Dockerfile")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	text := string(b)
	if version := strings.TrimSpace(readPin(t, "VERSION")); !strings.Contains(text, "ARG CLIAIRPLAY_VERSION="+version) {
		t.Fatalf("the container image does not pin cliairplay %s", version)
	}
	arg := map[string]string{"cliairplay-linux-x86_64": "CLIAIRPLAY_SHA256_X86_64", "cliairplay-linux-aarch64": "CLIAIRPLAY_SHA256_AARCH64"}
	for name, sum := range pinnedAssets(t) {
		if !strings.Contains(text, "ARG "+arg[name]+"="+sum) {
			t.Fatalf("the container image pins a different %s than the release does", name)
		}
	}
}
