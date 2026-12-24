package api

import (
	"bytes"
	"net/http"
	"testing"
)

// TestHistoryHideAndClearEndpoints pins the history management tier split: the
// cosmetic hide rides the play grant, the clear button stays behind the admin
// session, and both are idempotent no-ops on an empty library instead of 404s.
func TestHistoryHideAndClearEndpoints(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	c := newLANClient(t, a) // pairing is off by default, so this client holds the play tier

	if w := c.call("GET", "/history", ""); w.Code != http.StatusOK {
		t.Fatalf("play-tier GET /history: %d %s", w.Code, w.Body.String())
	}
	for i := 0; i < 2; i++ {
		w := c.call("POST", "/history/hide", `{"ids":["h-unknown"]}`)
		if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"hidden":0`)) {
			t.Fatalf("hide unknown id round %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	if w := c.call("POST", "/history/hide", `{"ids":[]}`); w.Code != http.StatusBadRequest ||
		!bytes.Contains(w.Body.Bytes(), []byte("ids_required")) {
		t.Fatalf("empty ids: %d %s", w.Code, w.Body.String())
	}

	// The play tier may tidy its lists but never empties them for everybody.
	if w := c.call("DELETE", "/history", ""); w.Code == http.StatusOK {
		t.Fatalf("play-tier DELETE /history was allowed")
	}

	// Loopback admin clears, and a repeat clear is an idempotent hidden=0.
	if status, body := doJSON(t, "DELETE", base+"/history", nil); status != http.StatusOK ||
		!bytes.Contains(body, []byte(`"hidden":0`)) {
		t.Fatalf("admin clear on empty history: %d %s", status, body)
	}
	if status, body := doJSON(t, "DELETE", base+"/history", nil); status != http.StatusOK ||
		!bytes.Contains(body, []byte(`"hidden":0`)) {
		t.Fatalf("repeat admin clear: %d %s", status, body)
	}
}
