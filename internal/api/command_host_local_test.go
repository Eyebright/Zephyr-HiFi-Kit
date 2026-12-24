package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/node"
)

// The host's read-only checks are answered by the server process itself and land in the
// same rows an agent's report would fill, so the drawers do not branch on node kind. What
// they may not do is invent an answer: a measurement that could not be taken leaves the
// stored state where it was.
func TestHostNetdiagRunsInProcess(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.nodes.EnsureLocalHost(node.LocalHostInfo{Arch: "amd64", Distro: "Debian 12", Kernel: "6.1.0", ServerVersion: "0.94"}); err != nil {
		t.Fatal(err)
	}
	id := node.LocalNodeID

	status, raw := doJSON(t, "POST", base+"/nodes/"+id+"/commands", map[string]any{"type": "netdiag", "params": map[string]any{}})
	if status != http.StatusCreated {
		t.Fatalf("POST host netdiag = %d %s, want 201", status, raw)
	}
	cmd := mustJSON(t, raw)
	cmdID, _ := cmd["id"].(string)
	if cmdID == "" {
		t.Fatalf("queued host command has no id: %s", raw)
	}
	if cmd["status"] != "pending" {
		t.Fatalf("host command status = %v, want pending so the drawer waits", cmd["status"])
	}

	c := awaitCommand(t, base, id, cmdID)
	if c["result_status"] != "ok" {
		t.Fatalf("host netdiag result = %v, log=%v", c["result_status"], c["log"])
	}
	log, _ := c["log"].(string)
	if !strings.Contains(log, "网络诊断 @") || !strings.Contains(log, "dns") {
		t.Fatalf("host netdiag log is not the transcript the drawer shows:\n%s", log)
	}

	status, raw = doJSON(t, "GET", base+"/nodes/"+id+"/netdiag", nil)
	if status != http.StatusOK {
		t.Fatalf("GET host netdiag = %d %s", status, raw)
	}
	state := mustJSON(t, raw)
	results, ok := state["results"].([]any)
	if !ok || len(results) != 5 {
		t.Fatalf("stored host netdiag = %s, want five probes", raw)
	}
	wantNames := []string{"dns", "tcp", "mdns", "ssdp", "multicast"}
	for i, entry := range results {
		row, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("probe %d = %v", i, entry)
		}
		// Whether a LAN answers mDNS is not the server's business; that every probe
		// said something is.
		if row["name"] != wantNames[i] {
			t.Fatalf("probe %d name = %v, want %s", i, row["name"], wantNames[i])
		}
		if detail, _ := row["detail"].(string); detail == "" {
			t.Fatalf("probe %v reported no detail: %v", row["name"], row)
		}
	}
	if at, _ := state["at"].(float64); at < 1700000000 {
		t.Fatalf("stored netdiag at = %v", state["at"])
	}

	audit := hostCommandAudit(t, a, id, "netdiag")
	if audit == nil {
		t.Fatalf("no node_command_host audit row for the host probe round")
	}
}

