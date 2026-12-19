package alerts

import (
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/domain"
	"hifihub/server/internal/store"
)

func openStore(t *testing.T, path string) *Service {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &Service{db: st.DB}
}

func count(t *testing.T, s *Service, status string) int {
	t.Helper()
	list, err := s.List(status)
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

// raise fires one rule and returns the alert it opened.
func raise(t *testing.T, s *Service, kind, nodeID string, at int64) domain.Alert {
	t.Helper()
	raised, err := s.upsertOpen(kind, nodeID, domain.SeverityCritical, kind+" "+nodeID, at)
	if err != nil || !raised {
		t.Fatalf("raise kind=%s node=%s raised=%v err=%v", kind, nodeID, raised, err)
	}
	list, err := s.List(domain.AlertOpen)
	if err != nil || len(list) != 1 {
		t.Fatalf("open alerts=%d err=%v", len(list), err)
	}
	return list[0]
}

// ackThenSetAckAt acknowledges the alert and pins the clock used by the window.
func ackThenSetAckAt(t *testing.T, s *Service, id string, at int64) {
	t.Helper()
	if _, err := s.Ack(id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE alerts SET ack_at=? WHERE id=?`, at, id); err != nil {
		t.Fatal(err)
	}
}

func TestAckSilencesOnlyItsOwnKindAndNode(t *testing.T) {
	now := time.Now().Unix()
	s := openStore(t, filepath.Join(t.TempDir(), "alerts.db"))
	a := raise(t, s, KindRebootRequired, "n-1", now)
	if _, err := s.Ack(a.ID); err != nil {
		t.Fatal(err)
	}

	// The same node failing the same rule again inside the window raises nothing at all.
	if raised, err := s.upsertOpen(KindRebootRequired, "n-1", domain.SeverityCritical, "still pending", now+3600); err != nil || raised {
		t.Fatalf("silenced repeat raised=%v err=%v", raised, err)
	}
	if got := count(t, s, domain.AlertOpen); got != 0 {
		t.Fatalf("open alerts after a silenced repeat = %d, want the bell to stay clear", got)
	}
	if got := count(t, s, domain.AlertAck); got != 1 {
		t.Fatalf("acked alerts = %d, want the acknowledged entry kept", got)
	}

	// Another node, and another rule on the same node, are separate silence keys.
	for _, probe := range []struct{ kind, node string }{{KindRebootRequired, "n-2"}, {KindSeatsFull, "n-1"}} {
		if raised, err := s.upsertOpen(probe.kind, probe.node, domain.SeverityWarning, probe.kind, now+3600); err != nil || !raised {
			t.Fatalf("kind=%s node=%s raised=%v err=%v", probe.kind, probe.node, raised, err)
		}
	}
	if got := count(t, s, domain.AlertOpen); got != 2 {
		t.Fatalf("open alerts for other keys = %d, want 2", got)
	}
}

func TestAckSilenceWindowBoundary(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "alerts.db"))
	ackedAt := int64(1_700_000_000)
	a := raise(t, s, KindRebootRequired, "n-1", ackedAt)
	ackThenSetAckAt(t, s, a.ID, ackedAt)

	for _, probe := range []struct {
		name  string
		now   int64
		quiet bool
	}{
		{"one second before the window ends", ackedAt + AckSilenceSeconds - 1, true},
		{"exactly when the window ends", ackedAt + AckSilenceSeconds, false},
		{"after the window ended", ackedAt + AckSilenceSeconds + 7200, false},
	} {
		quiet, err := s.silenced(KindRebootRequired, "n-1", probe.now)
		if err != nil || quiet != probe.quiet {
			t.Fatalf("%s: quiet=%v want=%v err=%v", probe.name, quiet, probe.quiet, err)
		}
	}

	// A fault still burning when the window closes raises once again.
	if raised, err := s.upsertOpen(KindRebootRequired, "n-1", domain.SeverityCritical, "still pending", ackedAt+AckSilenceSeconds); err != nil || !raised {
		t.Fatalf("expired window raised=%v err=%v", raised, err)
	}
	if got := count(t, s, domain.AlertOpen); got != 1 {
		t.Fatalf("open alerts after expiry = %d, want 1", got)
	}
}

func TestAckSilenceIsNotExtendedByRepeatedScans(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "alerts.db"))
	ackedAt := int64(1_700_000_000)
	a := raise(t, s, KindRebootRequired, "n-1", ackedAt)
	ackThenSetAckAt(t, s, a.ID, ackedAt)
	for at := ackedAt + 60; at < ackedAt+AckSilenceSeconds; at += 900 {
		if raised, err := s.upsertOpen(KindRebootRequired, "n-1", domain.SeverityCritical, "pending", at); err != nil || raised {
			t.Fatalf("at %d raised=%v err=%v", at, raised, err)
		}
	}
	quiet, err := s.silenced(KindRebootRequired, "n-1", ackedAt+AckSilenceSeconds)
	if err != nil || quiet {
		t.Fatalf("silence was extended by the repeats: quiet=%v err=%v", quiet, err)
	}
	var ackAt int64
	if err := s.db.QueryRow(`SELECT ack_at FROM alerts WHERE id=?`, a.ID).Scan(&ackAt); err != nil {
		t.Fatal(err)
	}
	if ackAt != ackedAt {
		t.Fatalf("ack_at moved to %d, want the window anchored on the click", ackAt)
	}
}

func TestResolveEndsTheSilenceWindow(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "alerts.db"))
	ackedAt := int64(1_700_000_000)
	a := raise(t, s, KindRebootRequired, "n-1", ackedAt)
	ackThenSetAckAt(t, s, a.ID, ackedAt)
	if _, err := s.Resolve(a.ID); err != nil {
		t.Fatal(err)
	}
	// A resolved key is a fresh event, even one second after the acknowledgement.
	if raised, err := s.upsertOpen(KindRebootRequired, "n-1", domain.SeverityCritical, "pending again", ackedAt+1); err != nil || !raised {
		t.Fatalf("after resolve raised=%v err=%v", raised, err)
	}
	if got := count(t, s, domain.AlertResolved); got != 1 {
		t.Fatalf("resolved alerts = %d, want the resolved entry kept", got)
	}
}

func TestAckSilenceSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{db: st.DB}
	now := time.Now().Unix()
	a := raise(t, s, KindRebootRequired, "n-1", now)
	if _, err := s.Ack(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	again := openStore(t, path)
	if raised, err := again.upsertOpen(KindRebootRequired, "n-1", domain.SeverityCritical, "pending", time.Now().Unix()); err != nil || raised {
		t.Fatalf("after restart raised=%v err=%v", raised, err)
	}
	if got := count(t, again, domain.AlertOpen); got != 0 {
		t.Fatalf("open alerts after restart = %d, want the window kept on disk", got)
	}
}

func TestVolumePendingAlertLifecycle(t *testing.T) {
	now := time.Now().Unix()
	s := openStore(t, filepath.Join(t.TempDir(), "alerts.db"))
	raised, err := s.upsertOpen(KindVolumePending, "usb-1", domain.SeverityInfo, "发现 U 盘 A", now)
	if err != nil || !raised {
		t.Fatalf("first raise: raised=%v err=%v", raised, err)
	}
	// Still pending: refreshed in place, no duplicate row.
	if _, err := s.upsertOpen(KindVolumePending, "usb-1", domain.SeverityInfo, "发现 U 盘 A", now+60); err != nil {
		t.Fatal(err)
	}
	if got := count(t, s, domain.AlertOpen); got != 1 {
		t.Fatalf("open alerts = %d, want 1", got)
	}
	// The volume is still on the pending list: the alert stays open.
	if err := s.resolvePendingVolumes(map[string]bool{"usb-1": true}); err != nil {
		t.Fatal(err)
	}
	if got := count(t, s, domain.AlertOpen); got != 1 {
		t.Fatalf("open alerts after keep = %d, want 1", got)
	}
	// Mounted/ignored/removed: pending list no longer carries it, so the
	// notice is auto-resolved on the next scan.
	if err := s.resolvePendingVolumes(map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if got := count(t, s, domain.AlertOpen); got != 0 {
		t.Fatalf("open alerts after resolve = %d, want 0", got)
	}
}

func TestVolumeSizeText(t *testing.T) {
	if got := volumeSizeText(0); got != "容量未知" {
		t.Errorf("zero = %q", got)
	}
	if got := volumeSizeText(32 * 1024 * 1024 * 1024); got != "32GB" {
		t.Errorf("32GiB = %q", got)
	}
	if got := volumeSizeText(512 * 1024 * 1024); got != "512MB" {
		t.Errorf("512MiB = %q", got)
	}
}

// healthNode builds one fleet row for scanNodeHealth; kind defaults to an agent
// terminal because the local host and DLNA renderers must never raise these.
func healthNode(id string) domain.Node {
	return domain.Node{NodeID: id, Alias: id, Kind: domain.NodeKindAgent,
		Status: domain.NodeOnline, LastSeen: time.Now().Unix(), OfflineAfter: 90}
}

func listKinds(t *testing.T, s *Service, status string) map[string]int {
	t.Helper()
	list, err := s.List(status)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, a := range list {
		out[a.Kind]++
	}
	return out
}

func TestNodeOfflineAlert(t *testing.T) {
	now := time.Now().Unix()
	s := openStore(t, filepath.Join(t.TempDir(), "alerts.db"))
	n := healthNode("n-1")
	n.Status = domain.NodeOffline

	if count, err := s.scanNodeHealth([]domain.Node{n}, now); err != nil || count != 1 {
		t.Fatalf("offline raise count=%d err=%v", count, err)
	}
	if got := listKinds(t, s, domain.AlertOpen); got[KindNodeOffline] != 1 || len(got) != 1 {
		t.Fatalf("open alerts = %v, want one %s", got, KindNodeOffline)
	}
	// A still-offline node refreshes the same row instead of opening another.
	if count, err := s.scanNodeHealth([]domain.Node{n}, now+60); err != nil || count != 1 {
		t.Fatalf("repeat count=%d err=%v", count, err)
	}
	if got := listKinds(t, s, domain.AlertOpen); got[KindNodeOffline] != 1 {
		t.Fatalf("open alerts after repeat = %v", got)
	}
	// Acknowledging silences the kind+node for the whole window.
	open, err := s.List(domain.AlertOpen)
	if err != nil || len(open) != 1 {
		t.Fatalf("list open: %v %v", open, err)
	}
	ackThenSetAckAt(t, s, open[0].ID, now+60)
	if count, err := s.scanNodeHealth([]domain.Node{n}, now+120); err != nil || count != 0 {
		t.Fatalf("silenced offline count=%d err=%v", count, err)
	}
	if got := listKinds(t, s, domain.AlertOpen); len(got) != 0 {
		t.Fatalf("open alerts inside the silence window = %v", got)
	}
	// Resolving ends the silence window early. Back online, nothing raises; a
	// heartbeat that merely aged past offline_after raises again through the
	// sweep's own predicate while the row is still shown online.
	if _, err := s.Resolve(open[0].ID); err != nil {
		t.Fatal(err)
	}
	n.Status = domain.NodeOnline
	n.LastSeen = now + 120
	if count, err := s.scanNodeHealth([]domain.Node{n}, now+180); err != nil || count != 0 {
		t.Fatalf("online count=%d err=%v", count, err)
	}
	n.LastSeen = now + 180 - int64(n.OfflineAfter) - 1
	if count, err := s.scanNodeHealth([]domain.Node{n}, now+180); err != nil || count != 1 {
		t.Fatalf("stale-heartbeat count=%d err=%v, want the sweep predicate to raise", count, err)
	}
}

func TestNodeTempAlert(t *testing.T) {
	now := time.Now().Unix()
	s := openStore(t, filepath.Join(t.TempDir(), "alerts.db"))
	n := healthNode("n-1")
	n.TempC = NodeTempThresholdC // exactly at the threshold counts as over

	if count, err := s.scanNodeHealth([]domain.Node{n}, now); err != nil || count != 1 {
		t.Fatalf("temp raise count=%d err=%v", count, err)
	}
	if got := listKinds(t, s, domain.AlertOpen); got[KindNodeTemp] != 1 || len(got) != 1 {
		t.Fatalf("open alerts = %v, want one %s", got, KindNodeTemp)
	}
	// Acknowledgement hysteresis: still hot, but quiet inside the window.
	open, _ := s.List(domain.AlertOpen)
	ackThenSetAckAt(t, s, open[0].ID, now)
	if count, err := s.scanNodeHealth([]domain.Node{n}, now+60); err != nil || count != 0 {
		t.Fatalf("silenced temp count=%d err=%v", count, err)
	}
	if got := listKinds(t, s, domain.AlertOpen); len(got) != 0 {
		t.Fatalf("open alerts inside the silence window = %v", got)
	}
	// Cooling below the threshold auto-resolves the acknowledged row's kind.
	n.TempC = NodeTempThresholdC - 1
	n.LastSeen = now + 120
	if _, err := s.scanNodeHealth([]domain.Node{n}, now+120); err != nil {
		t.Fatal(err)
	}
	if got := listKinds(t, s, domain.AlertAck); got[KindNodeTemp] != 1 {
		t.Fatalf("acked alerts = %v, want the entry kept", got)
	}
}

func TestNodeCPUAlert(t *testing.T) {
	now := time.Now().Unix()
	s := openStore(t, filepath.Join(t.TempDir(), "alerts.db"))
	n := healthNode("n-1")
	n.CPU = NodeCPUThresholdPct

	if count, err := s.scanNodeHealth([]domain.Node{n}, now); err != nil || count != 1 {
		t.Fatalf("cpu raise count=%d err=%v", count, err)
	}
	if got := listKinds(t, s, domain.AlertOpen); got[KindNodeCPU] != 1 || len(got) != 1 {
		t.Fatalf("open alerts = %v, want one %s", got, KindNodeCPU)
	}
	open, _ := s.List(domain.AlertOpen)
	ackThenSetAckAt(t, s, open[0].ID, now)
	if count, err := s.scanNodeHealth([]domain.Node{n}, now+60); err != nil || count != 0 {
		t.Fatalf("silenced cpu count=%d err=%v", count, err)
	}
	// Resolving ends the silence window; recovery leaves nothing open, and a new
	// spike afterwards is a fresh event.
	if _, err := s.Resolve(open[0].ID); err != nil {
		t.Fatal(err)
	}
	n.CPU = 10
	// Heartbeats keep arriving: without this the node would cross OfflineAfter
	// and node_offline would join the count, masking the CPU semantics.
	n.LastSeen = now + 120
	if _, err := s.scanNodeHealth([]domain.Node{n}, now+120); err != nil {
		t.Fatal(err)
	}
	if got := listKinds(t, s, domain.AlertResolved); got[KindNodeCPU] != 1 {
		t.Fatalf("resolved alerts = %v, want the recovered entry", got)
	}
	n.CPU = 95
	if count, err := s.scanNodeHealth([]domain.Node{n}, now+180); err != nil || count != 1 {
		t.Fatalf("re-spike count=%d err=%v", count, err)
	}
}

// The host row and DLNA renderers never raise node health alerts: the host has
// no agent heartbeat to miss, and a switched-off renderer is a normal state.
func TestNodeHealthSkipsHostAndDLNA(t *testing.T) {
	now := time.Now().Unix()
	s := openStore(t, filepath.Join(t.TempDir(), "alerts.db"))
	host := healthNode("local")
	host.Kind, host.Status = domain.NodeKindLocal, domain.NodeOffline
	dlna := healthNode("n-dlna")
	dlna.Kind, dlna.Status, dlna.TempC, dlna.CPU = domain.NodeKindDLNA, domain.NodeOffline, 99, 99
	if count, err := s.scanNodeHealth([]domain.Node{host, dlna}, now); err != nil || count != 0 {
		t.Fatalf("count=%d err=%v, want silence for host and dlna rows", count, err)
	}
	if got := listKinds(t, s, domain.AlertOpen); len(got) != 0 {
		t.Fatalf("open alerts = %v, want none", got)
	}
}
