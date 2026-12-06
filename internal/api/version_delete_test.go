package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/domain"
	"hifihub/server/internal/node"
)

// TestDeleteVersion covers the artifact retirement path: an unreferenced version
// disappears together with its stored file and signature, a version a terminal still
// reports is refused with a localized 409, and the rows go quiet afterwards.
func TestDeleteVersion(t *testing.T) {
	base, _, dir, api := setupFullAPI(t, "dev")
	if s, b := doJSON(t, "DELETE", base+"/apps/ghost/versions/1.0/arm64", nil); s != http.StatusNotFound {
		t.Fatalf("missing app delete = %d %s", s, b)
	}
	doJSON(t, "POST", base+"/apps", map[string]any{
		"app_id": "del-app", "name": "Deletable", "category": "renderer", "origin": "self",
	})
	// An apt-style metadata row has no artifact, so it deletes cleanly first.
	s, b := doJSON(t, "POST", base+"/apps/del-app/versions", map[string]any{
		"version": "apt", "arch": "all", "format": "apt", "apt_package": "del-app",
	})
	if s != http.StatusCreated {
		t.Fatalf("add apt version: %d %s", s, b)
	}
	if s, b = doJSON(t, "DELETE", base+"/apps/del-app/versions/apt/all", nil); s != http.StatusOK {
		t.Fatalf("delete apt version: %d %s", s, b)
	}
	if got := mustJSON(t, b)["deleted"]; got != true {
		t.Fatalf("delete reply: %s", b)
	}
	if s, b = doJSON(t, "DELETE", base+"/apps/del-app/versions/apt/all", nil); s != http.StatusNotFound {
		t.Fatalf("second delete = %d %s", s, b)
	}

	// A real artifact must leave the store too, not just the catalog.
	s, b = upload(t, base, "del-app", map[string]any{
		"version": "1.0", "arch": "arm64", "format": "deb",
	}, []byte("payload"), []byte("sig-block"))
	if s != http.StatusCreated {
		t.Fatalf("upload artifact: %d %s", s, b)
	}
	v := mustJSON(t, b)
	rel, _ := v["artifact_path"].(string)
	sigRel, _ := v["signature"].(string)
	if rel == "" || sigRel == "" {
		t.Fatalf("upload recorded no artifact/signature: %s", b)
	}
	artAbs := filepath.Join(dir, "artifacts", filepath.FromSlash(rel))
	sigAbs := filepath.Join(dir, "artifacts", filepath.FromSlash(sigRel))
	if _, err := os.Stat(artAbs); err != nil {
		t.Fatalf("artifact missing before delete: %v", err)
	}

	nodeID := registerNode(t, base, "del-node")
	report := func(appID, version string) {
		t.Helper()
		apps := []domain.InstalledApp{}
		if appID != "" {
			apps = append(apps, domain.InstalledApp{AppID: appID, Version: version})
		}
		if err := api.nodes.Snapshot(nodeID, node.Snapshot{Apps: apps}); err != nil {
			t.Fatalf("snapshot: %v", err)
		}
	}
	report("del-app", "1.0")
	s, b = doJSON(t, "DELETE", base+"/apps/del-app/versions/1.0/arm64", nil)
	if s != http.StatusConflict {
		t.Fatalf("in-use delete = %d %s", s, b)
	}
	var e apiError
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatalf("decode error body: %v (%s)", err, b)
	}
	if e.Code != "apps_version_in_use" || e.MessageCode != "errors.apps_version_in_use" {
		t.Fatalf("in-use error shape: %+v", e)
	}
	if !strings.Contains(e.Detail, nodeID) {
		t.Fatalf("409 detail = %q, want the blocking node %q", e.Detail, nodeID)
	}
	if _, err := os.Stat(artAbs); err != nil {
		t.Fatalf("blocked delete removed the artifact: %v", err)
	}

	report("", "")
	if s, b := doJSON(t, "DELETE", base+"/apps/del-app/versions/1.0/arm64", nil); s != http.StatusOK {
		t.Fatalf("delete after detach: %d %s", s, b)
	}
	for _, path := range []string{artAbs, sigAbs} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s survived the delete (err=%v)", filepath.Base(path), err)
		}
	}
	_, b = doJSON(t, "GET", base+"/apps/del-app/versions", nil)
	if got := len(listOf(t, b)); got != 0 {
		t.Fatalf("versions after delete: %d (%s)", got, b)
	}
}
