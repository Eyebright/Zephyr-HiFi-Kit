package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestMountIgnoreDirsAPIContract holds the settings page's write path for the directory
// exclusion list: it is readable on every mount view, an omitted field on a PATCH keeps
// the stored list, and an explicit empty one clears it — the two have to stay distinct or
// the page cannot offer "stop ignoring anything". A refused entry answers through the
// error dictionary and writes nothing.
func TestMountIgnoreDirsAPIContract(t *testing.T) {
	base := setup(t, "dev")
	status, body := doJSON(t, "POST", base+"/mounts", map[string]any{
		"kind": "local", "path": t.TempDir(), "ignore_dirs": " Sample \n音乐/Samples\nSample\n",
	})
	if status != http.StatusCreated {
		t.Fatalf("add source with an exclusion list: %d %s", status, body)
	}
	created := mustJSON(t, body)
	id := created["id"].(string)
	if created["ignore_dirs"] != "Sample\n音乐/Samples" {
		t.Fatalf("list not normalized on add: %s", body)
	}
	status, body = doJSON(t, "GET", base+"/mounts/"+id, nil)
	if status != http.StatusOK {
		t.Fatalf("get source: %d %s", status, body)
	}
	if one := mustJSON(t, body); one["ignore_dirs"] != "Sample\n音乐/Samples" {
		t.Fatalf("detail does not return the list: %s", body)
	}
	status, body = doJSON(t, "GET", base+"/mounts", nil)
	if status != http.StatusOK {
		t.Fatalf("list sources: %d %s", status, body)
	}
	var listed []map[string]any
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0]["ignore_dirs"] != "Sample\n音乐/Samples" {
		t.Fatalf("the list drops the field: %s", body)
	}
	// Renaming says nothing about exclusions, so it must not clear them.
	status, body = doJSON(t, "PATCH", base+"/mounts/"+id, map[string]any{"kind": "local", "share": "renamed"})
	if status != http.StatusOK {
		t.Fatalf("rename source: %d %s", status, body)
	}
	if one := mustJSON(t, body); one["ignore_dirs"] != "Sample\n音乐/Samples" {
		t.Fatalf("an omitted list was reset: %s", body)
	}
	for _, bad := range []string{"../Secret", "/srv/music", "C:/Music", "."} {
		status, body = doJSON(t, "PATCH", base+"/mounts/"+id, map[string]any{"kind": "local", "ignore_dirs": bad})
		one := mustJSON(t, body)
		if status != http.StatusBadRequest || one["message_code"] != "errors.ignore_dirs_invalid" {
			t.Fatalf("accepted %q with %d %s", bad, status, body)
		}
	}
	status, body = doJSON(t, "GET", base+"/mounts/"+id, nil)
	if status != http.StatusOK {
		t.Fatalf("read after rejections: %d %s", status, body)
	}
	if one := mustJSON(t, body); one["ignore_dirs"] != "Sample\n音乐/Samples" {
		t.Fatalf("a refused write changed the list: %s", body)
	}
	status, body = doJSON(t, "PATCH", base+"/mounts/"+id, map[string]any{"kind": "local", "ignore_dirs": "  \n "})
	if status != http.StatusOK {
		t.Fatalf("clear the list: %d %s", status, body)
	}
	if one := mustJSON(t, body); one["ignore_dirs"] != "" {
		t.Fatalf("blank list not stored as empty: %s", body)
	}
	// An added source says nothing about exclusions and gets none, so the walk behaves
	// exactly as it did before the column existed.
	status, body = doJSON(t, "POST", base+"/mounts", map[string]any{"kind": "local", "path": t.TempDir()})
	if status != http.StatusCreated {
		t.Fatalf("add source without a list: %d %s", status, body)
	}
	if fresh := mustJSON(t, body); fresh["ignore_dirs"] != "" {
		t.Fatalf("new source starts with %q", fresh["ignore_dirs"])
	}
}
