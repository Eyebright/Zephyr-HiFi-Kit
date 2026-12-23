package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"hifihub/server/internal/store"
)

// scansTestMount inserts a bare mounts row so a test controls id, display name
// columns and status without going through the admin add/mount flow.
func scansTestMount(t *testing.T, dir, id, share, target, label, status string) {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB.Exec(`INSERT INTO mounts(id,host,share,target,created_at,kind,label,status)
		VALUES(?,'',?,?,1,'local',?,?)`, id, share, target, label, status); err != nil {
		t.Fatal(err)
	}
}

func scansTestRead(t *testing.T, base string) []map[string]any {
	t.Helper()
	status, body := doJSON(t, "GET", base+"/library/scans", nil)
	if status != http.StatusOK {
		t.Fatalf("library scans: %d %s", status, body)
	}
	page := mustJSON(t, body)
	raw, ok := page["scans"].([]any)
	if !ok {
		t.Fatalf("scans must be an array even when idle: %s", body)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		out = append(out, item.(map[string]any))
	}
	return out
}

// An idle server answers an empty list with live-poll cache headers: the banner
// polls every few seconds and a cached body would freeze a running scan out.
func TestLibraryScansIdleIsEmpty(t *testing.T) {
	base := setup(t, "dev")
	scans := scansTestRead(t, base)
	if len(scans) != 0 {
		t.Fatalf("idle server listed scans: %+v", scans)
	}
	resp, err := http.Get(base + "/library/scans")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache header: %q, want no-store", got)
	}
}

// Running scans are listed sorted by source id with their display name: the
// label wins over the share, and the share wins over an empty label.
func TestLibraryScansListsRunningWithNames(t *testing.T) {
	base, _, dir, api := setupFullAPI(t, "dev")
	scansTestMount(t, dir, "scan-b", "乙盘", filepath.Join(dir, "b"), "", "mounted")
	scansTestMount(t, dir, "scan-a", "共享甲", filepath.Join(dir, "a"), "甲标签", "mounted")
	if !api.lib.MarkScanStarted("scan-b") || !api.lib.MarkScanStarted("scan-a") {
		t.Fatal("could not claim the scan slots")
	}
	t.Cleanup(func() { api.lib.FinishScan("scan-a"); api.lib.FinishScan("scan-b") })
	scans := scansTestRead(t, base)
	if len(scans) != 2 {
		t.Fatalf("want both running scans, got %+v", scans)
	}
	first, second := scans[0], scans[1]
	if first["source_id"] != "scan-a" || first["name"] != "甲标签" || first["phase"] != "starting" ||
		second["source_id"] != "scan-b" || second["name"] != "乙盘" || second["phase"] != "starting" {
		t.Fatalf("scan list: %+v", scans)
	}
	for _, s := range scans {
		if s["running"] != nil {
			t.Fatalf("the play-tier list only carries live scans, no running flag: %+v", s)
		}
		if started, _ := s["started_at"].(float64); started <= 0 {
			t.Fatalf("started_at must be set: %+v", s)
		}
	}
}

// A finished scan drops off the list, but a failure lingers long enough for the
// banner to show what broke: the error phase reaches play-tier users who never
// see the admin scan route.
func TestLibraryScansDoneDroppedErrorLingers(t *testing.T) {
	base, _, dir, api := setupFullAPI(t, "dev")
	doneDir := t.TempDir()
	scansTestMount(t, dir, "scan-done", "完成盘", doneDir, "", "mounted")
	scansTestMount(t, dir, "scan-err", "坏盘", filepath.Join(dir, "missing"), "", "unmounted")
	if _, err := api.lib.ScanChanges(context.Background(), "scan-done", false); err != nil {
		t.Fatalf("scan of an empty local source: %v", err)
	}
	if _, err := api.lib.ScanChanges(context.Background(), "scan-err", false); err == nil {
		t.Fatal("scanning an unmounted source must fail")
	}
	scans := scansTestRead(t, base)
	if len(scans) != 1 {
		t.Fatalf("done scan must drop off, error scan must linger: %+v", scans)
	}
	entry := scans[0]
	if entry["source_id"] != "scan-err" || entry["name"] != "坏盘" || entry["phase"] != "error" {
		t.Fatalf("lingering failure: %+v", entry)
	}
	if msg, _ := entry["error"].(string); msg == "" {
		t.Fatalf("the failure must carry its message: %+v", entry)
	}
}

// The route is playScope: a remote client without a session is refused, and a
// server built without a library answers the shared 503 guard.
func TestLibraryScansScopeAndDisabledLibrary(t *testing.T) {
	_, _, _, api := setupFullAPI(t, "dev")
	if code := remoteGateCall(t, api, "GET", "/library/scans", ""); code != http.StatusUnauthorized {
		t.Fatalf("remote unauthenticated scan read: %d, want 401", code)
	}
	empty := &API{}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	empty.libraryScans(w, r)
	if w.Code != http.StatusServiceUnavailable || !bytes.Contains(w.Body.Bytes(), []byte("library_unavailable")) {
		t.Fatalf("disabled library: %d %s", w.Code, w.Body.String())
	}
}
