package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/store"
)

func containsStr(haystack, needle string) bool { return strings.Contains(haystack, needle) }

// seedQueueAPI opens the test database, registers three tracks and submits a
// whole-table queue, returning the ids in queue order.
func seedQueueAPI(t *testing.T, base, dir, nodeID string, ids []string, position int) map[string]string {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB.Exec(`INSERT INTO mounts(id,host,share,target,created_at,kind) VALUES('qisrc','localhost','Queue','/qi',1,'local')`); err != nil {
		t.Fatal(err)
	}
	byName := map[string]string{}
	for _, id := range ids {
		if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album,year,scanned_at,decodable)
			VALUES(?,'qisrc',?,?,?,?,?,2000,1,1)`, id, "/qi/"+id+".wav", id+".wav", id, "Band", "Album"); err != nil {
			t.Fatal(err)
		}
		byName[id] = id
	}
	if s, b := doJSON(t, "PUT", base+"/nodes/"+nodeID+"/queue", map[string]any{"track_ids": ids, "position": position}); s != http.StatusOK {
		t.Fatalf("seed queue: %d %s", s, b)
	}
	return byName
}

func queueStateOf(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("queue payload: %v (%s)", err, b)
	}
	q, _ := m["queue"].(map[string]any)
	if q == nil {
		t.Fatalf("missing queue in %s", b)
	}
	return q
}

func queueStateIDs(q map[string]any) []string {
	tracks, _ := q["tracks"].([]any)
	out := make([]string, 0, len(tracks))
	for _, tr := range tracks {
		out = append(out, tr.(map[string]any)["track_id"].(string))
	}
	return out
}

func TestQueueRemoveItemAPI(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	// The disabled-ZAT branch answers before anything else touches the store.
	noZat := adminTestAPI(t)
	for _, h := range []struct {
		path string
		h    http.HandlerFunc
	}{
		{"/nodes/n1/queue/remove", noZat.removeQueueItem},
		{"/nodes/n1/queue/move", noZat.moveQueueItem},
	} {
		r := httptest.NewRequest("POST", "http://localhost/api/v1"+h.path, strings.NewReader(`{"index":0}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.h(w, r)
		if w.Code != http.StatusServiceUnavailable || !containsStr(w.Body.String(), "zat_unavailable") {
			t.Fatalf("zat disabled %s: %d %s", h.path, w.Code, w.Body.String())
		}
	}

	nodeID := registerNode(t, base, "qi-rm")
	seedQueueAPI(t, base, dir, nodeID, []string{"qa", "qb", "qc"}, 1)
	url := base + "/nodes/" + nodeID + "/queue/remove"

	// Bad JSON and a wrong content type keep their standard codes.
	if s, b := doJSON(t, "POST", url, nil); s != http.StatusBadRequest {
		t.Fatalf("missing body: %d %s", s, b)
	}
	// Out-of-range and empty-queue edits map onto the translated queue codes.
	if s, b := doJSON(t, "POST", url, map[string]any{"index": 9}); s != http.StatusBadRequest || !containsStr(string(b), "queue_index_invalid") {
		t.Fatalf("bad index: %d %s", s, b)
	}
	if s, b := doJSON(t, "POST", url, map[string]any{"index": -1}); s != http.StatusBadRequest || !containsStr(string(b), "queue_index_invalid") {
		t.Fatalf("negative index: %d %s", s, b)
	}

	// Removing the row before the cursor shifts the cursor; the response is the
	// stored queue so the panel can repaint without another poll.
	s, b := doJSON(t, "POST", url, map[string]any{"index": 0})
	if s != http.StatusOK {
		t.Fatalf("remove head: %d %s", s, b)
	}
	q := queueStateOf(t, b)
	if got := queueStateIDs(q); len(got) != 2 || got[0] != "qb" || int(q["position"].(float64)) != 0 {
		t.Fatalf("remove head state: %s", b)
	}
	if _, ok := q["mode"].(string); !ok {
		t.Fatalf("queue payload lost the mode: %s", b)
	}

	// Deleting the current track steps to its successor (session stays empty
	// here: the fake terminal is not connected, the stored queue is what
	// matters).
	if s, b = doJSON(t, "POST", url, map[string]any{"index": 0}); s != http.StatusOK {
		t.Fatalf("remove current: %d %s", s, b)
	}
	q = queueStateOf(t, b)
	if got := queueStateIDs(q); len(got) != 1 || got[0] != "qc" || int(q["position"].(float64)) != 0 {
		t.Fatalf("remove current state: %s", b)
	}

	// Emptying the queue clears it and further edits answer queue_empty.
	if s, b = doJSON(t, "POST", url, map[string]any{"index": 0}); s != http.StatusOK {
		t.Fatalf("remove last: %d %s", s, b)
	}
	if s, b = doJSON(t, "POST", url, map[string]any{"index": 0}); s != http.StatusBadRequest || !containsStr(string(b), "queue_empty") {
		t.Fatalf("remove from empty: %d %s", s, b)
	}
}

