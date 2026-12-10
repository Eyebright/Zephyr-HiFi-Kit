package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/library"
)

// A cleared lyric cache refills itself on the next listen, which may mean a request to a third-party
// provider. That is an administrator's decision, so both endpoints sit behind the admin gate.
func TestSettingsLyricsClearAuthentication(t *testing.T) {
	a, _, _ := maintenanceTestAPI(t)
	for _, tc := range []struct {
		name    string
		method  string
		query   string
		body    string
		handler http.HandlerFunc
	}{
		{"preview", "GET", "scope=all", "", a.settingsLyricsPreview},
		{"clear", "POST", "", `{"scope":"all","confirm":"RESET"}`, a.settingsLyricsClear},
	} {
		r := adminTestRequest(tc.method, tc.body)
		r.URL.RawQuery = tc.query
		w := httptest.NewRecorder()
		tc.handler(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s without an admin session = %d, want 401", tc.name, w.Code)
		}
	}
}

func lyricsSeedTrack(t *testing.T, st *sql.DB, target, sourceID, id, title string) {
	t.Helper()
	if _, err := st.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,album,artist,scanned_at) VALUES(?,?,?,?,?,?,?,1)`,
		id, sourceID, filepath.Join(target, id+".flac"), id+".flac", title, "Album A", "Artist A"); err != nil {
		t.Fatal(err)
	}
}

func lyricsSeedCache(t *testing.T, st *sql.DB, rows string) {
	t.Helper()
	if _, err := st.Exec(`INSERT INTO track_lyrics(track_id,source,synced,text,lines,source_mtime_ns,source_size,updated_at,provider_id,fetched_at) VALUES ` + rows); err != nil {
		t.Fatal(err)
	}
}

// The switch cannot be inferred from any count, so the stats payload carries it: a queue of pending
// lookups means something different when online fetching is off.
func TestSettingsMaintenanceReportsLyricsSwitch(t *testing.T) {
	a, _, cookie := maintenanceTestAPI(t)
	read := func() bool {
		r := adminTestRequest("GET", "")
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		a.settingsMaintenance(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("maintenance: %d %s", w.Code, w.Body.String())
		}
		var payload struct {
			LyricsOnlineEnabled bool `json:"lyrics_online_enabled"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return payload.LyricsOnlineEnabled
	}
	if read() {
		t.Fatal("a bare service reports the provider as reachable")
	}
	a.lib.SetLyricsOptions(library.LyricsOptions{Online: true})
	if !read() {
		t.Fatal("the switch did not reach the lyric card")
	}
}

// The preview counts one scope's rows and bytes; the clear takes exactly those and leaves the local
// reads alone until the operator asks for "all".
func TestSettingsLyricsPreviewAndClear(t *testing.T) {
	a, st, cookie := maintenanceTestAPI(t)
	m, err := a.lib.AddMount(library.AddMountRequest{Kind: "local", Path: t.TempDir(), Share: "test"})
	if err != nil {
		t.Fatal(err)
	}
	lyricsSeedTrack(t, st.DB, m.Target, m.ID, "t1", "Fetched")
	lyricsSeedTrack(t, st.DB, m.Target, m.ID, "t2", "Missed")
	lyricsSeedTrack(t, st.DB, m.Target, m.ID, "t3", "Tagged")
	lyricsSeedCache(t, st.DB, `('t1','lrclib',1,'words','[]',0,0,10,'lrclib',10),('t2','none',0,'','[]',0,0,10,'',10),('t3','embedded',1,'local','[]',0,0,10,'',0)`)
	preview := func(scope string) (library.LyricsClearPreview, *httptest.ResponseRecorder) {
		r := adminTestRequest("GET", "")
		r.URL.RawQuery = "scope=" + scope
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		a.settingsLyricsPreview(w, r)
		var out library.LyricsClearPreview
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("preview %s body: %s", scope, w.Body.String())
		}
		return out, w
	}
	online, w := preview("online")
	if w.Code != http.StatusOK || online.Rows != 2 || online.Bytes != 5 {
		t.Fatalf("online preview: %d rows %d bytes %d %s", online.Rows, online.Bytes, w.Code, w.Body.String())
	}
	whole, w := preview("all")
	if w.Code != http.StatusOK || whole.Rows != 3 || whole.Bytes != 10 {
		t.Fatalf("all preview: %+v %d %s", whole, w.Code, w.Body.String())
	}
	if _, w := preview("bogus"); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "lyrics_scope_invalid") {
		t.Fatalf("unknown scope: %d %s", w.Code, w.Body.String())
	}
	clear := func(body string) *httptest.ResponseRecorder {
		r := adminTestRequest("POST", body)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		a.settingsLyricsClear(w, r)
		return w
	}
	for _, body := range []string{`{"scope":"online"}`, `{"scope":"online","confirm":"CLEAN"}`} {
		if w := clear(body); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "lyrics_clear_confirmation_required") {
			t.Errorf("clear without RESET confirm: %d %s", w.Code, w.Body.String())
		}
	}
	if w := clear(`{"confirm":"RESET"}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "lyrics_scope_invalid") {
		t.Fatalf("empty scope: %d %s", w.Code, w.Body.String())
	}
	w = clear(`{"scope":"online","confirm":"RESET"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("clear online: %d %s", w.Code, w.Body.String())
	}
	var report library.LyricsClearReport
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if !report.Applied || report.Deleted != 2 || report.Freed != 5 || report.Scope != "online" {
		t.Fatalf("clear report: %+v", report)
	}
	// The tag read survives: only the fetched answers and their misses were taken back.
	var left, texts int
	if err := st.DB.QueryRow(`SELECT COUNT(*),COALESCE(SUM(LENGTH(text)),0) FROM track_lyrics`).Scan(&left, &texts); err != nil {
		t.Fatal(err)
	}
	if left != 1 || texts != 5 {
		t.Fatalf("rows after the online clear: %d %d", left, texts)
	}
	if w = clear(`{"scope":"all","confirm":"RESET"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deleted":1`) {
		t.Fatalf("clear all: %d %s", w.Code, w.Body.String())
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM track_lyrics`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("cache after the full clear: %d %v", left, err)
	}
}
