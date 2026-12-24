package api

import (
	"encoding/json"
	"reflect"
	"testing"

	"hifihub/server/internal/node"
)

// The aggregate is an administrator read: it carries the full node rows, so nothing may
// reach it without an admin session.
func TestTopologyRequiresAdmin(t *testing.T) {
	_, _, _, a := setupFullAPI(t, "enforce")
	if s := remoteGateCall(t, a, "GET", "/topology", ""); s != 401 {
		t.Fatalf("topology without an admin session: %d, want 401", s)
	}
}

func topologyNodes(t *testing.T, base string) []map[string]any {
	t.Helper()
	s, b := doJSON(t, "GET", base+"/topology", nil)
	if s != 200 {
		t.Fatalf("topology: %d %s", s, b)
	}
	root := mustJSON(t, b)
	nodes, ok := root["nodes"].([]any)
	if !ok {
		t.Fatalf("topology has no node array: %s", b)
	}
	out := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		row, ok := n.(map[string]any)
		if !ok {
			t.Fatalf("topology node is not an object: %s", b)
		}
		out = append(out, row)
	}
	if _, stamp := root["generated_at"].(float64); !stamp {
		t.Fatalf("topology needs a generation stamp: %s", b)
	}
	return out
}

func nodeByKey(rows []map[string]any, key string) map[string]any {
	for _, r := range rows {
		if r["node_id"] == key {
			return r
		}
	}
	return nil
}

// The whole point of the aggregate is that the console can stop fanning out: every row
// must say exactly what the per-node endpoints say on the same snapshot.
func TestTopologyAgreesWithPerNodeReads(t *testing.T) {
	base := setup(t, "dev")
	want := map[string][]map[string]any{}
	for _, alias := range []string{"topo-one", "topo-two"} {
		id := registerNode(t, base, alias)
		s, b := doJSON(t, "GET", base+"/nodes/"+id+"/devices", nil)
		if s != 200 {
			t.Fatalf("devices for %s: %d %s", id, s, b)
		}
		rows, _ := mustJSON(t, b)["devices"].([]any)
		devs := make([]map[string]any, 0, len(rows))
		for _, d := range rows {
			devs = append(devs, d.(map[string]any))
		}
		want[id] = devs
	}

	nodes := topologyNodes(t, base)
	for id, devs := range want {
		row := nodeByKey(nodes, id)
		if row == nil {
			t.Fatalf("node %s is missing from the aggregate: %v", id, nodes)
		}
		got, _ := row["devices"].([]any)
		items := make([]map[string]any, 0, len(got))
		for _, d := range got {
			items = append(items, d.(map[string]any))
		}
		if !reflect.DeepEqual(items, devs) {
			t.Fatalf("node %s devices differ from GET /nodes/%s/devices:\n aggregate %v\n endpoint   %v", id, id, items, devs)
		}
		// A stored row is reported even while the terminal is offline, but nothing may
		// claim it is reachable.
		for _, d := range items {
			if d["online"] != false {
				t.Fatalf("node %s output %v claims to be online without a session", id, d["hw"])
			}
		}
	}

	s, b := doJSON(t, "GET", base+"/nodes", nil)
	if s != 200 {
		t.Fatalf("nodes: %d %s", s, b)
	}
	var fleet []map[string]any
	if err := json.Unmarshal(b, &fleet); err != nil {
		t.Fatalf("fleet json: %v (%s)", err, b)
	}
	if len(fleet) != len(nodes) {
		t.Fatalf("aggregate covers %d nodes, GET /nodes covers %d", len(nodes), len(fleet))
	}
	for _, n := range fleet {
		row := nodeByKey(nodes, n["node_id"].(string))
		if row == nil {
			t.Fatalf("node %v is missing from the aggregate", n["node_id"])
		}
		for key, value := range n {
			if key == "devices" || key == "link" {
				t.Fatalf("node row must not be flattened by the aggregate: %s", key)
			}
			if !reflect.DeepEqual(row[key], value) {
				t.Fatalf("node %v field %s differs: aggregate %v, nodes %v", n["node_id"], key, row[key], value)
			}
		}
	}
}

// The aggregate is admin-tier, so it must expose the management fields the map draws and
// never the trimmed play projection. Credentials stay out of it either way.
func TestTopologyCarriesAdminFieldsAndNoSecret(t *testing.T) {
	base := setup(t, "dev")
	id := registerNode(t, base, "topo-fields")
	row := nodeByKey(topologyNodes(t, base), id)
	if row == nil {
		t.Fatal("registered node missing from the aggregate")
	}
	for _, key := range []string{"ip", "last_seen", "authorized", "group", "tags", "zat_tls_mode", "cert_fingerprint", "link"} {
		if _, ok := row[key]; !ok {
			t.Fatalf("aggregate dropped %s, which the topology needs: %v", key, row)
		}
	}
	if _, leaked := row["secret"]; leaked {
		t.Fatal("aggregate must never serialize the node secret")
	}
	link, _ := row["link"].(map[string]any)
	if link == nil || link["connected"] != false || link["playing"] != false {
		t.Fatalf("an unconnected terminal needs an idle link statement: %v", row["link"])
	}
	// The map reads its power verbs from the same live endpoint as the per-node route, so
	// an absent terminal has to be silent in both: a verb list the console cannot use
	// would be a button that fails after the confirmation.
	if got, ok := link["power"]; ok {
		t.Fatalf("a terminal with no live endpoint must not advertise verbs: %v", got)
	}
	s, b := doJSON(t, "GET", base+"/nodes/"+id+"/power", nil)
	if s != 200 {
		t.Fatalf("power capabilities: %d %s", s, b)
	}
	if acts, _ := mustJSON(t, b)["actions"].([]any); len(acts) != 0 {
		t.Fatalf("the aggregate and GET /nodes/%s/power disagree: %v", id, acts)
	}
}

// The aggregate shares deviceRows with the per-node endpoint, so the 输出设备 presentation rule
// has to hold in the map too: the local node's outputs are its own sound cards, never the
// AirPlay speakers or DLNA renderers that share node_devices with them.
func TestTopologyHidesNetworkOutputs(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	sp := apiSpeaker()
	registerSpeakers(t, a, sp)
	if err := a.nodes.SyncDevices(node.LocalNodeID, map[string]string{"hw:0,0": "Built-in DAC"}); err != nil {
		t.Fatal(err)
	}
	row := nodeByKey(topologyNodes(t, base), node.LocalNodeID)
	if row == nil {
		t.Fatalf("local node missing from the aggregate: %v", topologyNodes(t, base))
	}
	got, _ := row["devices"].([]any)
	sawCard := false
	for _, item := range got {
		d := item.(map[string]any)
		if d["hw"] == sp.ID {
			t.Fatalf("the aggregate still lists the AirPlay speaker for the local node: %v", d)
		}
		if d["hw"] == "hw:0,0" {
			sawCard = true
		}
	}
	if !sawCard {
		t.Fatalf("the aggregate dropped a local sound card: %v", got)
	}
}
