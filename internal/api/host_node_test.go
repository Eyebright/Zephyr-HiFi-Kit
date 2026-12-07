package api

import (
	"net/http"
	"testing"

	"hifihub/server/internal/node"
)

// The host row is a node the console can see but not operate: every command type
// and every job phase is carried out by an agent, and the server's own machine
// runs none. Queuing work for it would leave a record that never finishes.
func TestAgentOnlyEndpointsRefuseTheHostNode(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.nodes.EnsureLocalHost(node.LocalHostInfo{Arch: "amd64", ServerVersion: "0.94"}); err != nil {
		t.Fatal(err)
	}
	for _, call := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/nodes/" + node.LocalNodeID + "/commands", map[string]any{"type": "os-check"}},
		{"POST", "/jobs", map[string]any{"node_id": node.LocalNodeID, "bom_id": "living-airplay", "kind": "provision"}},
	} {
		status, raw := doJSON(t, call.method, base+call.path, call.body)
		body := mustJSON(t, raw)
		if status != http.StatusBadRequest || body["message_code"] != "errors.local_node_no_agent" {
			t.Fatalf("%s %s = %d %s, want the no-agent refusal", call.method, call.path, status, raw)
		}
	}
}
