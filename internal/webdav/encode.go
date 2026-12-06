package webdav

import (
	"path"
	"strings"
)

// unreserved marks the RFC 3986 unreserved set. Everything else, including
// every byte of a multi-byte UTF-8 sequence, is percent-encoded.
func unreserved(b byte) bool {
	switch {
	case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		return true
	case b == '-' || b == '.' || b == '_' || b == '~':
		return true
	}
	return false
}

const upperHex = "0123456789ABCDEF"

// EncodePath percent-encodes a remote path for use in a request URI, segment by
// segment: "/" separators survive, everything else is escaped to %XX with
// uppercase hex.
//
// Two reasons not to use url.PathEscape or url.QueryEscape here. First, a
// Windows share is full of names like "A/B (Live).flac" and "100% Sure.mp3":
// "/" would create a phantom directory and "#"/"?" would truncate the request
// target, so escaping stops at the unreserved set instead of trusting Go's
// "safe for path" judgement. Second, QueryEscape turns spaces into "+", which
// WebDAV servers decode as a literal plus.
//
// Uppercase hex is deliberate: net/http only reuses a pre-encoded RawPath when
// it byte-equals Go's own canonical escaping, and Go emits uppercase. Lowercase
// escapes would be silently re-encoded, and a name whose bytes are not valid
// UTF-8 (a GBK-encoded share) would then be mangled.
func EncodePath(p string) string {
	if p == "" {
		return ""
	}
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = encodeSegment(s)
	}
	return strings.Join(segs, "/")
}

// encodeSegment escapes one path segment, byte-wise, so invalid UTF-8 (legacy
// GBK/Shift-JIS filenames on older NAS boxes) still round-trips as raw octets.
func encodeSegment(s string) string {
	need := 0
	for i := 0; i < len(s); i++ {
		if !unreserved(s[i]) {
			need++
		}
	}
	if need == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 2*need)
	for i := 0; i < len(s); i++ {
		if c := s[i]; unreserved(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(upperHex[c>>4])
			b.WriteByte(upperHex[c&0x0f])
		}
	}
	return b.String()
}

// cleanRel normalises a mount-relative path: no leading or trailing slash, no
// "." segments, forward slashes only. It returns ok=false when a ".." segment is
// present, which the caller turns into ErrPathEscape.
//
// The ".." test happens before path.Clean on purpose: Clean("/../x") yields
// "/x", so cleaning first would silently rewrite an escape attempt into a
// plausible-looking path and the later filepath.Join(cacheRoot, rel) would be
// guarded only by luck.
func cleanRel(p string) (string, bool) {
	p = strings.ReplaceAll(p, "\\", "/")
	for strings.HasPrefix(p, "/") {
		p = p[1:]
	}
	if p == "" {
		return "", true
	}
	for _, s := range strings.Split(p, "/") {
		if s == ".." {
			return "", false
		}
	}
	out := path.Clean("/" + p)[1:]
	if out == "." {
		out = ""
	}
	if strings.HasPrefix(out, "/") || strings.Contains(out, "/../") || out == ".." {
		return "", false
	}
	return out, true
}
