package secure

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"hifihub/zat"
)

func TestLoadOrGenerateFirstBoot(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	lan := net.ParseIP("192.168.0.44")
	cert, err := LoadOrGenerate(dir, nil, []net.IP{lan}, now)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if cert.Source != "generated" || !cert.SelfSigned {
		t.Fatalf("want self-signed generated leaf, got %+v", cert)
	}
	if !regexp.MustCompile(`^[0-9A-F]{2}(:[0-9A-F]{2}){31}$`).MatchString(cert.Fingerprint) {
		t.Fatalf("fingerprint format: %q", cert.Fingerprint)
	}
	leaf := cert.TLS.Leaf
	for _, want := range []string{"localhost"} {
		found := false
		for _, n := range leaf.DNSNames {
			found = found || n == want
		}
		if !found {
			t.Fatalf("DNS SAN %q missing: %v", want, leaf.DNSNames)
		}
	}
	for _, want := range []string{"127.0.0.1", "::1", "192.168.0.44"} {
		found := false
		for _, ip := range leaf.IPAddresses {
			found = found || ip.String() == want
		}
		if !found {
			t.Fatalf("IP SAN %q missing: %v", want, leaf.IPAddresses)
		}
	}
	if !cert.NotAfter.After(now.Add(300 * 24 * time.Hour)) {
		t.Fatalf("validity too short: %v", cert.NotAfter)
	}
	if cert.ExpiringSoon(now) {
		t.Fatal("fresh leaf must not report expiring soon")
	}
	for _, name := range []string{certFileName, keyFileName} {
		if _, err := os.Stat(filepath.Join(dir, "tls", name)); err != nil {
			t.Fatalf("%s not written: %v", name, err)
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, "tls", keyFileName))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("key mode = %v, want 0600", info.Mode().Perm())
		}
		dirInfo, err := os.Stat(filepath.Join(dir, "tls"))
		if err != nil {
			t.Fatal(err)
		}
		if dirInfo.Mode().Perm() != 0700 {
			t.Fatalf("tls dir mode = %v, want 0700", dirInfo.Mode().Perm())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "tls", certFileName+".new")); !os.IsNotExist(err) {
		t.Fatal("temp file left behind")
	}
}

