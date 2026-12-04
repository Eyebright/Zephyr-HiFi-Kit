package enrollment

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"hifihub/zat"
	wire "hifihub/zat/enrollment"
)

func readKey(t *testing.T, dir string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, KeyFile))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func writeKey(t *testing.T, dir string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, KeyFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadIdentityKeepsOneLANIdentity(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadIdentity(dir, "1f2e3d4c5f607182")
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadIdentity(dir, "1f2e3d4c5f607182")
	if err != nil {
		t.Fatal(err)
	}
	if second.Fingerprint != first.Fingerprint || second.MachineID != "1f2e3d4c5f607182" {
		t.Fatalf("restart changed the advertised identity: %+v vs %+v", second, first)
	}
	if !strings.HasPrefix(first.Fingerprint, "sha256/") {
		t.Fatalf("fingerprint = %q", first.Fingerprint)
	}
	if len(first.TLS.Certificates) != 1 || first.TLS.MinVersion != tls.VersionTLS12 {
		t.Fatalf("tls config = %d min %v", len(first.TLS.Certificates), first.TLS.MinVersion)
	}
	leaf := first.TLS.Certificates[0].Leaf
	if leaf == nil {
		t.Fatal("no parsed leaf")
	}
	if zat.SPKIPin(leaf.RawSubjectPublicKeyInfo) != first.Fingerprint {
		t.Fatal("fingerprint does not pin the served leaf")
	}
	if leaf.Subject.CommonName != "Zephyr agent enrollment" || leaf.SerialNumber.Sign() <= 0 {
		t.Fatalf("leaf subject %q serial %v", leaf.Subject.CommonName, leaf.SerialNumber)
	}
	if now := time.Now(); now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
		t.Fatalf("leaf validity %v..%v", leaf.NotBefore, leaf.NotAfter)
	}
	meta := wire.Metadata{Protocol: wire.Protocol, MachineID: first.MachineID, Arch: "arm64",
		Version: "0.89", Fingerprint: first.Fingerprint, Port: 44321}
	if err := meta.Validate(); err != nil {
		t.Fatalf("advertised metadata: %v", err)
	}
	if restored, err := wire.ParseTXT(meta.TXT()); err != nil || restored != meta {
		t.Fatalf("TXT round trip = %+v (%v)", restored, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Lstat(filepath.Join(dir, KeyFile))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("key mode = %v", info.Mode().Perm())
		}
	}
}

func TestLoadIdentityDerivesMissingHostIdentity(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadIdentity(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(first.MachineID, "key-") || len(first.MachineID) != len("key-")+64 {
		t.Fatalf("derived machine id = %q", first.MachineID)
	}
	meta := wire.Metadata{Protocol: wire.Protocol, MachineID: first.MachineID, Arch: "arm64",
		Version: "0.89", Fingerprint: first.Fingerprint, Port: 44321}
	if restored, err := wire.ParseTXT(meta.TXT()); err != nil || restored != meta {
		t.Fatalf("derived id is not TXT-safe: %v", err)
	}
	second, err := LoadIdentity(dir, "")
	if err != nil || second.MachineID != first.MachineID {
		t.Fatalf("derived id unstable: %q vs %q (%v)", second.MachineID, first.MachineID, err)
	}
	// A host that later reports a machine-id keeps its key and fingerprint.
	if again, err := LoadIdentity(dir, "1f2e3d4c5f607182"); err != nil || again.Fingerprint != first.Fingerprint {
		t.Fatalf("adopting host identity changed the key: %v", err)
	}
}

func TestLoadIdentityFailsClosedOnDamagedKey(t *testing.T) {
	valid := func() []byte {
		dir := t.TempDir()
		if _, err := LoadIdentity(dir, "m"); err != nil {
			t.Fatal(err)
		}
		return readKey(t, dir)
	}
	for _, tc := range []struct {
		name  string
		bytes func() []byte
	}{
		{"empty", func() []byte { return nil }},
		{"not pem", func() []byte { return []byte(strings.Repeat("k", 200)) }},
		{"wrong pem type", func() []byte {
			return []byte("-----BEGIN CERTIFICATE-----\n" + strings.Repeat("Q", 64) + "\n-----END CERTIFICATE-----\n")
		}},
		{"duplicated pem", valid},
		{"trailing bytes", func() []byte { return append(bytes.Clone(valid()), 'x') }},
	} {
		dir := t.TempDir()
		raw := tc.bytes()
		if tc.name == "duplicated pem" {
			raw = append(bytes.Clone(raw), raw...)
		}
		writeKey(t, dir, raw)
		if _, err := LoadIdentity(dir, "m"); err == nil {
			t.Fatalf("%s: damaged key accepted", tc.name)
		}
		if after := readKey(t, dir); !bytes.Equal(after, raw) {
			t.Fatalf("%s: a refused key was replaced", tc.name)
		}
	}
}

func TestLoadIdentityRefusesForeignKeyMaterial(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	rsaPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	dir := t.TempDir()
	writeKey(t, dir, rsaPEM)
	if _, err := LoadIdentity(dir, "m"); err == nil {
		t.Fatal("rsa key accepted")
	}
	var ec *ecdsa.PrivateKey
	ec, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err = x509.MarshalPKCS8PrivateKey(ec)
	if err != nil {
		t.Fatal(err)
	}
	writeKey(t, dir, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if _, err := LoadIdentity(dir, "m"); err == nil {
		t.Fatal("non P-256 curve accepted")
	}
	writeKey(t, dir, bytes.Repeat(rsaPEM, 40))
	if _, err := LoadIdentity(dir, "m"); err == nil {
		t.Fatal("oversized key file accepted")
	}
	if raw := readKey(t, dir); len(raw) != 40*len(rsaPEM) {
		t.Fatal("oversized key file was rewritten")
	}
}

func TestLoadIdentityDataDirHandling(t *testing.T) {
	if _, err := LoadIdentity("", "m"); err == nil {
		t.Fatal("empty data dir accepted")
	}
	nested := filepath.Join(t.TempDir(), "absent", "child")
	id, err := LoadIdentity(nested, "m")
	if err != nil {
		t.Fatalf("nested data dir: %v", err)
	}
	if id.Fingerprint == "" {
		t.Fatal("no identity in a fresh directory")
	}
	ro := filepath.Join(t.TempDir(), "readonly")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if _, err := LoadIdentity(filepath.Join(ro, "missing"), "m"); err == nil {
			t.Fatal("unwritable data dir accepted")
		}
	}
}
