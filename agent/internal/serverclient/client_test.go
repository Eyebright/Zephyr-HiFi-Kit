package serverclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func stubServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/nodes/register", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if body["token"] != "good-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(Node{NodeID: "n-123", Alias: body["alias"], Arch: body["arch"]})
	})
	mux.HandleFunc("GET /api/v1/apps/shairport-sync/versions", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode([]AppVersion{
			{AppID: "shairport-sync", Version: "4.3.1", Arch: "arm64", PublishedAt: 100, SHA256: "old"},
			{AppID: "shairport-sync", Version: "4.3.2", Arch: "arm64", PublishedAt: 200, SHA256: "new"},
			{AppID: "shairport-sync", Version: "4.3.3", Arch: "arm64", PublishedAt: 300, Banned: true},
			{AppID: "shairport-sync", Version: "4.3.2", Arch: "amd64", PublishedAt: 250},
		})
	})
	mux.HandleFunc("GET /api/v1/repo/shairport-sync/4.3.2/arm64", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("artifact-bytes"))
	})
	mux.HandleFunc("POST /api/v1/jobs/job-1/phases", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		json.NewEncoder(w).Encode(Job{ID: "job-1", State: body["phase"]})
	})
	return httptest.NewServer(mux)
}

func TestRegister(t *testing.T) {
	srv := stubServer(t)
	defer srv.Close()
	c := New(srv.URL, nil)
	n, err := c.Register(context.Background(), "good-token", "living-pi", "arm64", "debian13", "6.6", "mid")
	if err != nil || n.NodeID != "n-123" {
		t.Fatalf("register: %v %+v", err, n)
	}
	if _, err := c.Register(context.Background(), "bad", "x", "arm64", "", "", ""); err == nil {
		t.Fatal("bad token must fail")
	}
}

func TestLatestSkipsBannedAndWrongArch(t *testing.T) {
	srv := stubServer(t)
	defer srv.Close()
	c := New(srv.URL, nil)
	v, err := c.Latest(context.Background(), "shairport-sync", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if v.Version != "4.3.2" || v.Arch != "arm64" {
		t.Fatalf("latest should be 4.3.2 arm64 (4.3.3 banned), got %+v", v)
	}
}

func TestDownloadHash(t *testing.T) {
	srv := stubServer(t)
	defer srv.Close()
	c := New(srv.URL, nil)
	dest := filepath.Join(t.TempDir(), "a.deb")
	sum, err := c.Download(context.Background(), "shairport-sync", "4.3.2", "arm64", dest)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte("artifact-bytes"))
	if sum != hex.EncodeToString(want[:]) {
		t.Fatalf("hash=%s", sum)
	}
	b, _ := os.ReadFile(dest)
	if string(b) != "artifact-bytes" {
		t.Fatalf("dest content=%q", b)
	}
}

func TestReportPhase(t *testing.T) {
	srv := stubServer(t)
	defer srv.Close()
	c := New(srv.URL, nil)
	j, err := c.ReportPhase(context.Background(), "job-1", "installing", "ok", "")
	if err != nil || j.State != "installing" {
		t.Fatalf("phase: %v %+v", err, j)
	}
}

func TestDeviceScopedPlaybackRequests(t *testing.T) {
	const deviceKey = "n-123::hw:2,0"
	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.Method+" "+r.URL.Path)
		if r.URL.Path != "/api/v1/nodes/n-123/play" {
			if got := r.URL.Query().Get("device_key"); got != deviceKey {
				t.Errorf("device_key = %q, want %q", got, deviceKey)
			}
		}
		if r.URL.Path == "/api/v1/nodes/n-123/play" {
			_ = json.NewEncoder(w).Encode(PlayStatus{DeviceKey: deviceKey})
			return
		}
		if r.URL.Path == "/api/v1/nodes/n-123/queue" {
			_ = json.NewEncoder(w).Encode(QueueState{NodeID: "n-123"})
			return
		}
		if r.URL.Path == "/api/v1/nodes/n-123/queue/jump" {
			var body map[string]int
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["index"] != 2 {
				t.Errorf("jump index = %d, want 2", body["index"])
			}
		}
	}))
	defer srv.Close()
	c := New(srv.URL, nil)
	ctx := context.Background()
	if _, err := c.PlayStatus(ctx, "n-123"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.QueueDevice(ctx, "n-123", deviceKey); err != nil {
		t.Fatal(err)
	}
	if err := c.QueueNextDevice(ctx, "n-123", deviceKey); err != nil {
		t.Fatal(err)
	}
	if err := c.QueuePrevDevice(ctx, "n-123", deviceKey); err != nil {
		t.Fatal(err)
	}
	if err := c.QueueJumpDevice(ctx, "n-123", deviceKey, 2); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /api/v1/nodes/n-123/play",
		"GET /api/v1/nodes/n-123/queue",
		"POST /api/v1/nodes/n-123/queue/next",
		"POST /api/v1/nodes/n-123/queue/prev",
		"POST /api/v1/nodes/n-123/queue/jump",
	}
	if len(gotPaths) != len(want) {
		t.Fatalf("requests = %v, want %v", gotPaths, want)
	}
	for i := range want {
		if gotPaths[i] != want[i] {
			t.Fatalf("requests = %v, want %v", gotPaths, want)
		}
	}
}

