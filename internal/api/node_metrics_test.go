package api

import (
	"encoding/json"
	"testing"
)

// GET /api/v1/nodes/{id}/metrics returns the heartbeat-sampled history the console
// plots, under the admin scope.
func TestNodeMetricsHistoryEndpoint(t *testing.T) {
	base := setup(t, "dev")
	nodeID := registerNode(t, base, "metric-node")

	if s, b := doNodeJSON(t, nodeID, "POST", base+"/nodes/"+nodeID+"/heartbeat",
		map[string]any{"cpu": 12.5, "temp_c": 61.0, "mem_mb": 300}); s != 200 {
		t.Fatalf("heartbeat: %d %s", s, b)
	}

	s, b := doJSON(t, "GET", base+"/nodes/"+nodeID+"/metrics/history", nil)
	if s != 200 {
		t.Fatalf("metrics history: %d %s", s, b)
	}
	var out []map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatal("no metrics samples returned")
	}
	last := out[len(out)-1]
	if last["temp_c"] != 61.0 || last["cpu"] != 12.5 {
		t.Fatalf("sample values not surfaced: %v", last)
	}
}
