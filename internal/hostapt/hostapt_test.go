package hostapt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/domain"
)

const upgradableFixture = `Listing... Done
curl/stable 7.88.1-10+deb12u5 amd64 [upgradable from: 7.88.1-10+deb12u3]
openssl/now 3.0.13-1~deb12u2 amd64 [upgradable from: 3.0.11-1~deb12u2]
firmware-brcm80211/stable,now 1:20230625-2 amd64 [upgradable from: 1:20230625-1]
grep/stable 3.8-3 amd64 installed
`

func TestParseUpgradableSkipsNonUpgradableLines(t *testing.T) {
	pkgs := ParseUpgradable(upgradableFixture)
	if len(pkgs) != 3 {
		t.Fatalf("parsed %d packages, want 3: %+v", len(pkgs), pkgs)
	}
	if pkgs[0] != (domain.OSPackage{Name: "curl", Current: "7.88.1-10+deb12u3", Candidate: "7.88.1-10+deb12u5"}) {
		t.Errorf("first package = %+v", pkgs[0])
	}
	// The suite qualifier belongs to the archive, not to the name the operator types.
	if pkgs[2].Name != "firmware-brcm80211" {
		t.Errorf("multi-suite name = %q", pkgs[2].Name)
	}
	for _, line := range []string{"", "\n \n", "Listing... Done"} {
		if got := ParseUpgradable(line); len(got) != 0 {
			t.Errorf("ParseUpgradable(%q) = %+v, want none", line, got)
		}
	}
	// A truncated marker still yields the version that is actually installed.
	if got := ParseUpgradable("x/stable 2.0 amd64 [upgradable from: 1.0\n"); len(got) != 1 || got[0].Current != "1.0" {
		t.Errorf("unterminated marker = %+v", got)
	}
}

func TestCheckRefusesToPretendWithoutApt(t *testing.T) {
	called := false
	rep, log := check(context.Background(),
		func(context.Context, string, ...string) (string, error) { called = true; return "", nil },
		func(string) (string, error) { return "", errors.New("not found") },
		"", "", time.Now)
	if rep.Available || called {
		t.Fatalf("apt-less host must not run anything: %+v called=%v", rep, called)
	}
	if !strings.Contains(rep.Detail, "apt") || !strings.Contains(log, rep.Detail) {
		t.Errorf("unavailability must be explained, got %+v / %q", rep, log)
	}
	if rep.Packages == nil {
		t.Error("packages must stay non-nil for the stored payload")
	}
}

