package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/domain"
)

func findFleetRow(rep FleetReport, id string) domain.NodeUpdateState {
	for _, r := range rep.Nodes {
		if r.NodeID == id {
			return r
		}
	}
	return domain.NodeUpdateState{}
}

func setNodeFormat(t *testing.T, h *harness, id, format string) {
	t.Helper()
	if _, err := h.st.DB.Exec(`UPDATE nodes SET upgrade_format=? WHERE node_id=?`, format, id); err != nil {
		t.Fatal(err)
	}
}

func addDistPkg(t *testing.T, dir, name, content string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha([]byte(content))
	raw, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	line := sum + "  " + name + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), append(raw, line...), 0o644); err != nil {
		t.Fatal(err)
	}
	return sum
}

// terminalTarGzBundle builds the release terminal bundle that carries the tar.gz
// agent package, returning the bundle bytes, its release asset name, the inner
// /dl/ package name and the package bytes.
func terminalTarGzBundle(t *testing.T, ver, arch, flavor string, badInnerSums bool) ([]byte, string, string, string) {
	t.Helper()
	root := fmt.Sprintf("Zephyr-HiFi-Kit-terminal-%s-linux", ver)
	if flavor == FlavorAudio {
		root = fmt.Sprintf("Zephyr-HiFi-Kit-terminal-%s-audio-%s", ver, arch)
	}
	pkg := tarGzName(ver, arch, flavor)
	content := "TAR-" + flavor + "-" + ver + "-" + arch
	sum := sha([]byte(content))
	if badInnerSums {
		sum = strings.Repeat("0", 64)
	}
	innerSums := fmt.Sprintf("%s  %s\n", sum, pkg)
	data := tarGz(t, []tarEntry{
		reg(root+"/agent/"+pkg, content),
		reg(root+"/agent/SHA256SUMS", innerSums),
	})
	return data, root + ".tar.gz", pkg, content
}

func TestAgentPackageName(t *testing.T) {
	cases := []struct {
		version, arch, flavor, format string
		want                          string
	}{
		{"0.58", "amd64", "", "", "hifihub-agent_0.58_amd64.deb"},
		{"0.58", "amd64", FlavorManagement, FormatDeb, "hifihub-agent_0.58_amd64.deb"},
		{"0.58", "amd64", FlavorAudio, "", "hifihub-agent_0.58_amd64_audio.deb"},
		{"0.58", "amd64", FlavorAudio, FormatDeb, "hifihub-agent_0.58_amd64_audio.deb"},
		{"0.58", "amd64", FlavorManagement, FormatTarGz, "hifihub-agent_0.58_linux_amd64.tar.gz"},
		{"0.58", "arm64", FlavorAudio, FormatTarGz, "hifihub-agent_0.58_linux_arm64_audio.tar.gz"},
	}
	for _, c := range cases {
		if got := agentPackageName(c.version, c.arch, c.flavor, c.format); got != c.want {
			t.Errorf("agentPackageName(%q,%q,%q,%q)=%q want %q", c.version, c.arch, c.flavor, c.format, got, c.want)
		}
	}
}

func TestUpgradeNodeUsesExistingTarGzPackage(t *testing.T) {
	dir := t.TempDir()
	pkg := "hifihub-agent_0.58_linux_amd64.tar.gz"
	wantSHA := addDistPkg(t, dir, pkg, "TAR-0.58-amd64")
	h := newHarness(t, stubFeed{}, Options{Current: "0.58", DistDir: dir, FleetEnabled: true})
	h.insertNode(t, "n1", "amd64", domain.NodeOnline, "0.4.3", true, false, true)
	setNodeFormat(t, h, "n1", FormatTarGz)

	st, err := h.sv.UpgradeNode(context.Background(), "n1")
	if err != nil {
		t.Fatalf("UpgradeNode: %v", err)
	}
	if st.State != "upgrading" || st.Target != "0.58" || st.CommandID == "" {
		t.Fatalf("state=%+v", st)
	}
	cmds, _ := h.cmds.List("n1", "")
	if len(cmds) != 1 || cmds[0].Params.URL != "/dl/"+pkg || cmds[0].Params.SHA256 != wantSHA {
		t.Fatalf("commands=%+v", cmds)
	}
}

