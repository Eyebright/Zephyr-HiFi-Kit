package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestDeleteBom covers the two delete routes themselves: the administrator gate,
// both 404 shapes, and what the version history looks like after a single drop.
func TestDeleteBom(t *testing.T) {
	base, _, _, api := setupFullAPI(t, "dev")
	for _, path := range []string{"/boms/any", "/boms/any/versions/1"} {
		if code := remoteGateCall(t, api, http.MethodDelete, path, ""); code != http.StatusUnauthorized {
			t.Fatalf("remote unauthenticated DELETE %s = %d, want 401", path, code)
		}
	}
	s, b := doJSON(t, "DELETE", base+"/boms/ghost", nil)
	if s != http.StatusNotFound {
		t.Fatalf("missing BOM delete = %d %s", s, b)
	}
	var e apiError
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatalf("decode error body: %v (%s)", err, b)
	}
	if e.Code != "bom_not_found" || e.MessageCode != "errors.bom_not_found" {
		t.Fatalf("missing BOM error shape: %+v", e)
	}
	if e.MessageParams["id"] != "ghost" {
		t.Fatalf("missing BOM params = %+v, want the id", e.MessageParams)
	}
	// A synthesized component manifest is a read-only view over the catalog: the
	// terminal's latest-manifest read answers it, but it owns no stored row, so
	// there is nothing for an operator to delete.
	if s, _ = doJSON(t, "GET", base+"/boms/component:mpd@1.0", nil); s != http.StatusOK {
		t.Fatalf("synthesized manifest read = %d, want 200", s)
	}
	if s, b = doJSON(t, "DELETE", base+"/boms/component:mpd@1.0", nil); s != http.StatusNotFound {
		t.Fatalf("synthesized manifest delete = %d %s, want 404", s, b)
	}

	seedPublishedBOM(t, base, "del-bom")
	// A second POST under the same bom_id is the draft version history holds.
	if s, b = doJSON(t, "POST", base+"/boms", map[string]any{
		"bom_id": "del-bom", "role": "renderer",
		"apps": []map[string]any{{"app_id": "testapp", "version": "1.0.0"}},
	}); s != http.StatusCreated {
		t.Fatalf("second version: %d %s", s, b)
	}
	for _, bad := range []string{"0", "-3", "abc", "1.5"} {
		if s, b = doJSON(t, "DELETE", base+"/boms/del-bom/versions/"+bad, nil); s != http.StatusBadRequest {
			t.Fatalf("version %q = %d %s, want 400", bad, s, b)
		}
	}
	if s, b = doJSON(t, "DELETE", base+"/boms/del-bom/versions/77", nil); s != http.StatusNotFound {
		t.Fatalf("absent version = %d %s, want 404", s, b)
	}
	// Nothing references either version, so the draft goes first and v1 survives.
	if s, b = doJSON(t, "DELETE", base+"/boms/del-bom/versions/2", nil); s != http.StatusOK {
		t.Fatalf("delete draft version = %d %s", s, b)
	}
	if got := mustJSON(t, b); got["deleted"] != true || got["version"] != float64(2) {
		t.Fatalf("version delete reply: %s", b)
	}
	_, hb := doJSON(t, "GET", base+"/boms/del-bom/versions", nil)
	if got := len(listOf(t, hb)); got != 1 {
		t.Fatalf("versions after the draft delete = %d, want 1 (%s)", got, hb)
	}
	if s, b = doJSON(t, "DELETE", base+"/boms/del-bom", nil); s != http.StatusOK {
		t.Fatalf("delete whole BOM = %d %s", s, b)
	}
	if got := mustJSON(t, b)["deleted"]; got != true {
		t.Fatalf("whole delete reply: %s", b)
	}
	if s, _ = doJSON(t, "GET", base+"/boms/del-bom", nil); s != http.StatusNotFound {
		t.Fatalf("latest read after whole delete = %d, want 404", s)
	}
	_, lb := doJSON(t, "GET", base+"/boms", nil)
	for _, row := range listOf(t, lb) {
		if m, ok := row.(map[string]any); ok && m["bom_id"] == "del-bom" {
			t.Fatalf("template survived the whole delete: %s", lb)
		}
	}
}

