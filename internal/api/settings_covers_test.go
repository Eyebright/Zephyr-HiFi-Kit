package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/library"
)

// The cover fill endpoints sit behind the same admin gate as the other maintenance writes, and the
// reset demands a RESET confirm so an operator cannot accidentally clear the online pictures.
func TestSettingsCoverFillAuthentication(t *testing.T) {
	a, _, _ := maintenanceTestAPI(t)
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		method  string
	}{
		{"fill", a.settingsCoverFillRun, "POST"},
		{"preview", a.settingsCoverFillPreview, "GET"},
		{"reset", a.settingsCoverFillReset, "POST"},
	} {
		w := httptest.NewRecorder()
		tc.handler(w, adminTestRequest(tc.method, `{}`))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s without an admin session = %d, want 401", tc.name, w.Code)
		}
	}
}

// The preview is read-only: it counts what a rollback would touch without writing anything, so an
// operator can decide before confirming.
func TestSettingsCoverFillPreview(t *testing.T) {
	a, st, cookie := maintenanceTestAPI(t)
	m, err := a.lib.AddMount(library.AddMountRequest{Kind: "local", Path: t.TempDir(), Share: "test"})
	if err != nil {
		t.Fatal(err)
	}
	// Insert an album with an online cover so the preview has something to count.
	if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,album,artist,cover_hash,scanned_at) VALUES('t1',?,?,'file.flac','Title','Album A','Artist A','hash-1',1)`, m.ID, filepath.Join(m.Target, "file.flac")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO cover_provenance(hash,source,fetched_at) VALUES('hash-1','caa-release',1)`); err != nil {
		t.Fatal(err)
	}
	r := adminTestRequest("GET", "")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	a.settingsCoverFillPreview(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body.String())
	}
	var preview struct {
		Albums int64 `json:"albums"`
		Images int64 `json:"images"`
		Kept   int64 `json:"kept"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Albums != 1 {
		t.Fatalf("preview albums = %d, want 1", preview.Albums)
	}
	if preview.Images != 1 {
		t.Fatalf("preview images = %d, want 1", preview.Images)
	}
}

// The reset demands a RESET confirm; anything else is refused so a stray POST cannot clear pictures.
func TestSettingsCoverFillResetRequiresConfirm(t *testing.T) {
	a, _, cookie := maintenanceTestAPI(t)
	for _, body := range []string{`{}`, `{"confirm":"wrong"}`} {
		r := adminTestRequest("POST", body)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		a.settingsCoverFillReset(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("reset without RESET confirm: %d %s", w.Code, w.Body.String())
		}
	}
}

// The fill endpoint enqueues every album still missing a picture and returns the queue state after
// the hand-off, so the page can show what was accepted without a second request.
func TestSettingsCoverFillRun(t *testing.T) {
	a, st, cookie := maintenanceTestAPI(t)
	m, err := a.lib.AddMount(library.AddMountRequest{Kind: "local", Path: t.TempDir(), Share: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,album,artist,scanned_at) VALUES('t1',?,?,'file.flac','Title','Album A','Artist A',1)`, m.ID, filepath.Join(m.Target, "file.flac")); err != nil {
		t.Fatal(err)
	}
	r := adminTestRequest("POST", `{}`)
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	a.settingsCoverFillRun(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("fill: %d %s", w.Code, w.Body.String())
	}
	var result struct {
		Enqueued int `json:"enqueued"`
		Status   struct {
			Missing int64 `json:"albums_missing"`
			Queued  int64 `json:"queued"`
		} `json:"status"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Enqueued < 1 {
		t.Fatalf("fill enqueued = %d, want at least 1", result.Enqueued)
	}
	if !strings.Contains(w.Body.String(), `"status"`) {
		t.Fatalf("fill did not return the queue status: %s", w.Body.String())
	}
}