func TestCheckReadsPackagesAndRebootMarker(t *testing.T) {
	dir := t.TempDir()
	lists := filepath.Join(dir, "lists")
	if err := os.MkdirAll(lists, 0o755); err != nil {
		t.Fatal(err)
	}
	writeIndex(t, lists, "deb.debian.org_debian_dists_bookworm_main_binary-amd64.Packages", 5*time.Minute)
	reboot := filepath.Join(dir, "reboot-required")
	if err := os.WriteFile(reboot, []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	rep, log := check(context.Background(),
		func(context.Context, string, ...string) (string, error) { return upgradableFixture, nil },
		func(name string) (string, error) { return "/usr/bin/" + name, nil },
		lists, reboot, func() time.Time { return now })

	if !rep.Available || rep.Upgradable != 3 || len(rep.Packages) != 3 {
		t.Fatalf("report = %+v", rep)
	}
	if rep.Packages[1].Candidate != "3.0.13-1~deb12u2" {
		t.Errorf("candidate = %+v", rep.Packages[1])
	}
	if !rep.RebootRequired {
		t.Error("reboot marker was not read")
	}
	if rep.StaleIndex || rep.RefreshCommand != "" {
		t.Errorf("a five-minute index is not stale: %+v", rep)
	}
	if rep.ListsAgeSec < 290 || rep.ListsAgeSec > 310 {
		t.Errorf("index age = %d, want ~300", rep.ListsAgeSec)
	}
	if rep.LastCheck != now.Unix() {
		t.Errorf("last_check = %d", rep.LastCheck)
	}
	for _, want := range []string{"$ apt list --upgradable", "需要重启", "本机不代执行系统变更", UpgradeCommand} {
		if !strings.Contains(log, want) {
			t.Errorf("log missing %q:\n%s", want, log)
		}
	}
	// The copyable command is the whole point of the read-only page.
	if !strings.Contains(UpgradeCommand, "full-upgrade") {
		t.Errorf("upgrade command = %q", UpgradeCommand)
	}
}

// The index cannot be refreshed by this user, so a stale read has to announce itself
// instead of showing zero upgrades as "up to date".
func TestCheckMarksAStaleIndexAndOffersTheRefresh(t *testing.T) {
	dir := t.TempDir()
	lists := filepath.Join(dir, "lists")
	writeIndex(t, lists, "old.Packages", 3*24*time.Hour)
	// A file that is not an index must not count as freshness.
	if err := os.WriteFile(filepath.Join(lists, "lock"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, log := check(context.Background(),
		func(context.Context, string, ...string) (string, error) { return "Listing... Done\n", nil },
		func(name string) (string, error) { return "/usr/bin/" + name, nil },
		lists, filepath.Join(dir, "absent"), time.Now)
	if !rep.StaleIndex || rep.RefreshCommand != UpgradeCommand {
		t.Fatalf("stale index not reported: %+v", rep)
	}
	if rep.RebootRequired {
		t.Error("absent marker must not ask for a reboot")
	}
	if rep.Upgradable != 0 {
		t.Errorf("upgradable = %d", rep.Upgradable)
	}
	if rep.ListsAgeSec < 259100 || rep.ListsAgeSec > 259300 {
		t.Errorf("index age = %d, want ~3 days", rep.ListsAgeSec)
	}
	if !strings.Contains(log, "已过期") || !strings.Contains(log, "天") {
		t.Errorf("stale read must say how old the index is:\n%s", log)
	}
	if !strings.Contains(log, "当前索引下没有可升级的软件包") {
		t.Errorf("empty result must be stated as empty:\n%s", log)
	}
}

// Unreadable timestamps are the same trust problem as old ones.
func TestCheckWithoutReadableIndex(t *testing.T) {
	rep, log := check(context.Background(),
		func(context.Context, string, ...string) (string, error) { return upgradableFixture, nil },
		func(name string) (string, error) { return "/usr/bin/" + name, nil },
		filepath.Join(t.TempDir(), "missing"), filepath.Join(t.TempDir(), "missing"), time.Now)
	if rep.ListsAgeSec != -1 || !rep.StaleIndex {
		t.Fatalf("unknown index age must read as stale: %+v", rep)
	}
	if rep.Upgradable != 3 {
		t.Errorf("the parsed list is still usable: %+v", rep)
	}
	if !strings.Contains(log, "读不到软件包索引时间") {
		t.Errorf("log must explain the unknown: %s", log)
	}
}

// apt exits non-zero when something is held back, which does not make the list wrong.
func TestCheckKeepsTheListWhenAptWarns(t *testing.T) {
	rep, log := check(context.Background(),
		func(context.Context, string, ...string) (string, error) {
			return upgradableFixture, errors.New("exit status 100")
		},
		func(name string) (string, error) { return "/usr/bin/" + name, nil },
		freshIndex(t), "", time.Now)
	if rep.Upgradable != 3 {
		t.Fatalf("warning discarded the list: %+v", rep)
	}
	if !strings.Contains(log, "apt list 警告") {
		t.Errorf("warning must still be visible to the operator:\n%s", log)
	}
}

// A read that runs apt must not outlive the request that asked for it.
func TestCheckHonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, log := check(ctx,
		func(ctx context.Context, _ string, _ ...string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
		func(name string) (string, error) { return "/usr/bin/" + name, nil },
		freshIndex(t), "", time.Now)
	if !strings.Contains(log, "apt list 警告") {
		t.Errorf("cancelled read must report what it could not finish:\n%s", log)
	}
}

// The report is stored by decoding it into domain.OSUpdateState — the same type an agent's
// os-check fills — so a renamed tag would silently zero the drawer's counts instead of
// failing loudly.
func TestReportDecodesIntoTheStoredState(t *testing.T) {
	rep := Report{
		Available: true, LastCheck: 1700000100, Upgradable: 1, RebootRequired: true,
		Packages:       []domain.OSPackage{{Name: "curl", Current: "7.88.1-1", Candidate: "7.88.1-2"}},
		RefreshCommand: UpgradeCommand,
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	var st domain.OSUpdateState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	if st.LastCheck != 1700000100 || !st.RebootRequired {
		t.Fatalf("stored state lost its stamp: %+v", st)
	}
	if len(st.Packages) != 1 || st.Packages[0].Name != "curl" || st.Packages[0].Candidate != "7.88.1-2" {
		t.Fatalf("stored packages = %+v", st.Packages)
	}
}

func freshIndex(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "lists")
	writeIndex(t, dir, "fresh_main_binary-amd64.Packages", time.Minute)
	return dir
}

func writeIndex(t *testing.T, dir, name string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("Package: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-age)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(fmt.Errorf("chtimes %s: %w", path, err))
	}
}
