package api

import (
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/secure"
	"hifihub/server/internal/zatserver"
	"hifihub/zat"
)

// TestSettingsZATReportsTransportAndPin is the operator's view of the audio transport:
// what the source is configured to accept, which key terminals should pin, and how the
// fleet actually arrived. It answers even when the console has no HTTPS listener, which
// is why it is not part of settingsTLS.
func TestSettingsZATReportsTransportAndPin(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	register := func(alias, mode string) {
		t.Helper()
		_, body := doJSON(t, "POST", base+"/nodes/token", map[string]any{"ttl_seconds": 1800})
		tok := mustJSON(t, body)["token"].(string)
		_, body = doJSON(t, "POST", base+"/nodes/register", map[string]any{
			"token": tok, "alias": alias, "arch": "amd64", "distro": "debian13", "machine_id": "mid-" + alias,
		})
		id := mustJSON(t, body)["node_id"].(string)
		if mode != "" {
			if err := a.nodes.SetTransport(id, mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	register("encrypted", zatserver.TransportEncrypted)
	register("fallback", zatserver.TransportPlaintext)
	register("legacy", zatserver.TransportUnsupported)
	register("never-connected", "")

	cert, err := secure.LoadOrGenerate(filepath.Join(t.TempDir(), "tls"), nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	a.zat.WithTLS(zat.TLSRequire, cert)
	s, body := doJSON(t, "GET", base+"/settings/zat", nil)
	if s != 200 {
		t.Fatalf("status = %d: %s", s, body)
	}
	out := mustJSON(t, body)
	if out["policy"] != zat.TLSRequire || out["spki"] != cert.SPKI() {
		t.Fatalf("body = %v", out)
	}
	if out["addr"] != a.cfg.ZATAddr {
		t.Fatalf("addr = %v, want %s", out["addr"], a.cfg.ZATAddr)
	}
	tally, ok := out["node_transit"].(map[string]any)
	if !ok {
		t.Fatalf("node_transit = %v", out["node_transit"])
	}
	for key, want := range map[string]float64{"tls": 1, "plain": 1, "unsupported": 1, "unknown": 1} {
		if tally[key] != want {
			t.Fatalf("tally[%s] = %v, want %v (full: %v)", key, tally[key], want, tally)
		}
	}
	if out["node_total"] != float64(4) {
		t.Fatalf("node_total = %v", out["node_total"])
	}
}

// A server started without the audio source has nothing to report, and saying so beats
// inventing a policy the listener will not honour.
func TestSettingsZATUnavailableWithoutSource(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	a.zat = nil
	s, body := doJSON(t, "GET", base+"/settings/zat", nil)
	if s != 503 {
		t.Fatalf("status = %d: %s", s, body)
	}
}