func TestLoadOrGenerateReusesUntilSANChanges(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	lan := net.ParseIP("192.168.0.44")
	first, err := LoadOrGenerate(dir, nil, []net.IP{lan}, now)
	if err != nil {
		t.Fatal(err)
	}
	again, err := LoadOrGenerate(dir, nil, []net.IP{lan}, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if again.Fingerprint != first.Fingerprint {
		t.Fatal("stable address set must reuse the cached leaf")
	}
	// A new address the user might type has to be reissued, not warned about.
	shifted, err := LoadOrGenerate(dir, nil, []net.IP{net.ParseIP("192.168.0.90")}, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if shifted.Fingerprint == first.Fingerprint {
		t.Fatal("address change must reissue the leaf")
	}
	found := false
	for _, ip := range shifted.TLS.Leaf.IPAddresses {
		found = found || ip.String() == "192.168.0.90"
	}
	if !found {
		t.Fatalf("new address missing from SAN: %v", shifted.SANs())
	}
	// A ZAT terminal pins the public key, so a reissue for a new address must not
	// change it: the fingerprint moves, the pin does not.
	if shifted.SPKI() != first.SPKI() {
		t.Fatalf("pin changed on reissue: %s then %s", first.SPKI(), shifted.SPKI())
	}
	if shifted.SPKI() == "" || shifted.Fingerprint == shifted.SPKI() {
		t.Fatal("pin is missing or is the certificate fingerprint")
	}
}

// Growing the SAN set with a DNS name — the ".local" alias an mDNS advertisement
// adds after an upgrade — reissues the leaf, and the reissue must ride the stored
// key: a fleet of pinned terminals tolerates a name change but not a key change.
func TestLoadOrGenerateDNSNameGrowthKeepsPin(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	first, err := LoadOrGenerate(dir, []string{"hifi-pi"}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	grown, err := LoadOrGenerate(dir, []string{"hifi-pi", "hifi-pi.local"}, nil, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if grown.Fingerprint == first.Fingerprint {
		t.Fatal("a new DNS name must reissue the leaf, not reuse the narrower one")
	}
	if grown.SPKI() != first.SPKI() {
		t.Fatalf("SAN growth changed the pinned key: %s then %s", first.SPKI(), grown.SPKI())
	}
	own := map[string]bool{}
	for _, n := range grown.TLS.Leaf.DNSNames {
		own[n] = true
	}
	for _, want := range []string{"localhost", "hifi-pi", "hifi-pi.local"} {
		if !own[want] {
			t.Fatalf("reissued leaf lost %q: %v", want, grown.SANs())
		}
	}
}

func TestLoadOrGenerateRefreshesNearExpiry(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	first, err := LoadOrGenerate(dir, nil, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	later, err := LoadOrGenerate(dir, nil, nil, now.Add(380*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if later.Fingerprint == first.Fingerprint {
		t.Fatal("leaf inside the refresh window must be replaced")
	}
	if later.SPKI() != first.SPKI() {
		t.Fatalf("expiry refresh changed the pinned key: %s then %s", first.SPKI(), later.SPKI())
	}
	if later.ExpiringSoon(now.Add(380 * 24 * time.Hour)) {
		t.Fatal("replacement must carry a full validity period")
	}
}

// TestSpkiPinForm locks the representation an operator copies into a terminal: the
// algorithm prefix plus 32 bytes of base64, which zat.CanonicalPin accepts back
// with or without the prefix.
func TestSpkiPinForm(t *testing.T) {
	cert, err := LoadOrGenerate(t.TempDir(), nil, nil, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	pin := cert.SPKI()
	if !strings.HasPrefix(pin, "sha256/") {
		t.Fatalf("pin missing algorithm prefix: %q", pin)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(pin, "sha256/"))
	if err != nil || len(raw) != sha256.Size {
		t.Fatalf("pin digest is not %d base64 bytes: %q err=%v", sha256.Size, pin, err)
	}
	if got := zat.CanonicalPin(strings.TrimPrefix(pin, "sha256/")); got != pin {
		t.Fatalf("bare digest did not normalise to the pin: %q", got)
	}
	if got := zat.CanonicalPin("  " + pin + " "); got != pin {
		t.Fatalf("padded pin changed: %q", got)
	}
}

func TestLoadRejectsGroupReadableKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits only")
	}
	dir := t.TempDir()
	now := time.Now().UTC()
	first, err := LoadOrGenerate(dir, nil, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "tls", keyFileName), 0644); err != nil {
		t.Fatal(err)
	}
	second, err := LoadOrGenerate(dir, nil, nil, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("loose permissions must fall back to a fresh leaf, not fail: %v", err)
	}
	if second.Fingerprint == first.Fingerprint {
		t.Fatal("group readable key must not be reused")
	}
	info, err := os.Stat(filepath.Join(dir, "tls", keyFileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("replacement key mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestCertificateServerAuthUsable(t *testing.T) {
	dir := t.TempDir()
	cert, err := LoadOrGenerate(dir, nil, nil, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(cert.TLS.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Fatalf("ext key usage = %v, want server auth", leaf.ExtKeyUsage)
	}
	if leaf.SignatureAlgorithm == x509.UnknownSignatureAlgorithm || !strings.Contains(leaf.SignatureAlgorithm.String(), "ECDSA") {
		t.Fatalf("signature algorithm = %v, want ECDSA", leaf.SignatureAlgorithm)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "localhost", CurrentTime: time.Now().UTC()}); err != nil {
		t.Fatalf("leaf must verify against itself for localhost: %v", err)
	}
}

func TestLoadOrGenerateNeedsDataDir(t *testing.T) {
	if _, err := LoadOrGenerate("", nil, nil, time.Now()); err == nil {
		t.Fatal("empty data dir must fail")
	}
}

func TestLoadUserCertificateRejectsMissingPair(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadUserCertificate(filepath.Join(dir, "nope.pem"), filepath.Join(dir, "nope.key")); err == nil {
		t.Fatal("missing operator pair must error so the caller falls back")
	}
}

func TestHostAddressesIgnoresNamesAndPorts(t *testing.T) {
	got := HostAddresses([]string{"192.168.0.16:8080", "nas.local", "", "10.0.0.5"})
	if len(got) != 2 || got[0].String() != "192.168.0.16" || got[1].String() != "10.0.0.5" {
		t.Fatalf("HostAddresses = %v", got)
	}
}
