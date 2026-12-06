package api

import (
	"encoding/json"
	"strings"
	"testing"

	"hifihub/server/internal/domain"
)

// Terminal telemetry is machine chatter, not an operation: a heartbeat every few
// seconds plus a snapshot on every state change ran to 94% of the audit table,
// which is what made the console log unreadable.
func TestAuditSkipsTerminalTelemetry(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	nid := registerNode(t, base, "telemetry-node")

	before := len(mustAuditAll(t, a))
	for _, path := range []string{"/heartbeat", "/snapshot"} {
		if s, b := doNodeJSON(t, nid, "POST", base+"/nodes/"+nid+path, map[string]any{"playing": false}); s != 200 {
			t.Fatalf("%s: %d %s", path, s, b)
		}
	}
	if got := len(mustAuditAll(t, a)); got != before {
		t.Errorf("audit rows after telemetry: %d, want the %d already written", got, before)
	}

	// A mutation an operator caused still lands, so the silence is only about repetition.
	if s, b := doJSON(t, "POST", base+"/nodes/token", map[string]any{"ttl_seconds": 60}); s != 201 {
		t.Fatalf("issue token: %d %s", s, b)
	}
	if got := len(mustAuditAll(t, a)); got != before+1 {
		t.Errorf("audit rows after issuing a token: %d, want %d", got, before+1)
	}
}

// A rejected terminal request stays visible even though its route is telemetry,
// and its detail has to name the request instead of a route template.
func TestAuditNodeAuthDetailNamesTheRequest(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	nid := registerNode(t, base, "denied-node")

	if s, _ := doJSON(t, "POST", base+"/nodes/"+nid+"/heartbeat", nil); s != 401 {
		t.Fatalf("heartbeat without a node credential: %d, want 401", s)
	}
	for _, e := range mustAuditAll(t, a) {
		if e.Action != "node_auth" {
			continue
		}
		if !strings.HasPrefix(e.Detail, "missing_secret POST ") || !strings.HasSuffix(e.Detail, "/heartbeat") {
			t.Errorf("node_auth detail %q, want reason then one method then the path", e.Detail)
		}
		if strings.Contains(e.Detail, "{id}") {
			t.Errorf("node_auth detail %q still carries the unresolved route pattern", e.Detail)
		}
		return
	}
	t.Error("no node_auth record for the rejected heartbeat")
}

func TestAuditScopesAndPages(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	nid := registerNode(t, base, "scoped-node")

	// Rows of the kind a database holds from before telemetry stopped being
	// written, so the filter narrows existing logs without a migration.
	for i := 0; i < 3; i++ {
		writeAuditRow(t, a, domain.Audit{Actor: "admin", Action: "POST", Target: nid,
			Detail: "POST /api/v1/nodes/" + nid + "/heartbeat", Result: "ok"})
	}
	writeAuditRow(t, a, domain.Audit{Actor: "admin", Action: "POST", Target: nid,
		Detail: "POST /api/v1/nodes/" + nid + "/snapshot", Result: "ok"})

	all := auditGet(t, base, "?limit=1000")
	ops := auditGet(t, base, "?limit=1000&scope=ops")
	if len(ops) != len(all)-4 {
		t.Errorf("scope=ops returned %d of %d rows, want 4 fewer", len(ops), len(all))
	}
	for _, row := range ops {
		if d, _ := row["detail"].(string); strings.HasSuffix(d, "/heartbeat") || strings.HasSuffix(d, "/snapshot") {
			t.Errorf("scope=ops leaked telemetry: %q", d)
		}
	}
	tel := auditGet(t, base, "?scope=telemetry")
	if len(tel) != 4 {
		t.Errorf("scope=telemetry returned %d rows, want the 4 seeded ones", len(tel))
	}

	if s, b := auditRaw(t, base, "?scope=ops&totals=1"); s != 200 {
		t.Fatalf("totals envelope: %s", b)
	} else if env := auditEnvelope(t, b); env["total"] != float64(len(ops)) || env["telemetry"] != float64(4) {
		t.Errorf("totals envelope counts: %s", b)
	} else if len(auditRows(t, env)) != len(ops) {
		t.Errorf("totals envelope rows: %d, want %d", len(auditRows(t, env)), len(ops))
	}

	// Paging walks the filtered set, so a screen of the drawer reaches back over
	// hours instead of the twenty minutes the raw table allowed.
	if len(ops) < 2 {
		t.Fatal("the seeded log has too few operations to page")
	}
	page := auditGet(t, base, "?scope=ops&limit=1&offset=1")
	if len(page) != 1 || page[0]["id"] != ops[1]["id"] {
		t.Errorf("offset=1 gave %v, want %v", page, ops[1]["id"])
	}

	// An unrecognised scope or offset reads the whole log rather than failing,
	// so an older console keeps working against a newer server.
	if got := auditGet(t, base, "?scope=nonsense&offset=-3"); len(got) != len(all) {
		t.Errorf("unknown scope narrowed the log to %d of %d rows", len(got), len(all))
	}
}

func writeAuditRow(t *testing.T, a *API, e domain.Audit) {
	t.Helper()
	if err := a.aud.Write(e); err != nil {
		t.Fatal(err)
	}
}

func mustAuditAll(t *testing.T, a *API) []domain.Audit {
	t.Helper()
	entries, err := a.aud.All()
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func auditRaw(t *testing.T, base, query string) (int, []byte) {
	t.Helper()
	s, b := doJSON(t, "GET", base+"/audit"+query, nil)
	if s != 200 {
		t.Fatalf("GET /audit%s: %d %s", query, s, b)
	}
	return s, b
}

// auditGet reads a page of the log in its bare-array form.
func auditGet(t *testing.T, base, query string) []map[string]any {
	t.Helper()
	_, b := auditRaw(t, base, query)
	var rows []map[string]any
	if err := json.Unmarshal(b, &rows); err != nil {
		t.Fatalf("GET /audit%s is not an array: %s", query, b)
	}
	return rows
}

func auditEnvelope(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal(b, &env); err != nil {
		t.Fatalf("audit envelope is not an object: %s", b)
	}
	return env
}

func auditRows(t *testing.T, env map[string]any) []map[string]any {
	t.Helper()
	raw, err := json.Marshal(env["rows"])
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("audit rows are not an array: %s", raw)
	}
	return rows
}
