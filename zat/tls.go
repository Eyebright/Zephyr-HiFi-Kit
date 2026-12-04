package zat

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
)

// ZAT transport policies (PROTOCOL.md §11). Both ends speak the same three values:
// the source decides whether it accepts plaintext, the terminal decides whether it
// dares to. TLSMode resolves an empty or unknown value to the caller's own default,
// which is auto on the source and off on a terminal whose state predates TLS.
const (
	TLSOff     = "off"
	TLSAuto    = "auto"
	TLSRequire = "require"
)

// TLSMode normalises a policy string; def is returned for an empty or unknown
// value so each side can pick its own default.
func TLSMode(v, def string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case TLSOff:
		return TLSOff
	case TLSAuto:
		return TLSAuto
	case TLSRequire:
		return TLSRequire
	default:
		return def
	}
}

// SPKIPin is the pinning handle for a certificate's SubjectPublicKeyInfo. The key
// is pinned rather than the leaf, so a self-signed certificate that expires and is
// regenerated on the same key keeps working instead of stranding every terminal.
func SPKIPin(spki []byte) string {
	sum := sha256.Sum256(spki)
	return "sha256/" + base64.StdEncoding.EncodeToString(sum[:])
}

// CanonicalPin normalises a pin an operator pasted from the console or the journal
// so the digest alone is accepted too. Comparison is exact after this; a truncated
// or mistyped value must fail closed, not match loosely.
func CanonicalPin(v string) string {
	const prefix = "sha256/"
	s := strings.Join(strings.Fields(v), "")
	if s == "" {
		return ""
	}
	// The digest itself stays byte-exact: base64 is case-sensitive, so only the
	// algorithm label is matched case-insensitively.
	if len(s) > len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return prefix + s[len(prefix):]
	}
	return prefix + s
}
