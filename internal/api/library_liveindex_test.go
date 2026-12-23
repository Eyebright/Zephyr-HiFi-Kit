package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestLibraryLiveIndexEndpoint pins the request surface of on-demand live
// indexing: playScope access, JSON decoding, required source_id, 404 for
// unknown sources, and the stable live_index_unsupported code for source kinds
// that must not index live entries (local, SMB, WebDAV). The probing, walking
// and commit behaviour lives in internal/library/liveindex_test.go.
func TestLibraryLiveIndexEndpoint(t *testing.T) {
	base := setup(t, "dev")
	if status, body := doJSON(t, "POST", base+"/library/live/index", nil); status != http.StatusBadRequest || !jsonHasCode(body, "bad_json") {
		t.Fatalf("empty body: %d %s", status, body)
	}
	if status, body := doJSON(t, "POST", base+"/library/live/index", map[string]any{}); status != http.StatusBadRequest || !jsonHasCode(body, "bad_request") {
		t.Fatalf("missing source_id: %d %s", status, body)
	}
	if status, _ := doJSON(t, "POST", base+"/library/live/index", map[string]any{
		"source_id": "does-not-exist", "paths": []string{"a.flac"},
	}); status != http.StatusNotFound {
		t.Fatalf("unknown source: %d", status)
	}
	status, body := doJSON(t, "POST", base+"/mounts", map[string]any{"kind": "local", "path": t.TempDir()})
	if status != http.StatusOK && status != http.StatusCreated {
		t.Fatalf("add local mount: %d %s", status, body)
	}
	var mount struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &mount); err != nil || mount.ID == "" {
		t.Fatalf("mount id: %v %s", err, body)
	}
	status, body = doJSON(t, "POST", base+"/library/live/index", map[string]any{
		"source_id": mount.ID, "paths": []string{"a.flac"},
	})
	if status != http.StatusBadRequest || !jsonHasCode(body, "live_index_unsupported") {
		t.Fatalf("local source must answer live_index_unsupported: %d %s", status, body)
	}
	status, body = doJSON(t, "POST", base+"/library/live/index", map[string]any{
		"source_id": mount.ID, "directories": []string{"sub"},
	})
	if status != http.StatusBadRequest || !jsonHasCode(body, "live_index_unsupported") {
		t.Fatalf("directory selection on local source: %d %s", status, body)
	}
}
