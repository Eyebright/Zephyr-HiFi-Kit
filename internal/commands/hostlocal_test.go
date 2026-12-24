package commands

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/netdiag"
	"hifihub/server/internal/node"
	"hifihub/server/internal/store"
)

// jsonBytes mirrors what an agent puts in the report body, so the test exercises the same
// decode path the stored state goes through.
func jsonBytes(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func hostHarness(t *testing.T) (*Service, string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	nodes := node.New(st, 90*time.Second)
	n, err := nodes.EnsureLocalHost(node.LocalHostInfo{Arch: "amd64", Distro: "Debian 12", ServerVersion: "1.00"})
	if err != nil {
		t.Fatal(err)
	}
	return New(st), n.NodeID
}

// The classification is the whole permission boundary for in-process execution, so it is
// pinned by identity rather than by a comment: a verb that writes must never join the
// read-only set by accident.
func TestLocalVerbClassification(t *testing.T) {
	cases := []struct {
		typ              string
		readOnly, change bool
	}{
		{domain.CommandNetdiag, true, false},
		{domain.CommandOSCheck, true, false},
		{domain.CommandOSUpgrade, false, true},
		{domain.CommandAptInstall, false, true},
		{domain.CommandAptSource, false, true},
		{domain.CommandAgentUpgrade, false, false},
		{domain.CommandAgentLogs, false, false},
		{"rm-rf", false, false},
	}
	for _, c := range cases {
		if got := LocalReadOnly(c.typ); got != c.readOnly {
			t.Errorf("LocalReadOnly(%q) = %v, want %v", c.typ, got, c.readOnly)
		}
		if got := HostChange(c.typ); got != c.change {
			t.Errorf("HostChange(%q) = %v, want %v", c.typ, got, c.change)
		}
	}
}

// A mutating verb on the host is refused for the reason that is actually true. Blaming a
// missing agent would send the operator looking for one to install.
func TestCreateRefusesHostChangesDistinctly(t *testing.T) {
	svc, id := hostHarness(t)
	if _, err := svc.Create(id, domain.CommandOSUpgrade, domain.CommandParams{Packages: []string{"curl"}}); !errors.Is(err, ErrHostChangeRefused) {
		t.Errorf("os-upgrade on host = %v, want the host-change refusal", err)
	}
	if _, err := svc.Create(id, domain.CommandAptSource, domain.CommandParams{}); !errors.Is(err, ErrHostChangeRefused) {
		t.Errorf("apt-source on host = %v, want the host-change refusal", err)
	}
	if _, err := svc.Create(id, domain.CommandAgentLogs, domain.CommandParams{}); !errors.Is(err, node.ErrLocalNode) {
		t.Errorf("agent-logs on host = %v, want the no-agent refusal", err)
	}
	if !IsHostChangeRefusal(ErrHostChangeRefused) {
		t.Error("the refusal must stay identifiable")
	}
}

// The queued row has to be visible to the same console poll an agent's command is, or the
// drawer would have nothing to watch.
func TestQueueLocalIsVisibleAndValidated(t *testing.T) {
	svc, id := hostHarness(t)

	if _, err := svc.QueueLocal(id, domain.CommandOSUpgrade); err == nil {
		t.Fatal("a mutating verb must not be queueable for in-process execution")
	}
	if _, err := svc.QueueLocal("node-never-seen", domain.CommandNetdiag); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("unknown node = %v, want not-found", err)
	}

	c, err := svc.QueueLocal(id, domain.CommandNetdiag)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != "pending" || c.NodeID != id || c.Type != domain.CommandNetdiag {
		t.Fatalf("queued row = %+v", c)
	}
	pending, err := svc.List(id, "pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].ID != c.ID {
		t.Fatalf("pending list = %+v", pending)
	}

	// The in-process report goes through the same Result path an agent's does, so the
	// stored netdiag row is filled identically.
	state, log := netdiag.Shape(1700000000, []domain.NetdiagResult{
		{Name: "dns", OK: true, Detail: "192.168.1.5", MS: 4},
	}), "网络诊断 @ 1700000000\n[OK] dns (4ms): 192.168.1.5\n"
	done, err := svc.Result(c.ID, "ok", log, jsonBytes(t, state))
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != "done" || done.ResultStatus != "ok" || done.FinishedAt == 0 {
		t.Fatalf("finished row = %+v", done)
	}
	stored, err := svc.NetDiag(id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.At != 1700000000 || len(stored.Results) != 1 || stored.Results[0].Name != "dns" {
		t.Fatalf("stored netdiag = %+v", stored)
	}
}

func TestQueueLocalStoresPackageCheck(t *testing.T) {
	svc, id := hostHarness(t)
	c, err := svc.QueueLocal(id, domain.CommandOSCheck)
	if err != nil {
		t.Fatal(err)
	}
	// Nothing checked yet: the drawer must see an empty state, not a fabricated one.
	if before, err := svc.OSUpdates(id); err != nil || before.LastCheck != 0 || before.Packages == nil || len(before.Packages) != 0 {
		t.Fatalf("osupdates before the check = %+v (%v)", before, err)
	}
	data := map[string]any{
		"last_check": 1700000100, "reboot_required": true,
		"packages": []domain.OSPackage{{Name: "curl", Current: "1", Candidate: "2"}},
	}
	if _, err := svc.Result(c.ID, "ok", "$ apt list --upgradable\n", jsonBytes(t, data)); err != nil {
		t.Fatal(err)
	}
	after, err := svc.OSUpdates(id)
	if err != nil {
		t.Fatal(err)
	}
	if after.LastCheck != 1700000100 || !after.RebootRequired || len(after.Packages) != 1 || after.Packages[0].Name != "curl" {
		t.Fatalf("osupdates after the check = %+v", after)
	}
}
