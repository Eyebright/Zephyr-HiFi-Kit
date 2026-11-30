// Package signature verifies artifact signatures (NFR-S2 / FR-3.11.8).
// Production uses GPG detached signatures; a dev mode exists only for bring-up.
package signature

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Verifier checks a detached signature against an artifact.
type Verifier interface {
	// Verify returns nil when the signature is valid for the artifact.
	Verify(artifactPath, sigPath string) error
	// Mode reports the active verification mode.
	Mode() string
}

// New builds a Verifier for the given mode ("enforce" or "dev").
func New(mode, gpgHome string) Verifier {
	if mode == "dev" {
		return devVerifier{}
	}
	return gpgVerifier{home: gpgHome}
}

type gpgVerifier struct{ home string }

func (g gpgVerifier) Mode() string { return "enforce" }

func (g gpgVerifier) Verify(artifactPath, sigPath string) error {
	if _, err := os.Stat(sigPath); err != nil {
		return fmt.Errorf("signature file missing: %w", err)
	}
	args := []string{"--batch", "--verify", sigPath, artifactPath}
	cmd := exec.Command("gpg", args...)
	if g.home != "" {
		cmd.Env = append(os.Environ(), "GNUPGHOME="+gpgHome(g.home))
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("gpg verify failed: %v: %s", err, string(out))
	}
	return nil
}

// gpgHome renders a keyring location the way gpg expects to receive it in
// GNUPGHOME. The gpg shipped with Git for Windows is an MSYS program: it converts
// path arguments but not environment variables, so a Windows location (C:\keys)
// reaches gpg as a relative path and the keyring looks empty as if no key were
// installed. Locations already in POSIX form, and every path on Linux, pass
// through unchanged.
func gpgHome(home string) string {
	if runtime.GOOS != "windows" || len(home) < 3 || home[1] != ':' {
		return home
	}
	drive := home[0]
	if !((drive >= 'A' && drive <= 'Z') || (drive >= 'a' && drive <= 'z')) {
		return home
	}
	tail := filepath.ToSlash(home[2:])
	if !strings.HasPrefix(tail, "/") {
		tail = "/" + tail
	}
	return "/" + strings.ToLower(string(drive)) + tail
}

type devVerifier struct{}

func (devVerifier) Mode() string { return "dev" }

func (devVerifier) Verify(_, _ string) error { return nil }