func TestQueueMoveItemAPI(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "qi-mv")
	seedQueueAPI(t, base, dir, nodeID, []string{"ma", "mb", "mc"}, 0)
	url := base + "/nodes/" + nodeID + "/queue/move"

	if s, b := doJSON(t, "POST", url, map[string]any{"from": 5, "to": 0}); s != http.StatusBadRequest || !containsStr(string(b), "queue_index_invalid") {
		t.Fatalf("bad source: %d %s", s, b)
	}
	// Destination clamps instead of failing; the cursor rides the moved track.
	s, b := doJSON(t, "POST", url, map[string]any{"from": 0, "to": 99})
	if s != http.StatusOK {
		t.Fatalf("clamped move: %d %s", s, b)
	}
	q := queueStateOf(t, b)
	if got := queueStateIDs(q); len(got) != 3 || got[0] != "mb" || got[2] != "ma" || int(q["position"].(float64)) != 2 {
		t.Fatalf("clamped move state: %s", b)
	}
	// The whole-table GET sees the same persisted order.
	if s, b = doJSON(t, "GET", base+"/nodes/"+nodeID+"/queue", nil); s != http.StatusOK {
		t.Fatalf("queue get: %d %s", s, b)
	}
	var q2 map[string]any
	if err := json.Unmarshal(b, &q2); err != nil {
		t.Fatal(err)
	}
	if got := queueStateIDs(q2); got[0] != "mb" || got[2] != "ma" {
		t.Fatalf("queue get after move: %s", b)
	}
}

// TestQueueItemEndpointsPlayScope pins the tier: the endpoints live on the play
// scope (guest phones with a grant yes, strangers no) and never widen into the
// public step endpoints or the admin-only surface.
func TestQueueItemEndpointsPlayScope(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "qi-scope")
	seedQueueAPI(t, base, dir, nodeID, []string{"sa", "sb", "sc"}, 0)

	pairingGate(a)
	c := newLANClient(t, a)
	for _, call := range []struct{ path, body string }{
		{"/nodes/" + nodeID + "/queue/remove", `{"index":2}`},
		{"/nodes/" + nodeID + "/queue/move", `{"from":0,"to":1}`},
	} {
		if w := c.call("POST", call.path, call.body); w.Code != http.StatusUnauthorized || !containsStr(w.Body.String(), "play_pairing_required") {
			t.Fatalf("unpaired POST %s: %d %s", call.path, w.Code, w.Body.String())
		}
	}
	// A cross-site fetch is refused before the scope is even consulted.
	if w := c.send("POST", "/nodes/"+nodeID+"/queue/remove", `{"index":2}`, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Site", "cross-site")
	}); w.Code != http.StatusForbidden {
		t.Fatalf("cross-site remove: %d %s", w.Code, w.Body.String())
	}
	// A paired (non-admin) phone gets the edits — and no admin surface leaks:
	// the same client still cannot clear the history.
	pairAndApprove(t, base, c)
	if w := c.call("POST", "/nodes/"+nodeID+"/queue/move", `{"from":0,"to":2}`); w.Code != http.StatusOK {
		t.Fatalf("paired move: %d %s", w.Code, w.Body.String())
	}
	if w := c.call("POST", "/nodes/"+nodeID+"/queue/remove", `{"index":2}`); w.Code != http.StatusOK {
		t.Fatalf("paired remove: %d %s", w.Code, w.Body.String())
	}
	if w := c.call("DELETE", "/history", ""); w.Code == http.StatusOK {
		t.Fatal("play grant reached the admin-only history clear")
	}
	// The administrator's loopback console keeps working through the same
	// endpoints.
	if s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/queue/remove", map[string]any{"index": 0}); s != http.StatusOK {
		t.Fatalf("admin remove: %d %s", s, b)
	}
}
