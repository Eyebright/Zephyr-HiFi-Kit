// Package enrollment serves the agent's temporary, TLS-only LAN claim endpoint.
package enrollment

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"hifihub/agent/internal/atomicfile"
	"hifihub/zat"
)

const KeyFile = "enrollment-key.pem"

type Identity struct {
	TLS         *tls.Config
	Fingerprint string
	MachineID   string
}

// LoadIdentity retains a P-256 key across restarts, not a reusable certificate.
// Invalid existing keys fail closed: replacing one silently changes LAN identity.
func LoadIdentity(dataDir, machineID string) (Identity, error) {
	var out Identity
	if dataDir == "" {
		return out, errors.New("empty enrollment data directory")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return out, err
	}
	path := filepath.Join(dataDir, KeyFile)
	var key *ecdsa.PrivateKey
	info, err := os.Lstat(path)
	switch {
	case os.IsNotExist(err):
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return out, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return out, err
		}
		if err := atomicfile.Write(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err != nil {
			return out, err
		}
	case err != nil:
		return out, err
	default:
		if !info.Mode().IsRegular() || info.Size() > 4096 {
			return out, errors.New("invalid enrollment key file")
		}
		if err := os.Chmod(path, 0o600); err != nil {
			return out, err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return out, err
		}
		block, rest := pem.Decode(raw)
		if block == nil || block.Type != "PRIVATE KEY" || len(rest) != 0 {
			return out, errors.New("invalid enrollment key encoding")
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return out, errors.New("invalid enrollment private key")
		}
		key, _ = parsed.(*ecdsa.PrivateKey)
		if key == nil || key.Curve != elliptic.P256() {
			return out, errors.New("enrollment key must be ECDSA P-256")
		}
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return out, err
	}
	serial.Add(serial, big.NewInt(1))
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "Zephyr agent enrollment"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"zephyr-agent.local"}, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return out, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return out, err
	}
	out.Fingerprint = zat.SPKIPin(cert.RawSubjectPublicKeyInfo)
	out.MachineID = machineID
	if out.MachineID == "" {
		sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
		out.MachineID = "key-" + hex.EncodeToString(sum[:])
	}
	out.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}},
	}
	return out, nil
}
