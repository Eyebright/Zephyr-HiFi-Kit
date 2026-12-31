package update

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"hifihub/server/internal/domain"
)

// failOnPollFeed makes the test fail on any network-shaped read: VersionCheck is
// allowed to mirror what the state machine and the dry fleet pass already know,
// never to poll the release source itself.
type failOnPollFeed struct{ t *testing.T }

func (f failOnPollFeed) Latest(context.Context) (Release, error) {
	f.t.Fatalf("VersionCheck polled the feed")
	return Release{}, nil
}

// The fleet_android_test.go helpers carry the same job, but that file is GOOS=android
// only through its name suffix, so this cross-platform test keeps its own copies.
func vcPublishAndroid(t *testing.T, dir, versionName string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"version_name": versionName})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "android-endpoint-update.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func vcNodeRow(rep FleetReport, id string) domain.NodeUpdateState {
	for _, r := range rep.Nodes {
		if r.NodeID == id {
			return r
		}
	}
	return domain.NodeUpdateState{}
}

func TestVersionCheckAggregatesWithoutPolling(t *testing.T) {
	distDir := t.TempDir()
	writeDistSums(t, distDir, "0.4.0", []string{"amd64"})
	vcPublishAndroid(t, distDir, "1.2.0")
	h := newHarness(t, failOnPollFeed{t}, fleetOpt(distDir))
	h.insertNode(t, "a-old", "android", domain.NodeOnline, "1.1.0", true, false, true)
	h.insertNode(t, "l-ok", "amd64", domain.NodeOnline, "0.4.0", true, false, true)

	rep := h.sv.VersionCheck()
	if rep.Server.Current != "0.4.0" || rep.Server.State != "idle" {
		t.Fatalf("server = %+v", rep.Server)
	}
	if rep.Manifest.Kind != SourceGitHub {
		t.Fatalf("manifest = %+v", rep.Manifest)
	}
	if rep.Fleet.Target != "0.4.0" || rep.Fleet.TargetSource != "server" {
		t.Fatalf("fleet = %+v", rep.Fleet)
	}
	if r := vcNodeRow(rep.Fleet, "l-ok"); r.State != "converged" {
		t.Fatalf("linux row = %+v", r)
	}
	if rep.Android.Published != "1.2.0" || rep.Android.AheadNodes != 1 || rep.Android.Channel != "" {
		t.Fatalf("android = %+v (fleet nodes %+v)", rep.Android, rep.Fleet.Nodes)
	}
	// The dry path must not push commands the operator has not asked for.
	for _, id := range []string{"a-old", "l-ok"} {
		if cs, _ := h.cmds.List(id, "pending"); len(cs) != 0 {
			t.Fatalf("%s got pushed commands: %+v", id, cs)
		}
	}
}

func TestVersionCheckReflectsLastFeedCheck(t *testing.T) {
	distDir := t.TempDir()
	writeDistSums(t, distDir, "0.5.0", []string{"amd64"})
	h := newHarness(t, stubFeed{rel: Release{Tag: "v0.5.0"}}, fleetOpt(distDir))
	if _, err := h.sv.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	rep := h.sv.VersionCheck()
	if !rep.Server.Available || rep.Server.Latest != "0.5.0" || rep.Server.State != "idle" {
		t.Fatalf("server = %+v", rep.Server)
	}
	if rep.Server.CheckedAt == 0 {
		t.Fatalf("checked_at lost through the aggregate: %+v", rep.Server)
	}
}
