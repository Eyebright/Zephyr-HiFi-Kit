package webdav

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// TLS policies a source can be configured with. They are stored verbatim in the
// mounts.tls_mode column, so renaming one is a data migration, not a refactor.
const (
	// TLSVerify is the default: the chain must validate against system roots and the
	// name must match.
	TLSVerify = "verify"
	// TLSPin trusts one certificate's public key fingerprint instead of a CA, which is
	// how a self-signed NAS is meant to be used: verified, without buying a certificate.
	TLSPin = "pin"
	// TLSInsecure accepts any certificate. It exists because a home LAN addressed by
	// IP has no better option on some devices, and a user choosing that out loud beats
	// a connection that silently fails.
	TLSInsecure = "insecure"
)

// errPinMismatch is raised from inside the TLS handshake. It has to be a value we
// control because crypto/tls re-wraps callback failures, and the caller must tell
// "the certificate changed" (needs a user decision, never retried) apart from "the
// network dropped the handshake" (retryable).
var errPinMismatch = errors.New("webdav: certificate public key does not match the configured pin")

// SPKIPin returns base64(sha256(SPKI)) of a DER-encoded subject public key, the
// same fingerprint shape internal/discovery uses for enrollment pins.
//
// Pinning the public key rather than the leaf certificate survives a renewal that
// keeps the key, which is the common case for the self-signed certificates NAS
// boxes ship: the user re-pins once, not every 90 days.
func SPKIPin(spki []byte) string {
	sum := sha256.Sum256(spki)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// PinFromDERCertificate derives the pin to store for a given leaf certificate, so
// the UI can offer "pin this certificate" without asking anyone to run openssl.
func PinFromDERCertificate(der []byte) (string, error) {
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return "", fmt.Errorf("webdav: parse certificate: %w", err)
	}
	return SPKIPin(cert.RawSubjectPublicKeyInfo), nil
}

// newTLSConfig builds the per-mode TLS configuration.
//
// "pin" combines InsecureSkipVerify with VerifyConnection instead of installing a
// custom RootCAs pool: a pinned self-signed certificate usually has no SAN matching
// the host the user typed (an IP, or a .local name), so normal verification would
// reject it for the hostname long before the pin was consulted. Skipping the chain
// build and checking the key keeps the trust decision in exactly one place.
func newTLSConfig(mode, pin string) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	switch mode {
	case "", "verify":
		// System roots, TLS 1.2 minimum: a source that cannot do TLS 1.2 is a
		// device we should not be shipping music from.
		return cfg, nil
	case "insecure":
		// Chosen explicitly by the user for a LAN source. Nothing here can tell a
		// self-signed NAS from an attacker, and that trade-off is theirs to make.
		cfg.InsecureSkipVerify = true
		return cfg, nil
	case "pin":
		want, err := decodePin(pin)
		if err != nil {
			return nil, err
		}
		cfg.InsecureSkipVerify = true
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errPinMismatch
			}
			if !bytes.Equal(want, hashedSPKI(cs.PeerCertificates[0].RawSubjectPublicKeyInfo)) {
				return errPinMismatch
			}
			return nil
		}
		return cfg, nil
	default:
		return nil, newError(KindTLSConfig, "tls", "", "unknown TLS mode "+strings.Join([]string{fmt.Sprintf("%q", mode)}, ""))
	}
}

// hashedSPKI is the raw 32-byte digest the pin is compared against, so a pin stored
// with or without base64 padding still matches.
func hashedSPKI(spki []byte) []byte {
	sum := sha256.Sum256(spki)
	return sum[:]
}

// decodePin validates the pin at construction time. Failing here rather than at the
// first handshake turns "the source stopped working after a typo" into a
// configuration error the UI can point at.
func decodePin(pin string) ([]byte, error) {
	trimmed := strings.TrimSpace(pin)
	raw, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		// Tolerate unpadded input, which is what most fingerprint tools print.
		raw, err = base64.RawStdEncoding.DecodeString(trimmed)
		if err != nil {
			return nil, newError(KindTLSConfig, "tls", "", "certificate pin is not valid base64")
		}
	}
	if len(raw) != sha256.Size {
		return nil, newError(KindTLSConfig, "tls", "", "certificate pin must be 32 bytes (SHA-256)")
	}
	return raw, nil
}

// NormalizePin rewrites a pasted fingerprint as base64(sha256 raw), the canonical shape
// this package stores. Fingerprint tools print colon-separated hex, and users paste what
// they see; accepting both here means one form ends up in the database and a stored pin
// never silently stops matching because of punctuation.
func NormalizePin(pin string) (string, error) {
	v := strings.NewReplacer(":", "", "-", "", " ", "", "\t", "", "\n", "").Replace(strings.TrimSpace(pin))
	if len(v) == sha256.Size*2 && isHex(v) {
		raw, err := hex.DecodeString(strings.ToLower(v))
		if err == nil {
			return base64.StdEncoding.EncodeToString(raw), nil
		}
	}
	raw, err := decodePin(pin)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

func isHex(v string) bool {
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			continue
		}
		return false
	}
	return len(v) > 0
}

// isX509Error recognises a verification failure that arrived through
// net/http's error wrapping, so it can be reported as a certificate decision
// instead of a network outage. A user who is told "unreachable" will reboot the
// NAS; a user who is told "certificate changed" will look at the source settings.
func isX509Error(err error) bool {
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var constrained x509.ConstraintViolationError
	var notYetValid x509.SystemRootsError
	var verification *tls.CertificateVerificationError
	switch {
	case errors.As(err, &unknownAuthority),
		errors.As(err, &hostname),
		errors.As(err, &invalid),
		errors.As(err, &constrained),
		errors.As(err, &notYetValid),
		errors.As(err, &verification):
		return true
	}
	return errors.Is(err, errPinMismatch)
}
