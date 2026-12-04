package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/secure"
	"hifihub/zat"
)

func TestDiscoverEndpointSignsNodeSecret(t *testing.T) {
	base := setup(t, "dev")
	s, b := doJSON(t, "POST", base+"/nodes/token", map[string]any{"ttl_seconds": 1800})
	if s != 201 {
		t.Fatalf("issue token: %d %s", s, b)
	}
	tok := mustJSON(t, b)["token"].(string)
	s, b = doJSON(t, "POST", base+"/nodes/register", map[string]any{
		"token": tok, "alias": "disc", "arch": "arm64", "distro": "debian13", "machine_id": "mid-disc",
	})
	if s != 201 {
		t.Fatalf("register: %d %s", s, b)
	}
	reg := mustJSON(t, b)
	nodeID, secret := reg["node_id"].(string), reg["secret"].(string)

	s, b = doJSON(t, "GET", base+"/discover?node_id="+nodeID+"&nonce=abc123", nil)
	if s != 200 {
		t.Fatalf("discover: %d %s", s, b)
	}
	reply := mustJSON(t, b)
	if reply["server_id"] != "test-server" || reply["zat_port"].(float64) != 7800 {
		t.Fatalf("reply = %v", reply)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%s|%s|%s|%s|%d", nodeID, "abc123", "test-server", "127.0.0.1", 7800)
	if reply["hmac"] != hex.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("hmac mismatch: %v", reply)
	}

	s, _ = doJSON(t, "GET", base+"/discover?node_id=n-missing&nonce=abc", nil)
	if s != http.StatusNotFound {
		t.Fatalf("unknown node status = %d", s)
	}
}

// TestDiscoverSignsTransportAdvertisement covers the 3b contract from both sides: a
// source with no TLS view answers in exactly the pre-TLS shape, and one with a view
// signs the policy and key with a second HMAC so a forged or stripped advertisement
// cannot push a terminal into plaintext.
func TestDiscoverSignsTransportAdvertisement(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	_, body := doJSON(t, "POST", base+"/nodes/token", map[string]any{"ttl_seconds": 1800})
	tok := mustJSON(t, body)["token"].(string)
	_, body = doJSON(t, "POST", base+"/nodes/register", map[string]any{
		"token": tok, "alias": "disc-tls", "arch": "arm64", "distro": "debian13", "machine_id": "mid-disc-tls",
	})
	reg := mustJSON(t, body)
	nodeID, secret := reg["node_id"].(string), reg["secret"].(string)
	discover := func(nonce string) map[string]any {
		t.Helper()
		s, b := doJSON(t, "GET", base+"/discover?node_id="+nodeID+"&nonce="+nonce, nil)
		if s != 200 {
			t.Fatalf("discover: %d %s", s, b)
		}
		return mustJSON(t, b)
	}
	first := discover("nonce-a")
	// The harness source has no certificate configured, so it still advertises the
	// policy it would accept; the key stays empty until a leaf exists.
	if first["zat_tls"] != zat.TLSAuto || first["zat_spki"] != "" {
		t.Fatalf("default advertisement = %v", first)
	}
	cert, err := secure.LoadOrGenerate(filepath.Join(t.TempDir(), "tls"), nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	a.zat.WithTLS(zat.TLSRequire, cert)
	reply := discover("nonce-b")
	if reply["zat_tls"] != zat.TLSRequire || reply["zat_spki"] != cert.SPKI() {
		t.Fatalf("reply = %v", reply)
	}
	// The endpoint signature is unchanged in shape: widening it would lock out every
	// agent deployed before TLS existed.
	baseMac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(baseMac, "%s|%s|%s|%s|%d", nodeID, "nonce-b", "test-server", "127.0.0.1", 7800)
	if reply["hmac"] != hex.EncodeToString(baseMac.Sum(nil)) {
		t.Fatalf("endpoint hmac changed: %v", reply)
	}
	transport := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(transport, "%s|%s|%s|%s|%d|%s|%s", nodeID, "nonce-b", "test-server", "127.0.0.1",
		7800, reply["zat_tls"], reply["zat_spki"])
	if reply["hmac_tls"] != hex.EncodeToString(transport.Sum(nil)) {
		t.Fatalf("transport hmac mismatch: %v", reply)
	}
	// A source that cannot offer TLS reports off, which the terminal may act on
	// because it is signed by this node's own secret.
	a.zat.WithTLS(zat.TLSOff, cert)
	off := discover("nonce-c")
	if off["zat_tls"] != zat.TLSOff || off["zat_spki"] != "" {
		t.Fatalf("off advertisement = %v", off)
	}
}