func TestUpgradeNodeDownloadsMissingManagementTarGz(t *testing.T) {
	dir := t.TempDir()
	tarBytes, assetName, pkg, content := terminalTarGzBundle(t, "0.58", "amd64", FlavorManagement, false)
	srv := distFeedServer(t, "0.58", map[string][]byte{assetName: tarBytes}, false)
	h := newHarness(t, NewFeed(srv.URL+"/feed"), Options{
		Current: "0.58", FeedURL: srv.URL + "/feed", DistDir: dir,
		StageDir: filepath.Join(t.TempDir(), "stage"), FleetEnabled: true,
	})
	h.insertNode(t, "n1", "amd64", domain.NodeOnline, "0.4.3", true, false, true)
	setNodeFormat(t, h, "n1", FormatTarGz)

	st, err := h.sv.UpgradeNode(context.Background(), "n1")
	if err != nil {
		t.Fatalf("UpgradeNode: %v (state=%+v)", err, st)
	}
	if st.State != "upgrading" || !strings.Contains(st.Detail, "下载") {
		t.Fatalf("state=%+v", st)
	}
	cmds, _ := h.cmds.List("n1", "")
	if len(cmds) != 1 || cmds[0].Params.URL != "/dl/"+pkg || cmds[0].Params.SHA256 != sha([]byte(content)) {
		t.Fatalf("commands=%+v", cmds)
	}
	if b, err := os.ReadFile(filepath.Join(dir, pkg)); err != nil || string(b) != content {
		t.Fatalf("dist tar.gz missing or wrong: %v", err)
	}
	if sums := readDistSums(dir); sums[pkg] != sha([]byte(content)) {
		t.Fatalf("dist sums not upserted: %+v", sums)
	}
}

func TestUpgradeNodeDownloadsMissingAudioTarGz(t *testing.T) {
	dir := t.TempDir()
	tarBytes, assetName, pkg, content := terminalTarGzBundle(t, "0.58", "arm64", FlavorAudio, false)
	srv := distFeedServer(t, "0.58", map[string][]byte{assetName: tarBytes}, false)
	h := newHarness(t, NewFeed(srv.URL+"/feed"), Options{
		Current: "0.58", FeedURL: srv.URL + "/feed", DistDir: dir,
		StageDir: filepath.Join(t.TempDir(), "stage"), FleetEnabled: true,
	})
	h.insertNode(t, "n1", "arm64", domain.NodeOnline, "0.4.3", true, false, true)
	setNodeFlavor(t, h, "n1", FlavorAudio)
	setNodeFormat(t, h, "n1", FormatTarGz)

	st, err := h.sv.UpgradeNode(context.Background(), "n1")
	if err != nil {
		t.Fatalf("UpgradeNode: %v (state=%+v)", err, st)
	}
	cmds, _ := h.cmds.List("n1", "")
	want := "hifihub-agent_0.58_linux_arm64_audio.tar.gz"
	if len(cmds) != 1 || cmds[0].Params.URL != "/dl/"+want || cmds[0].Params.SHA256 != sha([]byte(content)) {
		t.Fatalf("commands=%+v (pkg=%s)", cmds, pkg)
	}
	if b, err := os.ReadFile(filepath.Join(dir, want)); err != nil || string(b) != content {
		t.Fatalf("audio dist tar.gz missing or wrong: %v", err)
	}
	if sums := readDistSums(dir); sums[want] != sha([]byte(content)) {
		t.Fatalf("dist sums not upserted: %+v", sums)
	}
}

