package serverpush

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func sign(secret, nodeID, nonce string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%s|%s|server-endpoint", nodeID, nonce)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestPushVerifiesIdentityBeforeSendingSecret(t *testing.T) {
	const secret = "node-secret"
	var updates int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/local/api/identity":
			nonce := r.URL.Query().Get("nonce")
			fmt.Fprintf(w, `{"node_id":"node-1","hmac":%q}`, sign(secret, "node-1", nonce))
		case "/local/api/server-endpoint":
			if r.Header.Get("X-Node-Secret") != secret {
				t.Errorf("missing secret")
			}
			atomic.AddInt32(&updates, 1)
			fmt.Fprint(w, `{"ok":true,"changed":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := pushTo(context.Background(), "node-1", strings.TrimPrefix(srv.URL, "http://"), secret, 8080, 7800, Transport{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || !res.Pushed || updates != 1 {
		t.Fatalf("result = %+v updates=%d", res, updates)
	}
	if !strings.Contains(res.ServerURL, "127.0.0.1") {
		t.Fatalf("server url = %s", res.ServerURL)
	}
}

func TestPushRejectsWrongIdentity(t *testing.T) {
	var updates int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/local/api/identity" {
			fmt.Fprint(w, `{"node_id":"node-1","hmac":"00"}`)
			return
		}
		atomic.AddInt32(&updates, 1)
	}))
	defer srv.Close()
	_, err := pushTo(context.Background(), "node-1", strings.TrimPrefix(srv.URL, "http://"), "node-secret", 8080, 7800, Transport{Mode: "auto"})
	if err == nil {
		t.Fatal("expected identity mismatch")
	}
	if updates != 0 {
		t.Fatal("secret endpoint was called before identity verification")
	}
}

// TestPushAdvertisesTransportOnlyWhenKnown separates the two payload shapes: a server
// with a TLS view teaches the terminal its policy and key, one without leaves the body
// exactly as a pre-TLS agent received it.
func TestPushAdvertisesTransportOnlyWhenKnown(t *testing.T) {
	const secret = "node-secret"
	cases := []struct {
		name string
		tr   Transport
		want []string
		deny []string
	}{
		{"advertised", Transport{Mode: "require", SPKI: "sha256/AAAA"},
			[]string{`"zat_tls":"require"`, `"zat_spki":"sha256/AAAA"`}, nil},
		{"off is still a stated policy", Transport{Mode: "off"},
			[]string{`"zat_tls":"off"`}, []string{`"zat_spki"`}},
		{"unknown", Transport{}, nil, []string{`"zat_tls"`, `"zat_spki"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/local/api/identity":
					fmt.Fprintf(w, `{"node_id":"node-1","hmac":%q}`, sign(secret, "node-1", r.URL.Query().Get("nonce")))
				case "/local/api/server-endpoint":
					raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
					body = string(raw)
					fmt.Fprint(w, `{"ok":true,"changed":true}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			if _, err := pushTo(context.Background(), "node-1", strings.TrimPrefix(srv.URL, "http://"), secret, 8080, 7800, tc.tr); err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !strings.Contains(body, want) {
					t.Fatalf("body %s missing %s", body, want)
				}
			}
			for _, deny := range tc.deny {
				if strings.Contains(body, deny) {
					t.Fatalf("body %s should not carry %s", body, deny)
				}
			}
		})
	}
}
