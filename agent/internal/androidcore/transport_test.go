package androidcore

// The Kotlin shell can hand over the transport the server advertises for its ZAT
// source, but on Android it usually cannot: the pairing path is an unauthenticated LAN
// scan, and a stored config from before TLS has neither field. These tests pin the
// resolution order the core falls back through — shell, saved endpoint, opportunistic —
// and that the resolved pair is written back so a trust-on-first-use key survives a
// restart instead of being dropped by SavePin.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"hifihub/agent/internal/serveraddr"
	"hifihub/zat"
)

const (
	pinAlpha = "sha256/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	pinBeta  = "sha256/BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB="
)

func TestTransportResolution(t *testing.T) {
	cases := []struct {
		name    string
		tls     string
		spki    string
		saved   *serveraddr.State
		wantTLS string
		wantPIN string
	}{
		{
			name:    "an unconfigured terminal tries TLS and falls back",
			wantTLS: zat.TLSAuto,
		},
		{
			name:    "the shell advertisement wins",
			tls:     "require",
			spki:    pinAlpha,
			wantTLS: zat.TLSRequire,
			wantPIN: pinAlpha,
		},
		{
			name:    "an explicit off is not upgraded to the default",
			tls:     "off",
			wantTLS: zat.TLSOff,
		},
		{
			name:    "an unusable policy falls back instead of disabling audio",
			tls:     "sometimes",
			wantTLS: zat.TLSAuto,
		},
		{
			name:    "a saved endpoint is restored across a restart",
			saved:   &serveraddr.State{ServerURL: "http://127.0.0.1:8080", ZATAddr: "127.0.0.1:7800", ZATTLS: zat.TLSRequire, ZATSPKI: pinAlpha},
			wantTLS: zat.TLSRequire,
			wantPIN: pinAlpha,
		},
		{
			name:    "a saved off stays off",
			saved:   &serveraddr.State{ServerURL: "http://127.0.0.1:8080", ZATAddr: "127.0.0.1:7800", ZATTLS: zat.TLSOff},
			wantTLS: zat.TLSOff,
		},
		{
			name:    "a moved source keeps the policy and starts trust-on-first-use again",
			saved:   &serveraddr.State{ServerURL: "http://127.0.0.1:8080", ZATAddr: "192.168.1.9:7800", ZATTLS: zat.TLSRequire, ZATSPKI: pinAlpha},
			wantTLS: zat.TLSRequire,
		},
		{
			name:    "an advertisement cannot swap the key a pinned endpoint already earned",
			tls:     "require",
			spki:    pinBeta,
			saved:   &serveraddr.State{ServerURL: "http://127.0.0.1:8080", ZATAddr: "127.0.0.1:7800", ZATTLS: zat.TLSRequire, ZATSPKI: pinAlpha},
			wantTLS: zat.TLSRequire,
			wantPIN: pinAlpha,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.saved != nil {
				if err := serveraddr.Save(dir, *tc.saved); err != nil {
					t.Fatalf("seed endpoint state: %v", err)
				}
			}
			c, err := New(Config{ServerURL: "http://127.0.0.1:8080", DataDir: dir, ZATTLS: tc.tls, ZATSPKI: tc.spki})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			got := c.Transport()
			if got.Policy != tc.wantTLS || got.SPKI != tc.wantPIN {
				t.Fatalf("transport = %s/%q, want %s/%q", got.Policy, got.SPKI, tc.wantTLS, tc.wantPIN)
			}
			if got.ZATAddr != "127.0.0.1:7800" {
				t.Fatalf("zat addr = %q", got.ZATAddr)
			}
			if got.Encrypted {
				t.Fatal("a terminal with no session reported an encrypted link")
			}
			if c.zat.TLSPolicy() != tc.wantTLS || c.zat.TLSPin() != tc.wantPIN {
				t.Fatalf("sink was configured with %s/%q", c.zat.TLSPolicy(), c.zat.TLSPin())
			}
			// The resolved endpoint has to be on file: SavePin only annotates the
			// address already saved, so an unwritten pair means the TOFU pin is lost.
			saved, ok := serveraddr.Load(dir)
			if !ok {
				t.Fatal("resolved endpoint was not persisted")
			}
			if saved.ZATTLS != tc.wantTLS || saved.ZATSPKI != tc.wantPIN {
				t.Fatalf("persisted transport = %s/%q, want %s/%q", saved.ZATTLS, saved.ZATSPKI, tc.wantTLS, tc.wantPIN)
			}
			// Restarting must not shift the answer, or every boot would re-probe.
			again, err := New(Config{ServerURL: "http://127.0.0.1:8080", DataDir: dir})
			if err != nil {
				t.Fatalf("New after restart: %v", err)
			}
			if re := again.Transport(); re.Policy != tc.wantTLS || re.SPKI != tc.wantPIN {
				t.Fatalf("after restart = %s/%q, want %s/%q", re.Policy, re.SPKI, tc.wantTLS, tc.wantPIN)
			}
		})
	}
}

// TestConsoleReportsTransport is the read path the APK uses: the console state payload
// carries the effective policy and key so the shell can show 已加密/明文 without the
// shell having remembered what it configured.
func TestConsoleReportsTransport(t *testing.T) {
	dir := t.TempDir()
	c, err := New(Config{ServerURL: "http://127.0.0.1:8080", DataDir: dir, ZATTLS: "require", ZATSPKI: pinAlpha})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(Handler(c))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	defer resp.Body.Close()
	var payload struct {
		Transport Transport `json:"transport"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if payload.Transport.Policy != zat.TLSRequire || payload.Transport.SPKI != pinAlpha {
		t.Fatalf("console transport = %+v", payload.Transport)
	}
	if payload.Transport.Encrypted {
		t.Fatal("console claimed an encrypted session that never dialed")
	}
}