func TestUpgradeNodeTarGzRefusesBadInnerSums(t *testing.T) {
	dir := t.TempDir()
	tarBytes, assetName, pkg, _ := terminalTarGzBundle(t, "0.58", "amd64", FlavorManagement, true)
	srv := distFeedServer(t, "0.58", map[string][]byte{assetName: tarBytes}, false)
	h := newHarness(t, NewFeed(srv.URL+"/feed"), Options{
		Current: "0.58", FeedURL: srv.URL + "/feed", DistDir: dir,
		StageDir: filepath.Join(t.TempDir(), "stage"), FleetEnabled: true,
	})
	h.insertNode(t, "n1", "amd64", domain.NodeOnline, "0.4.3", true, false, true)
	setNodeFormat(t, h, "n1", FormatTarGz)

	_, err := h.sv.UpgradeNode(context.Background(), "n1")
	if !errors.Is(err, ErrNodePackageMissing) || !strings.Contains(err.Error(), "SHA256SUMS") {
		t.Fatalf("err=%v, want inner sums refusal", err)
	}
	if cmds, _ := h.cmds.List("n1", ""); len(cmds) != 0 {
		t.Fatalf("unexpected command: %+v", cmds)
	}
	if _, err := os.Stat(filepath.Join(dir, pkg)); !os.IsNotExist(err) {
		t.Fatalf("tampered package must not land in dist: %v", err)
	}
}

func TestFleetConvergenceMixedFormats(t *testing.T) {
	distDir := t.TempDir()
	writeDistSums(t, distDir, "0.4.0", []string{"amd64"})
	mgmtTarSHA := addDistPkg(t, distDir, "hifihub-agent_0.4.0_linux_amd64.tar.gz", "TAR-0.4.0-amd64")
	audioTarSHA := addDistPkg(t, distDir, "hifihub-agent_0.4.0_linux_arm64_audio.tar.gz", "TAR-AUDIO-0.4.0-arm64")
	h := newHarness(t, stubFeed{}, Options{
		Current: "0.4.0", FleetEnabled: true, MaxParallel: 10, MaxAttempts: 3, RingPercent: 100, DistDir: distDir,
	})
	h.insertNode(t, "legacy", "amd64", domain.NodeOnline, "0.3.0", true, false, true)
	h.insertNode(t, "tar", "amd64", domain.NodeOnline, "0.3.0", true, false, true)
	h.insertNode(t, "audio", "arm64", domain.NodeOnline, "0.3.0", true, false, true)
	h.insertNode(t, "missing-mgmt", "armhf", domain.NodeOnline, "0.3.0", true, false, true)
	h.insertNode(t, "missing-audio", "amd64", domain.NodeOnline, "0.3.0", true, false, true)
	setNodeFormat(t, h, "tar", FormatTarGz)
	setNodeFlavor(t, h, "audio", FlavorAudio)
	setNodeFormat(t, h, "audio", FormatTarGz)
	setNodeFormat(t, h, "missing-mgmt", FormatTarGz)
	setNodeFlavor(t, h, "missing-audio", FlavorAudio)
	setNodeFormat(t, h, "missing-audio", FormatTarGz)

	rep := h.sv.Converge(context.Background())
	for id, wantURL := range map[string]string{
		"legacy": "/dl/hifihub-agent_0.4.0_amd64.deb",
		"tar":    "/dl/hifihub-agent_0.4.0_linux_amd64.tar.gz",
		"audio":  "/dl/hifihub-agent_0.4.0_linux_arm64_audio.tar.gz",
	} {
		cs, _ := h.cmds.List(id, "pending")
		if len(cs) != 1 || cs[0].Params.URL != wantURL {
			t.Fatalf("%s command=%+v want %s", id, cs, wantURL)
		}
		wantSHA := map[string]string{
			"legacy": sha([]byte("DEB-0.4.0-amd64")),
			"tar":    mgmtTarSHA,
			"audio":  audioTarSHA,
		}[id]
		if cs[0].Params.SHA256 != wantSHA {
			t.Fatalf("%s sha=%s want %s", id, cs[0].Params.SHA256, wantSHA)
		}
	}
	if r := findFleetRow(rep, "missing-mgmt"); r.State != "unsupported" || !strings.Contains(r.Detail, "hifihub-agent_0.4.0_linux_armhf.tar.gz") {
		t.Fatalf("missing management tar.gz row=%+v", r)
	}
	if r := findFleetRow(rep, "missing-audio"); r.State != "unsupported" || !strings.Contains(r.Detail, "hifihub-agent_0.4.0_linux_amd64_audio.tar.gz") {
		t.Fatalf("missing audio tar.gz row=%+v", r)
	}
}
