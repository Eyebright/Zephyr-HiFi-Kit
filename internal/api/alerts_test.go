package api

import (
	"encoding/json"
	"testing"
)

// alertsOf returns the alerts matching a kind and, when given, a node.
func alertsOf(t *testing.T, url string, kind string, nodeID string) []map[string]any {
	t.Helper()
	s, b := doJSON(t, "GET", url, nil)
	if s != 200 {
		t.Fatalf("list %s: %d %s", url, s, b)
	}
	var list []map[string]any
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	out := []map[string]any{}
	for _, a := range list {
		if a["kind"] == kind && (nodeID == "" || a["node_id"] == nodeID) {
			out = append(out, a)
		}
	}
	return out
}

func scanAlerts(t *testing.T, base string) {
	t.Helper()
	if s, b := doJSON(t, "POST", base+"/alerts/scan", nil); s != 200 {
		t.Fatalf("scan: %d %s", s, b)
	}
}

// fireRebootAlert makes one node report a pending reboot and scans it in.
func fireRebootAlert(t *testing.T, base, nodeID string) string {
	t.Helper()
	s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/commands", map[string]any{"type": "os-check"})
	if s != 201 && s != 200 {
		t.Fatalf("os-check command: %d %s", s, b)
	}
	cid := mustJSON(t, b)["id"].(string)
	if s, b := doNodeJSON(t, nodeID, "POST", base+"/commands/"+cid+"/result",
		map[string]any{"status": "ok", "data": map[string]any{"reboot_required": true}}); s != 200 {
		t.Fatalf("command result: %d %s", s, b)
	}
	scanAlerts(t, base)
	list := alertsOf(t, base+"/alerts?status=open", "reboot_required", nodeID)
	if len(list) != 1 {
		t.Fatalf("open reboot alerts for %s = %d, want 1", nodeID, len(list))
	}
	return list[0]["id"].(string)
}

// TestAlertAckSilencesTheSameKey mirrors what the alert drawer does: acknowledge
// an entry, let the background scan run, and expect the entry to stay
// acknowledged instead of reappearing as a fresh unhandled alert.
func TestAlertAckSilencesTheSameKey(t *testing.T) {
	base := setup(t, "dev")
	nodeID := registerNode(t, base, "silence-node")
	activateDevLicense(t, base, 5)
	if s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/authorize", nil); s != 200 {
		t.Fatalf("authorize: %d %s", s, b)
	}

	id := fireRebootAlert(t, base, nodeID)
	if s, b := doJSON(t, "POST", base+"/alerts/"+id+"/ack", nil); s != 200 {
		t.Fatalf("ack: %d %s", s, b)
	} else if got := mustJSON(t, b)["status"]; got != "ack" {
		t.Fatalf("ack response status = %v, want ack", got)
	}

	for i := 0; i < 3; i++ {
		scanAlerts(t, base)
	}
	if list := alertsOf(t, base+"/alerts?status=open", "reboot_required", ""); len(list) != 0 {
		t.Fatalf("open reboot alerts after ack = %d, want the 24h window to hold", len(list))
	}
	kept := alertsOf(t, base+"/alerts?status=ack", "reboot_required", "")
	if len(kept) != 1 || kept[0]["id"] != id {
		t.Fatalf("acked reboot alerts = %+v, want the acknowledged entry kept", kept)
	}

	// Resolving the entry ends the window, so the still-pending reboot is a new alert.
	if s, b := doJSON(t, "POST", base+"/alerts/"+id+"/resolve", nil); s != 200 {
		t.Fatalf("resolve: %d %s", s, b)
	}
	scanAlerts(t, base)
	fresh := alertsOf(t, base+"/alerts?status=open", "reboot_required", "")
	if len(fresh) != 1 || fresh[0]["id"] == id {
		t.Fatalf("open reboot alerts after resolve = %+v, want one new entry", fresh)
	}
	if list := alertsOf(t, base+"/alerts?status=resolved", "reboot_required", ""); len(list) != 1 {
		t.Fatalf("resolved reboot alerts = %d, want the resolved entry kept", len(list))
	}
}

// TestAlertAckLeavesOtherNodesAlone checks the silence key includes the node: a
// second terminal with the same pending reboot must still reach the operator.
func TestAlertAckLeavesOtherNodesAlone(t *testing.T) {
	base := setup(t, "dev")
	quiet := registerNode(t, base, "silence-quiet")
	loud := registerNode(t, base, "silence-loud")
	activateDevLicense(t, base, 5)
	for _, id := range []string{quiet, loud} {
		if s, b := doJSON(t, "POST", base+"/nodes/"+id+"/authorize", nil); s != 200 {
			t.Fatalf("authorize %s: %d %s", id, s, b)
		}
	}

	first := fireRebootAlert(t, base, quiet)
	second := fireRebootAlert(t, base, loud)
	if len(alertsOf(t, base+"/alerts?status=open", "reboot_required", "")) != 2 {
		t.Fatal("both nodes should have an open reboot alert before the acknowledgement")
	}
	if s, b := doJSON(t, "POST", base+"/alerts/"+first+"/ack", nil); s != 200 {
		t.Fatalf("ack: %d %s", s, b)
	}

	scanAlerts(t, base)
	open := alertsOf(t, base+"/alerts?status=open", "reboot_required", "")
	if len(open) != 1 || open[0]["id"] != second {
		t.Fatalf("open reboot alerts = %+v, want only the unacknowledged node %s", open, second)
	}
}
