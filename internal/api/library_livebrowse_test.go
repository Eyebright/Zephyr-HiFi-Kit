package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestLibraryLiveBrowseEndpoint pins the request surface of the live folder
// endpoint: playScope access, the required source_id, 404 for unknown sources,
// and the stable live_browse_unsupported code for kinds that keep their folder
// view on the index (local, SMB). The paging and join behaviour lives in
// internal/library/livebrowse_test.go where a fake client can be injected.
func TestLibraryLiveBrowseEndpoint(t *testing.T) {
	base := setup(t, "dev")
	if status, body := doJSON(t, "GET", base+"/library/browse/live", nil); status != http.StatusBadRequest || !jsonHasCode(body, "bad_request") {
		t.Fatalf("missing source_id: %d %s", status, body)
	}
	if status, _ := doJSON(t, "GET", base+"/library/browse/live?source_id=does-not-exist", nil); status != http.StatusNotFound {
		t.Fatalf("unknown source: %d", status)
	}
	if status, _ := doJSON(t, "GET", base+"/library/browse/live?source_id=x&offset=-1", nil); status != http.StatusBadRequest {
		t.Fatalf("negative offset: %d", status)
	}
	if status, _ := doJSON(t, "GET", base+"/library/browse/live?source_id=x&page_size=5000", nil); status != http.StatusBadRequest {
		t.Fatalf("oversized page_size: %d", status)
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
	status, body = doJSON(t, "GET", base+"/library/browse/live?source_id="+mount.ID, nil)
	if status != http.StatusBadRequest || !jsonHasCode(body, "live_browse_unsupported") {
		t.Fatalf("local source must answer live_browse_unsupported: %d %s", status, body)
	}
}

func jsonHasCode(body []byte, code string) bool {
	var v map[string]any
	if err := json.Unmarshal(body, &v); err != nil {
		return false
	}
	return v["code"] == code
}
