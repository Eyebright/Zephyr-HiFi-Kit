package signature

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewSignerDisabledOutsideEnforce(t *testing.T) {
	if NewSigner("dev", t.TempDir(), "") != nil {
		t.Fatal("dev mode must not create a signer")
	}
	if NewSigner("enforce", "", "") != nil {
		t.Fatal("signer without keyring or key must stay nil so NFR-S2 rejection survives")
	}
	if NewSigner("enforce", t.TempDir(), "") == nil {
		t.Fatal("enforce mode with a keyring must offer auto-signing")
	}
}

// gpgIn runs gpg against an isolated keyring so tests never touch the
// developer's own ~/.gnupg.
func gpgIn(t *testing.T, home string, args ...string) ([]byte, error) {
	t.Helper()
	cmd := exec.Command("gpg", args...)
	cmd.Env = append(os.Environ(), "GNUPGHOME="+gpgHome(home))
	return cmd.Output()
}

func secretKeyCount(t *testing.T, home string) int {
	t.Helper()
	out, err := gpgIn(t, home, "--batch", "--with-colons", "--list-secret-keys")
	if err != nil {
		t.Fatalf("list secret keys: %v", err)
	}
	keys := 0
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "sec:") {
			keys++
		}
	}
	return keys
}

func TestGPGSignerRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg not installed")
	}
	home := t.TempDir()
	artifact := filepath.Join(t.TempDir(), "demo.deb")
	if err := os.WriteFile(artifact, []byte("artifact bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewSigner("enforce", home, "")
	armor, err := s.Sign(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(armor, []byte("-----BEGIN PGP SIGNATURE-----")) {
		t.Fatalf("unexpected signature armor: %q", armor)
	}
	sigPath := artifact + ".asc"
	if err := os.WriteFile(sigPath, armor, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := New("enforce", home).Verify(artifact, sigPath); err != nil {
		t.Fatalf("generated signature did not verify: %v", err)
	}
	if _, err := s.Sign(artifact); err != nil {
		t.Fatal(err)
	}
	if n := secretKeyCount(t, home); n != 1 {
		t.Fatalf("instance key generated %d times, want 1", n)
	}
}

func TestGPGSignerHonoursConfiguredKey(t *testing.T) {
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg not installed")
	}
	home := t.TempDir()
	if _, err := gpgIn(t, home, "--batch", "--yes", "--pinentry-mode", "loopback", "--passphrase", "",
		"--quick-generate-key", "Operator Release Key <release@example.com>", "ed25519", "sign", "never"); err != nil {
		t.Skipf("cannot generate a test key: %v", err)
	}
	out, err := gpgIn(t, home, "--batch", "--with-colons", "--list-secret-keys")
	if err != nil {
		t.Fatal(err)
	}
	fpr := ""
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(line, ":")
		if f[0] == "fpr" && len(f) > 9 {
			fpr = f[9]
			break
		}
	}
	if fpr == "" {
		t.Fatal("no fingerprint for generated key")
	}
	artifact := filepath.Join(t.TempDir(), "demo.deb")
	if err := os.WriteFile(artifact, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	armor, err := NewSigner("enforce", home, fpr).Sign(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(armor, []byte("-----BEGIN PGP SIGNATURE-----")) {
		t.Fatalf("missing armor: %q", armor)
	}
	if n := secretKeyCount(t, home); n != 1 {
		t.Fatalf("configured key must not trigger keygen, found %d secret keys", n)
	}
	// A configured key missing from the ring must fail loudly instead of falling
	// back to an instance key the operator never chose.
	if _, err := NewSigner("enforce", home, "0000000000000000").Sign(artifact); err == nil {
		t.Fatal("expected unknown signing key rejection")
	}
}
