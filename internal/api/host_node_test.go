package api

import (
	"net/http"
	"testing"

	"hifihub/server/internal/node"
)

// The host row is a node the console can see but not operate through an agent: queued
// commands and job phases are carried out by a process the server's own machine does not
// run, so queuing them would leave a record that never finishes. The two read-only checks
// are the exception and are answered in-process, which is what TestHostReadOnlyCommands
// cover; a job still has nothing to fetch it.
func TestAgentOnlyEndpointsRefuseTheHostNode(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.nodes.EnsureLocalHost(node.LocalHostInfo{Arch: "amd64", ServerVersion: "0.94"}); err != nil {
		t.Fatal(err)
	}
	for _, call := range []struct {
		method, path string
		body         any
		code         string
	}{
		// An agent log only exists where an agent runs.
		{"POST", "/nodes/" + node.LocalNodeID + "/commands", map[string]any{"type": "agent-logs"}, "errors.local_node_no_agent"},
		// A package upgrade changes this machine, and the server will not do that to itself.
		{"POST", "/nodes/" + node.LocalNodeID + "/commands", map[string]any{"type": "os-upgrade", "params": map[string]any{"packages": []string{"curl"}}}, "errors.host_change_refused"},
		{"POST", "/jobs", map[string]any{"node_id": node.LocalNodeID, "bom_id": "living-airplay", "kind": "provision"}, "errors.local_node_no_agent"},
	} {
		status, raw := doJSON(t, call.method, base+call.path, call.body)
		body := mustJSON(t, raw)
		if status != http.StatusBadRequest || body["message_code"] != call.code {
			t.Fatalf("%s %s %v = %d %s, want %s", call.method, call.path, call.body, status, raw, call.code)
		}
	}
}
