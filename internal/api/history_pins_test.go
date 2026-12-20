package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/store"
)

// seedPinHistory opens the test database and writes playback starts for the
// given track ids, standing in for real plays without wiring a terminal.
func seedPinHistory(t *testing.T, dir string, ids []string, trackIDs []string) {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().Unix()
	for i, id := range ids {
		if _, err := st.DB.Exec(`INSERT INTO play_history(id,node_id,track_id,started_at) VALUES(?,?,?,?)`,
			id, "pin-node", trackIDs[i], now-int64(i)*10); err != nil {
			t.Fatal(err)
		}
	}
}

// TestHistoryPinEndpoint walks the shortlist verb end to end on the play tier:
// both directions answer 200 and stay idempotent, the flag and the pinned-first
// order reach GET /history, and missing keys join the hide endpoint's 400s.
func TestHistoryPinEndpoint(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	seedPinHistory(t, dir, []string{"ph1", "ph2", "ph3"}, []string{"pt-a", "pt-b", "pt-a"})
	c := newLANClient(t, a) // pairing is off by default, so this client holds the play tier

	if w := c.call("POST", "/history/pin", `{"track_id":"pt-a","on":true}`); w.Code != http.StatusOK ||
		!bytes.Contains(w.Body.Bytes(), []byte(`"pinned":true`)) {
		t.Fatalf("pin: %d %s", w.Code, w.Body.String())
	}
	// A double tap is a plain 200, not a conflict.
	if w := c.call("POST", "/history/pin", `{"track_id":"pt-a","on":true}`); w.Code != http.StatusOK {
		t.Fatalf("repeat pin: %d %s", w.Code, w.Body.String())
	}
	w := c.call("GET", "/history", "")
	if w.Code != http.StatusOK {
		t.Fatalf("history: %d %s", w.Code, w.Body.String())
	}
	// pt-a owns ph1 and ph3: both lead, flagged, ahead of the unpinned ph2.
	body := w.Body.String()
	a1 := strings.Index(body, `"id":"ph1"`)
	a3 := strings.Index(body, `"id":"ph3"`)
	b2 := strings.Index(body, `"id":"ph2"`)
	if a1 < 0 || a3 < 0 || b2 < 0 || a1 > b2 || a3 > b2 {
		t.Fatalf("pinned rows did not lead GET /history: %s", body)
	}
	if n := strings.Count(body, `"pinned":true`); n != 2 {
		t.Fatalf("pinned flags = %d, want 2: %s", n, body)
	}

	// Release rides the same 200 and is idempotent on an unpinned key, too.
	if w := c.call("POST", "/history/pin", `{"track_id":"pt-a","on":false}`); w.Code != http.StatusOK ||
		!bytes.Contains(w.Body.Bytes(), []byte(`"pinned":false`)) {
		t.Fatalf("unpin: %d %s", w.Code, w.Body.String())
	}
	if w := c.call("POST", "/history/pin", `{"track_id":"pt-a","on":false}`); w.Code != http.StatusOK {
		t.Fatalf("repeat unpin: %d %s", w.Code, w.Body.String())
	}
	if w := c.call("GET", "/history?limit=1", ""); w.Code != http.StatusOK ||
		strings.Contains(w.Body.String(), `"pinned":true`) {
		t.Fatalf("pin flag survived the unpin: %d %s", w.Code, w.Body.String())
	}

	// The 400 family mirrors the hide endpoint: the validation message is
	// in-band, no new dictionary entries.
	for _, bad := range []string{`{}`, `{"track_id":"pt-a"}`, `{"on":true}`, `{"track_id":"  ","on":true}`, `{`} {
		if w := c.call("POST", "/history/pin", bad); w.Code != http.StatusBadRequest ||
			!strings.Contains(w.Body.String(), "bad_json") {
			t.Fatalf("bad body %s: %d %s", bad, w.Code, w.Body.String())
		}
	}

	// The administrator's loopback console drives the same verb.
	if s, b := doJSON(t, "POST", base+"/history/pin", map[string]any{"track_id": "pt-b", "on": true}); s != http.StatusOK ||
		!bytes.Contains(b, []byte(`"pinned":true`)) {
		t.Fatalf("admin pin: %d %s", s, b)
	}
}

// TestHistoryPinPlayTier puts the pin verb on the same side of the pairing gate
// as the hide verb: strangers are refused, a paired phone may tidy its own
// shortlist, and the tier never widens into the admin-only clear.
func TestHistoryPinPlayTier(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	seedPinHistory(t, dir, []string{"pt-h1"}, []string{"pt-t1"})
	pairingGate(a)
	c := newLANClient(t, a)
	if w := c.call("POST", "/history/pin", `{"track_id":"pt-t1","on":true}`); w.Code != http.StatusUnauthorized ||
		!bytes.Contains(w.Body.Bytes(), []byte("play_pairing_required")) {
		t.Fatalf("unpaired pin: %d %s", w.Code, w.Body.String())
	}
	// A cross-site fetch is refused before the scope is even consulted.
	if w := c.send("POST", "/history/pin", `{"track_id":"pt-t1","on":true}`, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Site", "cross-site")
	}); w.Code != http.StatusForbidden {
		t.Fatalf("cross-site pin: %d %s", w.Code, w.Body.String())
	}
	pairAndApprove(t, base, c)
	if w := c.call("POST", "/history/pin", `{"track_id":"pt-t1","on":true}`); w.Code != http.StatusOK {
		t.Fatalf("paired pin: %d %s", w.Code, w.Body.String())
	}
	// The grant buys the shortlist, not the whole-table clear.
	if w := c.call("DELETE", "/history", ""); w.Code == http.StatusOK {
		t.Fatal("play grant reached the admin-only history clear")
	}
}

// TestHistoryPinLibraryDisabled keeps the 503 guard next to the list/hide
// handlers so the three history verbs fail alike without a library.
func TestHistoryPinLibraryDisabled(t *testing.T) {
	a := &API{}
	for _, h := range []http.HandlerFunc{a.listHistory, a.hideHistory, a.setHistoryPin} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", bytes.NewReader([]byte(`{"track_id":"t1","on":true}`)))
		r.Header.Set("Content-Type", "application/json")
		h(w, r)
		if w.Code != http.StatusServiceUnavailable || !bytes.Contains(w.Body.Bytes(), []byte("library_unavailable")) {
			t.Fatalf("disabled library: %d %s", w.Code, w.Body.String())
		}
	}
}