// TestDeleteBomInUse is the operator-facing half of the gate: a bound terminal, an
// unfinished install job and an open rollout each refuse the delete by name, and
// the very same request succeeds once those references are detached.
func TestDeleteBomInUse(t *testing.T) {
	base, _, _, _ := setupFullAPI(t, "dev")
	ver := seedPublishedBOM(t, base, "used-bom")
	nid := registerNode(t, base, "used-node")
	activateDevLicense(t, base, 5)
	doJSON(t, "POST", base+"/nodes/"+nid+"/authorize", nil)
	doNodeJSON(t, nid, "POST", base+"/nodes/"+nid+"/heartbeat", map[string]any{"playing": false})
	if s, b := doJSON(t, "PATCH", base+"/nodes/"+nid, map[string]any{"bom_id": "used-bom"}); s != http.StatusOK {
		t.Fatalf("bind BOM: %d %s", s, b)
	}
	// The newer draft is not what the terminal converges on, so it stays deletable
	// while the pinned version is protected.
	if s, b := doJSON(t, "POST", base+"/boms", map[string]any{
		"bom_id": "used-bom", "role": "renderer",
		"apps": []map[string]any{{"app_id": "testapp", "version": "1.0.0"}},
	}); s != http.StatusCreated {
		t.Fatalf("draft version: %d %s", s, b)
	}
	if s, b := doJSON(t, "DELETE", base+"/boms/used-bom/versions/2", nil); s != http.StatusOK {
		t.Fatalf("unreferenced version under an in-use BOM = %d %s", s, b)
	}
	assertBlocked := func(label string, body []byte, wants ...string) {
		t.Helper()
		var e apiError
		if err := json.Unmarshal(body, &e); err != nil {
			t.Fatalf("decode %s body: %v (%s)", label, err, body)
		}
		if e.Code != "bom_in_use" || e.MessageCode != "errors.bom_in_use" {
			t.Fatalf("%s error shape: %+v", label, e)
		}
		names, _ := e.MessageParams["names"].(string)
		if names == "" {
			t.Fatalf("%s must name the blocking references, got %+v", label, e)
		}
		for _, want := range wants {
			if !strings.Contains(names, want) {
				t.Fatalf("%s blockers = %q, want %q", label, names, want)
			}
		}
	}
	s, b := doJSON(t, "DELETE", base+"/boms/used-bom/versions/1", nil)
	if s != http.StatusConflict {
		t.Fatalf("pinned version delete = %d %s, want 409", s, b)
	}
	assertBlocked("pinned version", b, nid)
	if s, b = doJSON(t, "DELETE", base+"/boms/used-bom", nil); s != http.StatusConflict {
		t.Fatalf("bound BOM delete = %d %s, want 409", s, b)
	}
	assertBlocked("bound BOM", b, nid)
	// A refused delete must leave the pinned version untouched.
	_, hb := doJSON(t, "GET", base+"/boms/used-bom/versions", nil)
	if got := len(listOf(t, hb)); got != 1 {
		t.Fatalf("versions after refused deletes = %d, want 1 (%s)", got, hb)
	}

	// A staged rollout pins the same version and leaves a queued job behind.
	s, b = doJSON(t, "POST", base+"/rollouts", map[string]any{
		"name": "canary", "bom_id": "used-bom", "bom_version": ver,
		"rings": []map[string]any{{"name": "r0", "percent": 100}},
	})
	if s != http.StatusCreated {
		t.Fatalf("create rollout: %d %s", s, b)
	}
	ro := mustJSON(t, b)
	roid := ro["id"].(string)
	jid := ro["rings"].([]any)[0].(map[string]any)["jobs"].([]any)[0].(string)
	// Unbind the terminal: the rollout and its job still reference the manifest.
	if s, b = doJSON(t, "PATCH", base+"/nodes/"+nid, map[string]any{"bom_id": ""}); s != http.StatusOK {
		t.Fatalf("unbind BOM: %d %s", s, b)
	}
	if s, b = doJSON(t, "DELETE", base+"/boms/used-bom", nil); s != http.StatusConflict {
		t.Fatalf("rollout-blocked delete = %d %s, want 409", s, b)
	}
	assertBlocked("rollout and job", b, roid, jid)
	driveJobDone(t, base, jid)
	if s, b = doJSON(t, "GET", base+"/jobs/"+jid, nil); s != http.StatusOK {
		t.Fatalf("job read: %d %s", s, b)
	}
	if state := mustJSON(t, b)["state"]; state != "done" {
		t.Fatalf("job state after driving = %v, want done", state)
	}
	if s, b = doJSON(t, "DELETE", base+"/rollouts/"+roid, nil); s != http.StatusOK {
		t.Fatalf("delete rollout: %d %s", s, b)
	}
	if s, b = doJSON(t, "DELETE", base+"/boms/used-bom", nil); s != http.StatusOK {
		t.Fatalf("delete after detaching every reference = %d %s", s, b)
	}
}
