package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/audit"
	"hifihub/server/internal/config"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/store"
	"hifihub/server/internal/update"
)

// TestUpdateFollowRoutes covers the console contract for the one-time upgrade policy:
// the status payload carries the resolved view, the three admin routes answer in it, and
// an illegal answer is refused with a translatable code rather than half-applied.
func TestUpdateFollowRoutes(t *testing.T) {
	base, _ := setupUpdate(t, offlineFeed{}, update.Options{
		Current: "0.3.0", SelfEnabled: true, FleetEnabled: true, FollowSoakHours: 24,
	})
	s, b := doJSON(t, "GET", base+"/update/status", nil)
	if s != 200 {
		t.Fatalf("status: %d %s", s, b)
	}
	var out struct {
		Server domain.ServerUpdateState `json:"server"`
		Follow domain.FollowView        `json:"follow"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Follow.Reason != "undecided" || out.Follow.Decided || !out.Follow.Enabled {
		t.Fatalf("silent deployment should ask once: %+v", out.Follow)
	}
	if out.Follow.SoakHours != 24 {
		t.Fatalf("configured window not surfaced: %+v", out.Follow)
	}
	if out.Server.AutoApply {
		t.Fatal("undecided policy reported as unattended")
	}

	s, b = doJSON(t, "POST", base+"/update/follow", map[string]any{"mode": "yolo"})
	if s != 400 || !strings.Contains(string(b), "update_follow_invalid") {
		t.Fatalf("illegal mode: %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/update/follow", map[string]any{"mode": "auto", "soak_hours": 900})
	if s != 400 || !strings.Contains(string(b), "update_follow_invalid") {
		t.Fatalf("out-of-range soak: %d %s", s, b)
	}
	// A refused answer must not leave a partially applied policy behind.
	if v := followOf(t, base); v.Mode != "notify" || v.Decided {
		t.Fatalf("rejected request changed the policy: %+v", v)
	}

	s, b = doJSON(t, "POST", base+"/update/follow", map[string]any{"mode": "auto", "soak_hours": 6})
	if s != 200 {
		t.Fatalf("follow set: %d %s", s, b)
	}
	var v domain.FollowView
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if v.Mode != "auto" || v.SoakHours != 6 || !v.Decided || v.Source != "admin" || v.Reason != "unchecked" {
		t.Fatalf("answer not recorded: %+v", v)
	}
	if st := followOf(t, base); !st.Decided || st.SoakHours != 6 {
		t.Fatalf("status did not read the recorded answer: %+v", st)
	}

	s, b = doJSON(t, "POST", base+"/update/follow/freeze", map[string]any{"frozen": true})
	if s != 200 {
		t.Fatalf("freeze: %d %s", s, b)
	}
	_ = json.Unmarshal(b, &v)
	if !v.Frozen || v.Reason != "frozen" || v.Mode != "auto" || v.FleetActive {
		t.Fatalf("freeze did not park both halves: %+v", v)
	}
	s, _ = doJSON(t, "POST", base+"/update/follow/freeze", map[string]any{"frozen": false})
	if s != 200 {
		t.Fatalf("resume: %d", s)
	}
	if v = followOf(t, base); v.Frozen || v.Mode != "auto" || v.SoakHours != 6 {
		t.Fatalf("resume lost the choice: %+v", v)
	}

	// The overview's recovery click always answers with the new policy, the number of
	// terminals it returned to the queue, and the reason the pass did not finish.
	s, b = doJSON(t, "POST", base+"/update/follow/retry", map[string]any{})
	if s != 200 {
		t.Fatalf("retry: %d %s", s, b)
	}
	var retry struct {
		Follow      domain.FollowView `json:"follow"`
		RetriedNode float64           `json:"retried_nodes"`
		Error       *string           `json:"error"`
	}
	if err := json.Unmarshal(b, &retry); err != nil {
		t.Fatal(err)
	}
	if !retry.Follow.Decided || retry.Follow.Mode != "auto" {
		t.Fatalf("retry response lost the policy: %s", b)
	}
	// A stalled pass is an answer, not an HTTP failure: the card needs the policy and the
	// count it can act on, plus the reason as a field.
	if retry.RetriedNode != 0 || retry.Error == nil {
		t.Fatalf("retry shape: %s", b)
	}

	// Pinning stops the fleet half too, which is what the console has to show.
	s, b = doJSON(t, "POST", base+"/update/follow", map[string]any{"mode": "pinned"})
	if s != 200 {
		t.Fatalf("pin: %d %s", s, b)
	}
	if v = followOf(t, base); v.Mode != "pinned" || v.FleetActive || v.Active {
		t.Fatalf("pinned policy still active: %+v", v)
	}
}

// TestUpdateFollowRoutesWithoutService pins the 503 shape when the update subsystem is
// switched off, so the card can say "not enabled" instead of failing silently.
func TestUpdateFollowRoutesWithoutService(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv := httptest.NewServer(New(config.Config{DataDir: dir}, Deps{Audit: audit.New(st)}).Handler())
	t.Cleanup(srv.Close)
	root := srv.URL + "/api/v1"
	setupTestAdmin(t, srv.URL)

	calls := []struct{ method, path string }{
		{"GET", "/update/status"},
		{"POST", "/update/follow"},
		{"POST", "/update/follow/freeze"},
		{"POST", "/update/follow/retry"},
	}
	for _, c := range calls {
		s, b := doJSON(t, c.method, root+c.path, map[string]any{})
		if s != http.StatusServiceUnavailable || !strings.Contains(string(b), "update_unavailable") {
			t.Fatalf("%s %s = %d %s", c.method, c.path, s, b)
		}
	}
}

// TestUpdateFollowRoutesAreAdminOnly keeps the policy behind the management tier: the
// update loop can restart the server, so a play-tier peer must not get to choose it.
func TestUpdateFollowRoutesAreAdminOnly(t *testing.T) {
	base, _ := setupUpdate(t, offlineFeed{}, update.Options{Current: "0.3.0", SelfEnabled: true})
	c := &http.Client{}
	for _, path := range []string{"/update/follow", "/update/follow/freeze", "/update/follow/retry"} {
		req, err := http.NewRequest("POST", base+path, strings.NewReader(`{"mode":"auto"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", strings.TrimSuffix(base, "/api/v1"))
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("sessionless client changed the upgrade policy at %s", path)
		}
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s = %d, want 401 or 403", path, resp.StatusCode)
		}
	}
}

// followOf reads the policy back out of the status endpoint, which is what the console
// polls, so every assertion here goes through the shipped payload.
func followOf(t *testing.T, base string) domain.FollowView {
	t.Helper()
	s, b := doJSON(t, "GET", base+"/update/status", nil)
	if s != 200 {
		t.Fatalf("status: %d %s", s, b)
	}
	var out struct {
		Follow domain.FollowView `json:"follow"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out.Follow
}