// TestNodeHistoryRequest pins the P2-4 contract: the recent-play read rides the
// same credentialed do() channel and hits GET /history with node_id + limit.
func TestNodeHistoryRequest(t *testing.T) {
	var got string
	var gotSecret string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Method + " " + r.URL.RequestURI()
		gotSecret = r.Header.Get("X-Node-Secret")
		_, _ = w.Write([]byte(`[{"id":7,"track_id":"t-1","title":"月光","artist":"Beethoven","started_at":1700000000}]`))
	}))
	defer srv.Close()
	c := New(srv.URL, func() string { return "node-secret" })
	hs, err := c.NodeHistory(context.Background(), "n-123", 5)
	if err != nil || len(hs) != 1 {
		t.Fatalf("NodeHistory = %+v, %v", hs, err)
	}
	if hs[0].Title != "月光" || hs[0].StartedAt != 1700000000 {
		t.Fatalf("entry = %+v", hs[0])
	}
	if got != "GET /api/v1/history?limit=5&node_id=n-123" {
		t.Fatalf("request = %s", got)
	}
	if gotSecret != "node-secret" {
		t.Fatalf("node secret header = %q", gotSecret)
	}
}

func TestDownloadDist(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /dl/hifihub-agent_0.4.0_amd64.deb", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("agent-deb-bytes"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := New(srv.URL, nil)
	dest := filepath.Join(t.TempDir(), "updates", "a.deb")
	sum, err := c.DownloadDist(context.Background(), "/dl/hifihub-agent_0.4.0_amd64.deb", dest)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte("agent-deb-bytes"))
	if sum != hex.EncodeToString(want[:]) {
		t.Fatalf("hash=%s", sum)
	}
	if b, _ := os.ReadFile(dest); string(b) != "agent-deb-bytes" {
		t.Fatalf("dest=%q", b)
	}
	if _, err := c.DownloadDist(context.Background(), "dl/relative.deb", dest); err == nil {
		t.Fatal("relative path must be rejected")
	}
	if _, err := c.DownloadDist(context.Background(), "/dl/../secret", dest); err == nil {
		t.Fatal("traversal path must be rejected")
	}
	if _, err := c.DownloadDist(context.Background(), "/dl/missing.deb", dest); err == nil {
		t.Fatal("404 must surface as error")
	}
}

func nodeSecretRequests(dest string) []struct {
	name, method, path string
	send               func(*Client) error
} {
	ctx := context.Background()
	return []struct {
		name, method, path string
		send               func(*Client) error
	}{
		{"heartbeat", "POST", "/api/v1/nodes/n-123/heartbeat", func(c *Client) error {
			_, err := c.Heartbeat(ctx, "n-123", Heartbeat{})
			return err
		}},
		{"snapshot", "POST", "/api/v1/nodes/n-123/snapshot", func(c *Client) error {
			return c.SendSnapshot(ctx, "n-123", Snapshot{})
		}},
		{"commands poll", "GET", "/api/v1/nodes/n-123/commands?status=pending", func(c *Client) error {
			_, err := c.ListCommands(ctx, "n-123")
			return err
		}},
		{"command result", "POST", "/api/v1/commands/c-1/result", func(c *Client) error {
			return c.CommandResult(ctx, "c-1", CommandResult{Status: "ok"})
		}},
		{"download", "GET", "/api/v1/repo/app/1/arm64", func(c *Client) error {
			_, err := c.Download(ctx, "app", "1", "arm64", dest)
			return err
		}},
		{"distribution", "GET", "/dl/agent.deb", func(c *Client) error {
			_, err := c.DownloadDist(ctx, "/dl/agent.deb", dest)
			return err
		}},
	}
}

