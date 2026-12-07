package api

import (
	"net/http"
	"testing"

	"hifihub/server/internal/node"
)

// The read is a capability list, not stored configuration, so an unknown verb is
// refused by the whitelist before any machine is asked to do anything, and a node
// that is simply not connected reports that instead of a bad request — the console
// can then re-read the capabilities rather than mark the action invalid.
func TestNodePowerRoutes(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.nodes.EnsureLocalHost(node.LocalHostInfo{Arch: "amd64", ServerVersion: "0.94"}); err != nil {
		t.Fatal(err)
	}
	status, raw := doJSON(t, "GET", base+"/nodes/"+node.LocalNodeID+"/power", nil)
	if status != http.StatusOK {
		t.Fatalf("GET power = %d %s", status, raw)
	}
	body := mustJSON(t, raw)
	actions, ok := body["actions"].([]any)
	if !ok {
		t.Fatalf("power capabilities = %s, want an actions list", raw)
	}
	for _, act := range actions {
		if act != "reboot" && act != "shutdown" && act != "suspend" {
			t.Fatalf("capabilities offered a verb outside the protocol: %v", actions)
		}
	}

	offline := registerNode(t, base, "power-offline")
	for _, call := range []struct {
		nodeID, action string
		wantStatus     int
		wantCode       string
	}{
		{node.LocalNodeID, "hibernate", http.StatusBadRequest, "errors.power_action_invalid"},
		{offline, "reboot", http.StatusConflict, "errors.zat_not_connected"},
	} {
		status, raw := doJSON(t, "POST", base+"/nodes/"+call.nodeID+"/power", map[string]any{"action": call.action})
		got := mustJSON(t, raw)
		if status != call.wantStatus || got["message_code"] != call.wantCode {
			t.Fatalf("POST power %s/%s = %d %s, want %d %s",
				call.nodeID, call.action, status, raw, call.wantStatus, call.wantCode)
		}
	}
}
