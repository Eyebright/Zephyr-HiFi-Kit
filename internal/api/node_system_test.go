package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"hifihub/server/internal/domain"
	"hifihub/server/internal/node"
)

// The system read answers for both node kinds but never pretends to be the same
// measurement: the host is sampled now, a terminal is whatever its agent last
// reported. Confusing the two is how a console ends up showing an idle machine
// beside an offline one and calling both "current".
func TestNodeSystemRead(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.nodes.EnsureLocalHost(node.LocalHostInfo{Arch: "amd64", Distro: "Debian 12", Kernel: "6.1.0", ServerVersion: "0.94"}); err != nil {
		t.Fatal(err)
	}

	status, raw := doJSON(t, "GET", base+"/nodes/"+node.LocalNodeID+"/system", nil)
	if status != http.StatusOK {
		t.Fatalf("GET host system = %d %s", status, raw)
	}
	host := mustJSON(t, raw)
	if host["source"] != "live" {
		t.Fatalf("host system source = %v, want live", host["source"])
	}
	if host["node_id"] != node.LocalNodeID {
		t.Fatalf("host system node_id = %v", host["node_id"])
	}
	// Cores and collected_at are the two fields no platform can legitimately omit:
	// runtime reports them everywhere, and a live read without a timestamp cannot
	// be judged for staleness by the console.
	if cores, _ := host["cores"].(float64); cores < 1 {
		t.Fatalf("host system cores = %v, want at least 1", host["cores"])
	}
	if at, _ := host["collected_at"].(float64); at < 1700000000 {
		t.Fatalf("host system collected_at = %v, want a real timestamp", host["collected_at"])
	}
	serverVersion, _ := host["server_version"].(string)
	agentVersion, _ := host["agent_version"].(string)
	if serverVersion == "" && agentVersion == "" {
		t.Fatalf("host system carries neither version field: %s", raw)
	}
	for _, key := range []string{"distro", "kernel", "hostname", "mem_total_mb", "uptime_sec", "cpu_percent", "load", "process"} {
		if _, ok := host[key]; !ok {
			t.Fatalf("host system is missing %q: %s", key, raw)
		}
	}
	disks, ok := host["disks"].([]any)
	if !ok {
		t.Fatalf("host system disks = %v, want an array", host["disks"])
	}
	for _, entry := range disks {
		row, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("host system disk entry = %v", entry)
		}
		// The console renders the data directory first; a reordered list would put
		// a nearly full music mount above the volume the database lives on.
		if path, _ := row["path"].(string); path == "" {
			t.Fatalf("host system disk entry has no path: %v", row)
		}
	}
	if proc, ok := host["process"].(map[string]any); !ok || proc["mem_mb"] == nil {
		t.Fatalf("host system process block = %v, want the server's own share", host["process"])
	}

	remote := registerNode(t, base, "system-remote")
	if s, b := doNodeJSON(t, remote, "POST", base+"/nodes/"+remote+"/heartbeat", map[string]any{
		"agent_version": "0.93", "cpu": 12.5, "mem_mb": 320, "temp_c": 55, "agent_cpu": 1.5, "agent_mem_mb": 24,
	}); s != 200 {
		t.Fatalf("heartbeat: %d %s", s, b)
	}
	status, raw = doJSON(t, "GET", base+"/nodes/"+remote+"/system", nil)
	if status != http.StatusOK {
		t.Fatalf("GET terminal system = %d %s", status, raw)
	}
	got := mustJSON(t, raw)
	if got["source"] != "heartbeat" {
		t.Fatalf("terminal system source = %v, want heartbeat", got["source"])
	}
	if cpu, _ := got["cpu_percent"].(float64); cpu != 12.5 {
		t.Fatalf("terminal system cpu = %v, want the reported 12.5", got["cpu_percent"])
	}
	if temp, _ := got["temp_c"].(float64); temp != 55 {
		t.Fatalf("terminal system temp = %v, want the reported 55", got["temp_c"])
	}
	// What the agent does not report, the read does not invent: cores, load,
	// uptime and the total memory are absent claims, not zeros of a measurement.
	if cores, _ := got["cores"].(float64); cores != 0 {
		t.Fatalf("terminal system cores = %v, want the zero value the agent never filled", got["cores"])
	}
	if up, _ := got["uptime_sec"].(float64); up != 0 {
		t.Fatalf("terminal system uptime = %v, want unset", got["uptime_sec"])
	}
	if at, _ := got["collected_at"].(float64); at < 1700000000 {
		t.Fatalf("terminal system collected_at = %v, want the last heartbeat time", got["collected_at"])
	}

	if s, b := doJSON(t, "GET", base+"/nodes/nope/system", nil); s != http.StatusNotFound {
		t.Fatalf("GET unknown system = %d %s, want 404", s, b)
	}
}

// The public metrics read and the play-scope node projection are the two surfaces
// a LAN client reaches without an administrator session. Neither may pick up host
// identity fields on the way to making the system card work.
func TestSystemFieldsStayOffPublicSurfaces(t *testing.T) {
	// /metrics/server sits at the root rather than under the versioned node base.
	_, root, _, a := setupFullAPI(t, "dev")
	if _, err := a.nodes.EnsureLocalHost(node.LocalHostInfo{Arch: "amd64", Distro: "Debian 12", Kernel: "6.1.0", ServerVersion: "0.94"}); err != nil {
		t.Fatal(err)
	}
	status, raw := doJSON(t, "GET", root+"/metrics/server", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /metrics/server = %d", status)
	}
	for _, leak := range []string{"hostname", "kernel", "distro", "uptime_sec", "codename", "cores", "\"load\""} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("GET /metrics/server exposes %q; host identity belongs to the admin tier", leak)
		}
	}

	// A full node row projected for a play session must lose the same fields, which
	// is why the system read is a separate endpoint rather than more columns on the
	// node the console already polls.
	view := projectNodesForPlay([]domain.Node{{
		NodeID: "agent-1", Alias: "书房", Arch: "arm64", Distro: "Debian 12", Kernel: "6.1.0",
		Status: domain.NodeOnline, CPU: 3, MemMB: 400, TempC: 51,
	}})
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"kernel", "distro", "temp_c", "cpu", "mem_mb"} {
		if strings.Contains(string(encoded), leak) {
			t.Fatalf("play-scope node view carries %q: %s", leak, encoded)
		}
	}
}
