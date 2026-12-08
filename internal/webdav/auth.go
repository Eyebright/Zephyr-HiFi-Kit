package webdav

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// digestChallenge holds the parameters from a WWW-Authenticate: Digest challenge.
// The server sends these in the 401 response, and the client must echo them back
// in the Authorization header along with the computed response hash.
type digestChallenge struct {
	realm     string
	nonce     string
	opaque    string
	qop       string // "auth", "auth-int", or empty
	algorithm string // "MD5", "MD5-sess", or empty (defaults to MD5)
}

// digestAuth computes the Digest authorization header value for one request.
// The algorithm follows RFC 7616: HA1 = MD5(user:realm:pass), HA2 = MD5(method:uri),
// response = MD5(HA1:nonce:nc:cnonce:qop:HA2) when qop is set.
func digestAuth(ch *digestChallenge, username, password, method, uri string, nc int) string {
	if ch == nil {
		return ""
	}
	algorithm := strings.ToUpper(strings.TrimSpace(ch.algorithm))
	if algorithm == "" {
		algorithm = "MD5"
	}
	// HA1 = MD5(username:realm:password)
	ha1 := md5hex(username + ":" + ch.realm + ":" + password)
	if algorithm == "MD5-SESS" {
		cnonce := randomCnonce()
		ha1 = md5hex(ha1 + ":" + ch.nonce + ":" + cnonce)
	}
	// HA2 = MD5(method:uri)
	ha2 := md5hex(method + ":" + uri)
	// response
	cnonce := randomCnonce()
	ncStr := fmt.Sprintf("%08x", nc)
	var response string
	if ch.qop == "auth" || ch.qop == "auth-int" {
		response = md5hex(ha1 + ":" + ch.nonce + ":" + ncStr + ":" + cnonce + ":" + ch.qop + ":" + ha2)
	} else {
		response = md5hex(ha1 + ":" + ch.nonce + ":" + ha2)
	}
	// Build the header
	var b strings.Builder
	b.WriteString("Digest username=\"")
	b.WriteString(username)
	b.WriteString("\", realm=\"")
	b.WriteString(ch.realm)
	b.WriteString("\", nonce=\"")
	b.WriteString(ch.nonce)
	b.WriteString("\", uri=\"")
	b.WriteString(uri)
	b.WriteString("\", response=\"")
	b.WriteString(response)
	b.WriteString("\"")
	if ch.opaque != "" {
		b.WriteString(", opaque=\"")
		b.WriteString(ch.opaque)
		b.WriteString("\"")
	}
	if ch.qop != "" {
		b.WriteString(", qop=")
		b.WriteString(ch.qop)
		b.WriteString(", nc=")
		b.WriteString(ncStr)
		b.WriteString(", cnonce=\"")
		b.WriteString(cnonce)
		b.WriteString("\"")
	}
	if algorithm != "MD5" {
		b.WriteString(", algorithm=")
		b.WriteString(algorithm)
	}
	return b.String()
}

// parseDigestChallenge extracts the challenge parameters from a WWW-Authenticate header.
// It returns nil if the header does not carry a Digest challenge.
func parseDigestChallenge(header http.Header) *digestChallenge {
	for _, v := range header.Values("WWW-Authenticate") {
		if !strings.HasPrefix(strings.ToLower(v), "digest ") {
			continue
		}
		ch := &digestChallenge{}
		params := parseChallengeParams(v[7:])
		ch.realm = params["realm"]
		ch.nonce = params["nonce"]
		ch.opaque = params["opaque"]
		ch.qop = params["qop"]
		ch.algorithm = params["algorithm"]
		if ch.realm == "" || ch.nonce == "" {
			continue
		}
		return ch
	}
	return nil
}

// parseChallengeParams splits a challenge string into key=value pairs, handling
// both quoted and unquoted values.
func parseChallengeParams(s string) map[string]string {
	out := make(map[string]string)
	for s != "" {
		s = strings.TrimLeft(s, " \t")
		i := strings.IndexByte(s, '=')
		if i < 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(s[:i]))
		s = s[i+1:]
		var value string
		if strings.HasPrefix(s, "\"") {
			// Quoted value: find the closing quote
			s = s[1:]
			j := strings.IndexByte(s, '"')
			if j < 0 {
				value = s
				s = ""
			} else {
				value = s[:j]
				s = s[j+1:]
			}
		} else {
			// Unquoted value: read until comma or end
			j := strings.IndexByte(s, ',')
			if j < 0 {
				value = strings.TrimSpace(s)
				s = ""
			} else {
				value = strings.TrimSpace(s[:j])
				s = s[j:]
			}
		}
		out[key] = value
		s = strings.TrimLeft(s, " \t")
		if strings.HasPrefix(s, ",") {
			s = s[1:]
		}
	}
	return out
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func randomCnonce() string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

// digestState caches the last Digest challenge and a nonce counter so subsequent
// requests can skip the 401 round-trip. The nonce expires after some time or
// request count, at which point the server returns 401 again and the cycle restarts.
type digestState struct {
	mu        sync.Mutex
	challenge *digestChallenge
	nc        int
	expires   time.Time
}

func (d *digestState) get(uri, username, password, method string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.challenge == nil || time.Now().After(d.expires) {
		return ""
	}
	d.nc++
	return digestAuth(d.challenge, username, password, method, uri, d.nc)
}

func (d *digestState) set(ch *digestChallenge) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.challenge = ch
	d.nc = 0
	// Nonces typically last a few minutes. We refresh eagerly on the next 401,
	// so a conservative expiry is fine.
	d.expires = time.Now().Add(5 * time.Minute)
}

func (d *digestState) clear() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.challenge = nil
}