// An apt-less machine cannot be checked from here. Reporting that as an empty package list
// would read as "up to date" in the drawer, which is the wrong answer to keep.
func TestHostPackageCheckStaysHonest(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.nodes.EnsureLocalHost(node.LocalHostInfo{Arch: "amd64", ServerVersion: "0.94"}); err != nil {
		t.Fatal(err)
	}
	id := node.LocalNodeID

	status, raw := doJSON(t, "POST", base+"/nodes/"+id+"/commands", map[string]any{"type": "os-check", "params": map[string]any{}})
	if status != http.StatusCreated {
		t.Fatalf("POST host os-check = %d %s, want 201", status, raw)
	}
	cmdID := mustJSON(t, raw)["id"]
	c := awaitCommand(t, base, id, cmdID.(string))
	log, _ := c["log"].(string)
	result, _ := c["result_status"].(string)

	status, raw = doJSON(t, "GET", base+"/nodes/"+id+"/osupdates", nil)
	if status != http.StatusOK {
		t.Fatalf("GET host osupdates = %d %s", status, raw)
	}
	state := mustJSON(t, raw)
	pkgs, isArray := state["packages"].([]any)
	if !isArray {
		t.Fatalf("osupdates packages = %v, want an array", state["packages"])
	}
	switch result {
	case "ok":
		if len(pkgs) == 0 {
			t.Logf("host has no upgradable packages: %s", log)
		}
		if last, _ := state["last_check"].(float64); last == 0 {
			t.Fatalf("a completed check must stamp last_check: %s", raw)
		}
		if !strings.Contains(log, "apt list --upgradable") {
			t.Fatalf("an executed check must show its command:\n%s", log)
		}
		if !strings.Contains(log, "本机不代执行系统变更") {
			t.Fatalf("the transcript must say the upgrade is the operator's:\n%s", log)
		}
	default:
		if last, _ := state["last_check"].(float64); last != 0 {
			t.Fatalf("a refused check must not move the stored state: %s", raw)
		}
		if len(pkgs) != 0 {
			t.Fatalf("a refused check reported %d packages: %s", len(pkgs), raw)
		}
		if !strings.Contains(log, "apt") {
			t.Fatalf("a refusal must name what is missing:\n%s", log)
		}
	}

	// The package block on the system read carries the copyable command for the host and
	// the honest count, whatever the check decided.
	status, raw = doJSON(t, "GET", base+"/nodes/"+id+"/system", nil)
	if status != http.StatusOK {
		t.Fatalf("GET host system = %d %s", status, raw)
	}
	pkg, ok := mustJSON(t, raw)["packages"].(map[string]any)
	if !ok {
		t.Fatalf("host system read has no packages block: %s", raw)
	}
	if pkg["upgrade_command"] != "sudo apt-get update && sudo apt full-upgrade" {
		t.Fatalf("packages.upgrade_command = %v", pkg["upgrade_command"])
	}
	if _, has := pkg["upgradable"]; !has {
		t.Fatalf("packages must always state a count: %v", pkg)
	}
}

// One round opens multicast sockets; a second click while it runs is answered instead of
// queued, so the timings in the drawer stay meaningful.
func TestHostCommandRoundIsSerialised(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.nodes.EnsureLocalHost(node.LocalHostInfo{Arch: "amd64", ServerVersion: "0.94"}); err != nil {
		t.Fatal(err)
	}
	hostCommandMu.Lock()
	defer hostCommandMu.Unlock()
	status, raw := doJSON(t, "POST", base+"/nodes/"+node.LocalNodeID+"/commands", map[string]any{"type": "netdiag", "params": map[string]any{}})
	if status != http.StatusConflict {
		t.Fatalf("concurrent host command = %d %s, want 409", status, raw)
	}
	if code := mustJSON(t, raw)["message_code"]; code != "errors.host_command_busy" {
		t.Fatalf("concurrent host command code = %v, want errors.host_command_busy", code)
	}
}

// A remote terminal keeps the queue semantics: nothing here runs on somebody else's
// machine, and the console's own command list is the agent's to fetch.
func TestHostCommandsDoNotTouchTerminals(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	termID := registerNode(t, base, "term-net")
	status, raw := doJSON(t, "POST", base+"/nodes/"+termID+"/commands", map[string]any{"type": "netdiag", "params": map[string]any{}})
	if status != http.StatusCreated {
		t.Fatalf("POST terminal netdiag = %d %s, want 201", status, raw)
	}
	c := mustJSON(t, raw)
	if c["status"] != "pending" {
		t.Fatalf("terminal command status = %v", c["status"])
	}
	if _, err := a.cmds.Get(c["id"].(string)); err != nil {
		t.Fatalf("terminal command was not queued: %v", err)
	}
}

func awaitCommand(t *testing.T, base, nodeID, cmdID string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(40 * time.Second)
	for time.Now().Before(deadline) {
		status, raw := doJSON(t, "GET", base+"/nodes/"+nodeID+"/commands", nil)
		if status != http.StatusOK {
			t.Fatalf("GET commands = %d %s", status, raw)
		}
		var list []map[string]any
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatalf("commands payload %s: %v", raw, err)
		}
		for _, c := range list {
			if c["id"] != cmdID {
				continue
			}
			if c["status"] == "done" {
				return c
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("host command %s never finished", cmdID)
	return nil
}

func hostCommandAudit(t *testing.T, a *API, nodeID, typ string) map[string]any {
	t.Helper()
	rows, err := a.aud.List(50)
	if err != nil {
		t.Fatalf("audit read failed: %v", err)
	}
	for i := range rows {
		e := rows[i]
		if e.Action == "node_command_host" && e.Target == nodeID && strings.Contains(e.Detail, "type="+typ) {
			out := map[string]any{"result": e.Result, "detail": e.Detail}
			return out
		}
	}
	return nil
}
