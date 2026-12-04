// Package secure owns the console's TLS material. The kit ships without a
// certificate authority, so the server bootstraps its own leaf certificate on
// first boot: that is what lets a browser on another machine reach the
// administrator context (HTTPS) without a local browser or an SSH tunnel.
package secure

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"time"

	"hifihub/zat"
)

const (
	certValidity              = 397 * 24 * time.Hour
	refreshWindow             = 30 * 24 * time.Hour
	tlsDirMode    fs.FileMode = 0700
	keyFileMode   fs.FileMode = 0600
	certFileMode  fs.FileMode = 0644
	keyFileName               = "console.key"
	certFileName              = "console.pem"
	commonName                = "Zephyr HiFi Kit"
)

// Certificate is the loaded leaf plus the facts an operator needs in order to
// verify it out of band: the fingerprint is what the CLI prints and what the
// user compares against the browser warning.
type Certificate struct {
	TLS         tls.Certificate
	Fingerprint string
	NotBefore   time.Time
	NotAfter    time.Time
	SelfSigned  bool
	Source      string // "provided" or "generated"
}

// SANs lists the names the certificate answers for, formatted for display.
func (c *Certificate) SANs() []string {
	names := append([]string(nil), c.TLS.Leaf.DNSNames...)
	for _, ip := range c.TLS.Leaf.IPAddresses {
		names = append(names, ip.String())
	}
	return names
}

// SPKI is the leaf's public-key pin in "sha256/<base64>" form. A ZAT terminal
// pins this instead of the certificate fingerprint: reissuing the leaf on the
// same key keeps every pin valid, so rotation does not lock the fleet out.
func (c *Certificate) SPKI() string {
	if c == nil || c.TLS.Leaf == nil || len(c.TLS.Leaf.RawSubjectPublicKeyInfo) == 0 {
		return ""
	}
	return SpkiPin(c.TLS.Leaf.RawSubjectPublicKeyInfo)
}

// SpkiPin renders the SPKI fingerprint of a SubjectPublicKeyInfo DER blob. The
// format lives in the protocol package because the terminal computes the same pin
// from the certificate it receives.
func SpkiPin(spki []byte) string { return zat.SPKIPin(spki) }

// ExpiringSoon reports whether the leaf needs a refresh before browsers start
// rejecting it.
func (c *Certificate) ExpiringSoon(now time.Time) bool {
	return now.Add(refreshWindow).After(c.NotAfter)
}

// LoadUserCertificate reads an operator-supplied pair, e.g. a LAN CA issue. An
// error means the pair is unusable and the caller should fall back to the
// generated leaf rather than serving no TLS at all.
func LoadUserCertificate(certPath, keyPath string) (*Certificate, error) {
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	pair.Leaf = leaf
	return &Certificate{TLS: pair, Fingerprint: fingerprint(pair), NotBefore: leaf.NotBefore,
		NotAfter: leaf.NotAfter, SelfSigned: leaf.Issuer.CommonName == leaf.Subject.CommonName, Source: "provided"}, nil
}

func fingerprint(pair tls.Certificate) string {
	if len(pair.Certificate) == 0 {
		return ""
	}
	sum := sha256.Sum256(pair.Certificate[0])
	hex := fmt.Sprintf("%X", sum)
	grouped := make([]byte, 0, len(hex)+len(hex)/2)
	for i := 0; i < len(hex); i += 2 {
		if i > 0 {
			grouped = append(grouped, ':')
		}
		grouped = append(grouped, hex[i], hex[i+1])
	}
	return string(grouped)
}

// LANAddresses returns the globally routable addresses this host answers on,
// IPv4 first. Loopback is excluded because it is always part of the SAN set.
func LANAddresses() []net.IP {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	out := []net.IP{}
	for _, wantIPv4 := range []bool{true, false} {
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP
			if ip.IsLoopback() || ip.IsUnspecified() || !ip.IsGlobalUnicast() || (ip.To4() != nil) != wantIPv4 {
				continue
			}
			out = append(out, ip)
		}
	}
	return out
}

// HostAddresses picks the IP literals out of the host names clients used, so an
// address the user actually types is covered even if it is not on any interface
// (a VIP or a NAT mapping).
func HostAddresses(hosts []string) []net.IP {
	out := []net.IP{}
	for _, h := range hosts {
		if parsed, err := url.Parse("//" + h); err == nil && parsed.Hostname() != "" {
			h = parsed.Hostname()
		}
		if ip := net.ParseIP(h); ip != nil {
			out = append(out, ip)
		}
	}
	return out
}

// LoadOrGenerate returns a usable leaf for the console, preferring a valid
// cached key pair in the data directory. desiredDNS/desiredIP extend the SAN
// set; a cached leaf missing any of them is replaced, because a hostname the
// user types must not produce a name-mismatch warning.
func LoadOrGenerate(dataDir string, desiredDNS []string, desiredIP []net.IP, now time.Time) (*Certificate, error) {
	if dataDir == "" {
		return nil, errors.New("secure: data directory required")
	}
	if now.IsZero() {
		now = time.Now()
	}
	dir := filepath.Join(dataDir, "tls")
	cached, err := load(dir, now)
	if err == nil && usable(cached, desiredDNS, desiredIP, now) {
		return cached, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, os.ErrPermission) {
		// A corrupt pair must not strand the console: regenerate over it, but the
		// key file is never silently replaced while unreadable-by-permission,
		// since that usually means another user owns it.
		if !errors.Is(err, errUnusable) {
			return nil, err
		}
	}
	return generate(dir, desiredDNS, desiredIP, now)
}