func TestNodeSecretHeaders(t *testing.T) {
	for _, tc := range nodeSecretRequests(filepath.Join(t.TempDir(), "artifact")) {
		t.Run(tc.name, func(t *testing.T) {
			headers := make(chan http.Header, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.method || r.URL.RequestURI() != tc.path {
					t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.RequestURI(), tc.method, tc.path)
				}
				headers <- r.Header.Clone()
				_, _ = w.Write([]byte("null"))
			}))
			defer srv.Close()
			check := func(c *Client, want string) {
				t.Helper()
				if err := tc.send(c); err != nil {
					t.Fatal(err)
				}
				header := <-headers
				if header.Get("X-Node-Secret") != want {
					t.Fatal("request did not use the current node secret")
				}
				if want == "" && len(header.Values("X-Node-Secret")) != 0 {
					t.Fatal("empty node secret header must be omitted")
				}
			}
			check(New(srv.URL, nil), "")
			secret := "restored-secret"
			calls := 0
			c := New(srv.URL, func() string {
				calls++
				return secret
			})
			if calls != 0 {
				t.Fatal("constructor must not cache the secret")
			}
			for _, next := range []string{"restored-secret", "", "registered-secret", "rotated-secret", ""} {
				secret = next
				check(c, secret)
			}
			if calls != 5 {
				t.Fatalf("secret getter calls = %d, want 5", calls)
			}
		})
	}
}

func TestCrossOriginRedirectsRefused(t *testing.T) {
	for _, tc := range nodeSecretRequests(filepath.Join(t.TempDir(), "artifact")) {
		t.Run(tc.name, func(t *testing.T) {
			for _, origin := range []string{"different port", "different host", "different scheme"} {
				t.Run(origin, func(t *testing.T) {
					var received atomic.Int32
					target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						received.Add(1)
						if r.Header.Get("X-Node-Secret") != "" {
							t.Error("node secret leaked to redirect target")
						}
						_, _ = w.Write([]byte("null"))
					}))
					defer target.Close()
					location := target.URL
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Header.Get("X-Node-Secret") != "test-secret" {
							t.Error("initial request missing node secret")
						}
						http.Redirect(w, r, location, http.StatusTemporaryRedirect)
					}))
					defer srv.Close()
					switch origin {
					case "different host":
						location = strings.Replace(target.URL, "127.0.0.1", "localhost", 1)
					case "different scheme":
						// Keep the host and port identical to isolate a scheme change.
						location = strings.Replace(srv.URL, "http:", "https:", 1)
					}
					c := New(srv.URL, func() string { return "test-secret" })
					if err := tc.send(c); err == nil || !strings.Contains(err.Error(), "cross-origin redirect refused") {
						t.Fatalf("cross-origin redirect error = %v", err)
					}
					if received.Load() != 0 {
						t.Fatal("cross-origin redirect target received a request")
					}
				})
			}
		})
	}
}

func TestSameOriginRedirectsKeepNodeSecret(t *testing.T) {
	for _, tc := range nodeSecretRequests(filepath.Join(t.TempDir(), "artifact")) {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Header.Get("X-Node-Secret") != "test-secret" {
					t.Error("same-origin request missing node secret")
				}
				if r.URL.Path != "/redirected" {
					http.Redirect(w, r, "/redirected", http.StatusTemporaryRedirect)
					return
				}
				_, _ = w.Write([]byte("null"))
			}))
			defer srv.Close()
			if err := tc.send(New(srv.URL, func() string { return "test-secret" })); err != nil {
				t.Fatal(err)
			}
			if requests.Load() != 2 {
				t.Fatalf("requests = %d, want 2", requests.Load())
			}
		})
	}
}

func TestRedirectLimit(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, r.URL.Path, http.StatusFound)
	}))
	defer srv.Close()
	err := New(srv.URL, nil).Health(context.Background())
	if err == nil || !strings.Contains(err.Error(), "stopped after 10 redirects") {
		t.Fatalf("redirect loop error = %v", err)
	}
	if requests.Load() != 10 {
		t.Fatalf("requests = %d, want 10", requests.Load())
	}
}
