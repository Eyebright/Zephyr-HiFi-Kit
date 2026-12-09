package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"hifihub/server/internal/volume"
)

// TestDiscoveredVolumesAPI covers the confirm-first flow end to end at the
// HTTP layer: discovery lists, ignore memory, restore, and the mount action
// that registers the source. A confirmed replug must not prompt again.
func TestDiscoveredVolumesAPI(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	usbDir := t.TempDir()
	ev := volume.Event{
		Kind: volume.EventAppeared, UUID: "api-usb-1", MountPoint: usbDir,
		Label: "MUSIC", FsType: "exFAT", TotalBytes: 32 << 30, Removable: true,
	}
	if _, err := a.lib.VolumeAppeared(context.Background(), ev); err != nil {
		t.Fatalf("VolumeAppeared: %v", err)
	}

	// Listed as pending with its metadata.
	s, b := doJSON(t, "GET", base+"/volumes/discoveries", nil)
	if s != http.StatusOK {
		t.Fatalf("list status %d: %s", s, b)
	}
	var list struct {
		Pending []volumeDiscoveryJSON `json:"pending"`
		Ignored []volumeDiscoveryJSON `json:"ignored"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Pending) != 1 || list.Pending[0].UUID != "api-usb-1" {
		t.Fatalf("pending = %+v", list.Pending)
	}
	if p := list.Pending[0]; p.Label != "MUSIC" || p.FsType != "exFAT" || p.TotalBytes != 32<<30 {
		t.Errorf("metadata not forwarded: %+v", p)
	}
	if len(list.Ignored) != 0 {
		t.Fatalf("ignored = %+v", list.Ignored)
	}

	// Ignoring moves the row and silences a mount attempt on it.
	if s, b = doJSON(t, "POST", base+"/volumes/api-usb-1/ignore", nil); s != http.StatusOK {
		t.Fatalf("ignore status %d: %s", s, b)
	}
	if s, b = doJSON(t, "POST", base+"/volumes/api-usb-1/mount", nil); s != http.StatusConflict {
		t.Fatalf("mount-on-ignored status %d: %s", s, b)
	}
	if code := apiErrorCode(t, b); code != "volume_ignored" {
		t.Errorf("mount-on-ignored code = %q", code)
	}

	// Restoring the prompt makes it pending again, then confirming registers
	// the source and clears the discovery row.
	if s, b = doJSON(t, "POST", base+"/volumes/api-usb-1/unignore", nil); s != http.StatusOK {
		t.Fatalf("unignore status %d: %s", s, b)
	}
	if s, b = doJSON(t, "POST", base+"/volumes/api-usb-1/mount", nil); s != http.StatusOK {
		t.Fatalf("mount status %d: %s", s, b)
	}
	var src struct {
		ID         string `json:"id"`
		VolumeUUID string `json:"volume_uuid"`
	}
	if err := json.Unmarshal(b, &src); err != nil || src.VolumeUUID != "api-usb-1" || src.ID == "" {
		t.Fatalf("mount result = %s (err %v)", b, err)
	}
	s, b = doJSON(t, "GET", base+"/volumes/discoveries", nil)
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Pending) != 0 || len(list.Ignored) != 0 {
		t.Fatalf("discoveries after confirm = %+v", b)
	}

	// A replug of the confirmed volume is silent: no new discovery row, and the
	// existing source is brought back online.
	if _, err := a.lib.VolumeAppeared(context.Background(), ev); err != nil {
		t.Fatalf("replug VolumeAppeared: %v", err)
	}
	if s, b = doJSON(t, "GET", base+"/volumes/discoveries", nil); s != http.StatusOK {
		t.Fatalf("list status %d: %s", s, b)
	}
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Pending) != 0 {
		t.Errorf("confirmed replug prompted again: %+v", list.Pending)
	}

	// Unknown UUIDs answer 404, not 500.
	if s, b = doJSON(t, "POST", base+"/volumes/ghost-uuid/mount", nil); s != http.StatusNotFound {
		t.Fatalf("mount unknown status %d: %s", s, b)
	}
	if code := apiErrorCode(t, b); code != "volume_discovery_not_found" {
		t.Errorf("mount unknown code = %q", code)
	}
	if s, b = doJSON(t, "POST", base+"/volumes/ghost-uuid/ignore", nil); s != http.StatusNotFound {
		t.Fatalf("ignore unknown status %d: %s", s, b)
	}
	if s, b = doJSON(t, "POST", base+"/volumes/ghost-uuid/unignore", nil); s != http.StatusNotFound {
		t.Fatalf("unignore unknown status %d: %s", s, b)
	}
}

type volumeDiscoveryJSON struct {
	UUID       string `json:"uuid"`
	MountPoint string `json:"mount_point"`
	Label      string `json:"label"`
	FsType     string `json:"fs_type"`
	TotalBytes int64  `json:"total_bytes"`
	State      string `json:"state"`
	Online     bool   `json:"online"`
}

// apiErrorCode reads the stable error code out of an API error envelope.
func apiErrorCode(t *testing.T, body []byte) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("error envelope not JSON: %s", body)
	}
	code, _ := m["code"].(string)
	return code
}