var errUnusable = errors.New("secure: cached certificate unusable")

func load(dir string, now time.Time) (*Certificate, error) {
	keyPath, certPath := filepath.Join(dir, keyFileName), filepath.Join(dir, certFileName)
	info, err := os.Lstat(keyPath)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("secure: %w: key is not a regular file", errUnusable)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		// Group or world readable key: treat it as no key at all and reissue.
		return nil, fmt.Errorf("secure: %w: key permissions too open", errUnusable)
	}
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("secure: %w: %v", errUnusable, err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("secure: %w: %v", errUnusable, err)
	}
	if len(pair.Certificate) != 1 {
		return nil, fmt.Errorf("secure: %w: unexpected chain length", errUnusable)
	}
	pair.Leaf = leaf
	return &Certificate{TLS: pair, Fingerprint: fingerprint(pair), NotBefore: leaf.NotBefore,
		NotAfter: leaf.NotAfter, SelfSigned: leaf.Issuer.CommonName == leaf.Subject.CommonName, Source: "generated"}, nil
}

func usable(c *Certificate, desiredDNS []string, desiredIP []net.IP, now time.Time) bool {
	if now.After(c.NotAfter) || c.ExpiringSoon(now) || c.TLS.Leaf == nil {
		return false
	}
	ownDNS := map[string]bool{}
	for _, n := range c.TLS.Leaf.DNSNames {
		ownDNS[n] = true
	}
	for _, n := range desiredDNS {
		if n != "" && !ownDNS[n] {
			return false
		}
	}
	ownIP := map[string]bool{}
	for _, ip := range c.TLS.Leaf.IPAddresses {
		ownIP[ip.String()] = true
	}
	for _, ip := range desiredIP {
		if ip != nil && !ownIP[ip.String()] {
			return false
		}
	}
	return true
}

func addressSet(desiredDNS []string, desiredIP []net.IP) ([]string, []net.IP) {
	dns := []string{"localhost"}
	seenDNS := map[string]bool{"localhost": true}
	for _, n := range desiredDNS {
		if n == "" || seenDNS[n] {
			continue
		}
		seenDNS[n], dns = true, append(dns, n)
	}
	ips := []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	seenIP := map[string]bool{"127.0.0.1": true, "::1": true}
	for _, ip := range desiredIP {
		if ip == nil || seenIP[ip.String()] {
			continue
		}
		seenIP[ip.String()], ips = true, append(ips, ip)
	}
	return dns, ips
}

func positiveSerial() (*big.Int, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	// x509 rejects a zero or negative serial; forcing the top bit of the first
	// byte keeps every random draw positive.
	buf[0] |= 0x01
	return new(big.Int).SetBytes(buf), nil
}

func generate(dir string, desiredDNS []string, desiredIP []net.IP, now time.Time) (*Certificate, error) {
	if err := os.MkdirAll(dir, tlsDirMode); err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(dir, tlsDirMode); err != nil {
			return nil, err
		}
	}
	// Reissuing on the stored key is what makes a pin usable: the SAN set grows
	// whenever the host gains an address and the leaf expires every validity period,
	// and a terminal that pinned the old key must still be able to connect.
	key, err := cachedKey(dir)
	if err != nil {
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
	}
	serial, err := positiveSerial()
	if err != nil {
		return nil, err
	}
	dns, ips := addressSet(desiredDNS, desiredIP)
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName, Organization: []string{commonName}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(certValidity),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:              dns,
		IPAddresses:           ips,
	}
	// A self-signed leaf is its own issuer; marking it a CA is what lets iOS and
	// Android trust the whole chain once the user installs this one certificate,
	// while the private key never leaves the data directory.
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := writeCertFile(filepath.Join(dir, certFileName), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), certFileMode); err != nil {
		return nil, err
	}
	if err := writeCertFile(filepath.Join(dir, keyFileName), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), keyFileMode); err != nil {
		return nil, err
	}
	return load(dir, now)
}

// cachedKey returns the private key already stored in dir. A key that is missing,
// corrupt, or not ECDSA is an ordinary error here: the caller generates a fresh one
// and the new pin is what an operator will have to re-verify.
func cachedKey(dir string) (*ecdsa.PrivateKey, error) {
	raw, err := os.ReadFile(filepath.Join(dir, keyFileName))
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(raw)
	if blk == nil {
		return nil, errors.New("secure: stored key is not PEM")
	}
	if blk.Type == "EC PRIVATE KEY" {
		return x509.ParseECPrivateKey(blk.Bytes)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("secure: stored key is not an ECDSA key")
	}
	return key, nil
}

func writeCertFile(path string, data []byte, mode fs.FileMode) error {
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmp, mode.Perm()); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	return os.Rename(tmp, path)
}

// TLSConfig is the server-side minimum: modern suites only, no client auth.
func TLSConfig() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12}
}

// SortedNames is exported for tests and CLI output stability.
func SortedNames(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}
