package update

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"hifihub/server/internal/domain"
)

// writeAndroidManifest publishes an android-endpoint-update.json into the dist dir, mirroring
// what the api android endpoint update feed reads.
func writeAndroidManifest(t *testing.T, dir, versionName string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"version_name": versionName})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "android-endpoint-update.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func nodeRow(rep FleetReport, id string) domain.NodeUpdateState {
	for _, r := range rep.Nodes {
		if r.NodeID == id {
			return r
		}
	}
	return domain.NodeUpdateState{}
}

// TestFleetAndroidAwaitConfirm is the table-driven aggregation check: an Android node is
// reported against the published manifest version, never pushed, and never counted as a
// convergence participant.
func TestFleetAndroidAwaitConfirm(t *testing.T) {
	distDir := t.TempDir()
	writeDistSums(t, distDir, "0.4.0", []string{"amd64"})
	writeAndroidManifest(t, distDir, "1.2.0")
	h := newHarness(t, stubFeed{}, fleetOpt(distDir))
	h.insertNode(t, "a-old", "android", domain.NodeOnline, "1.1.0", true, false, true)
	h.insertNode(t, "a-same", "android", domain.NodeOnline, "1.2.0", true, false, true)
	h.insertNode(t, "a-newer", "android", domain.NodeOnline, "1.3.0", true, false, true)
	h.insertNode(t, "a-unauth", "android", domain.NodeOnline, "1.0.0", false, false, true)
	h.insertNode(t, "l-deb", "amd64", domain.NodeOnline, "0.3.0", true, false, true)

	rep := h.sv.Converge(context.Background())
	if r := nodeRow(rep, "a-old"); r.State != "await_confirm" || r.AvailableVersion != "1.2.0" {
		t.Fatalf("behind android node = %+v", r)
	}
	if r := nodeRow(rep, "a-same"); r.State != "converged" || r.AvailableVersion != "" {
		t.Fatalf("equal android node = %+v", r)
	}
	if r := nodeRow(rep, "a-newer"); r.State != "converged" {
		t.Fatalf("ahead android node = %+v", r)
	}
	if r := nodeRow(rep, "a-unauth"); r.State != "unsupported" {
		t.Fatalf("unauthorized android node = %+v", r)
	}
	// No command was ever issued to an android node.
	for _, id := range []string{"a-old", "a-same", "a-newer"} {
		if cs, _ := h.cmds.List(id, "pending"); len(cs) != 0 {
			t.Fatalf("%s got pushed commands: %+v", id, cs)
		}
	}
	// Only the deb node participates: ring maths ran over it alone, so it got the batch.
	if cs, _ := h.cmds.List("l-deb", "pending"); len(cs) != 1 {
		t.Fatalf("deb node not driven by convergence: %+v", cs)
	}
}

// TestFleetAndroidNoManifestPublished asserts an Android node with nothing published is
// reported unsupported instead of a phantom await_confirm.
func TestFleetAndroidNoManifestPublished(t *testing.T) {
	distDir := t.TempDir()
	writeDistSums(t, distDir, "0.4.0", []string{"amd64"})
	h := newHarness(t, stubFeed{}, fleetOpt(distDir))
	h.insertNode(t, "a1", "android", domain.NodeOnline, "1.0.0", true, false, true)
	rep := h.sv.Converge(context.Background())
	if r := nodeRow(rep, "a1"); r.State != "unsupported" || r.AvailableVersion != "" {
		t.Fatalf("android without published manifest = %+v", r)
	}
}

// TestFleetStageColumnRoundTrip asserts the machine-readable upgrade stage survives the
// fleet row persistence (loadRows/saveRow) and the command-result reconciliation.
func TestFleetStageColumnRoundTrip(t *testing.T) {
	distDir := t.TempDir()
	writeDistSums(t, distDir, "0.4.0", []string{"amd64"})
	h := newHarness(t, stubFeed{}, fleetOpt(distDir))
	h.insertNode(t, "n1", "amd64", domain.NodeOnline, "0.3.0", true, false, true)
	rep := h.sv.Converge(context.Background())
	cs, _ := h.cmds.List("n1", "pending")
	if len(cs) != 1 {
		t.Fatalf("no command issued: %+v", rep.Counts)
	}
	data, err := json.Marshal(map[string]any{"version": "0.4.0", "stage": StageDpkgAlias})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.cmds.Result(cs[0].ID, "err", "dpkg 安装失败: exit 1", data); err != nil {
		t.Fatal(err)
	}
	rep = h.sv.Converge(context.Background())
	r := nodeRow(rep, "n1")
	if r.State != "pending" || r.Stage != StageDpkgAlias {
		t.Fatalf("stage not surfaced on failed row: %+v", r)
	}
	// And it survives a reload of the rows from SQLite.
	rows := h.sv.loadRows()
	if rows["n1"].Stage != StageDpkgAlias {
		t.Fatalf("stage not persisted: %+v", rows["n1"])
	}
}

// StageDpkgAlias mirrors the agent's dpkg stage token without importing the agent
// module (separate go.mod).
const StageDpkgAlias = "dpkg"

// TestVersionAndStageHelpers covers the pure helpers behind the aggregation.
func TestVersionAndStageHelpers(t *testing.T) {
	for _, tc := range []struct {
		pub, cur string
		ahead    bool
	}{
		{"1.2.0", "1.1.9", true},
		{"1.2.0", "1.2.0", false},
		{"1.2.0", "1.10.0", false},
		{"1.2", "1.2.0", false},
		{"2.0.0", "1.99.99", true},
		{"1.2.0", "", true},
		{"1.2.0", "banana", true},
		{"banana", "1.0.0", false},
	} {
		if got := androidVersionAhead(tc.pub, tc.cur); got != tc.ahead {
			t.Errorf("androidVersionAhead(%q,%q)=%v want %v", tc.pub, tc.cur, got, tc.ahead)
		}
	}
	if s := commandStage([]byte(`{"stage":"verify"}`)); s != "verify" {
		t.Fatalf("commandStage = %q", s)
	}
	if s := commandStage([]byte(`not json`)); s != "" {
		t.Fatalf("bad json stage = %q", s)
	}
	if s := commandStage(nil); s != "" {
		t.Fatalf("empty data stage = %q", s)
	}
}
