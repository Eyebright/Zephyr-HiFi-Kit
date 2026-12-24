package node

import (
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/store"
)

func registerMetricNode(t *testing.T, s *Service) string {
	t.Helper()
	tok, _, err := s.IssueToken(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := s.Register(RegisterRequest{Token: tok, Alias: "m", Arch: "amd64"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return n.NodeID
}

// A burst of heartbeats inside one sampling window stores exactly one history row;
// only after metricsSampleInterval has elapsed does the next heartbeat add another.
func TestMetricsHistorySamplingWindow(t *testing.T) {
	s := newSvc(t)
	nodeID := registerMetricNode(t, s)

	if _, err := s.Heartbeat(nodeID, Heartbeat{CPU: 10}, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	// A second heartbeat seconds later is suppressed by the window gate.
	if _, err := s.Heartbeat(nodeID, Heartbeat{CPU: 99}, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.MetricsHistory(nodeID, 0); len(got) != 1 {
		t.Fatalf("within-window heartbeats stored %d samples, want 1", len(got))
	}

	// Rewind the stored sample past the window, then the next heartbeat adds a row.
	if _, err := s.db.Exec(`UPDATE node_metrics_history SET ts = ts - ? WHERE node_id=?`,
		int64((metricsSampleInterval + time.Minute).Seconds()), nodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Heartbeat(nodeID, Heartbeat{CPU: 30}, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	got, err := s.MetricsHistory(nodeID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("after window elapsed got %d samples, want 2", len(got))
	}
	if got[0].TS >= got[1].TS {
		t.Fatal("samples not ordered oldest-first")
	}
	if got[len(got)-1].CPU != 30 {
		t.Fatalf("newest sample CPU = %v, want 30", got[len(got)-1].CPU)
	}
}

// Rows older than the 7-day horizon are pruned when a sample is accepted.
func TestMetricsHistoryHorizonPrune(t *testing.T) {
	s := newSvc(t)
	nodeID := registerMetricNode(t, s)
	if _, err := s.Heartbeat(nodeID, Heartbeat{CPU: 5}, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Unix() - int64((metricsHistoryHorizon + time.Hour).Seconds())
	if _, err := s.db.Exec(`INSERT INTO node_metrics_history(node_id,ts,cpu) VALUES(?,?,?)`,
		nodeID, stale, 1); err != nil {
		t.Fatal(err)
	}
	// Rewind the fresh row so the next heartbeat is accepted and triggers the prune.
	if _, err := s.db.Exec(`UPDATE node_metrics_history SET ts = ts - ? WHERE node_id=? AND ts > ?`,
		int64((metricsSampleInterval + time.Minute).Seconds()), nodeID, stale); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Heartbeat(nodeID, Heartbeat{CPU: 6}, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM node_metrics_history WHERE ts < ?`, stale+1).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d stale row(s) survived the horizon prune", n)
	}
}

// The per-node cap is a hard ceiling: an accepted sample trims the ring so no node
// exceeds metricsHistoryCap rows, independent of the time horizon.
func TestMetricsHistoryCapTrim(t *testing.T) {
	s := newSvc(t)
	nodeID := registerMetricNode(t, s)
	// Seed cap + slack rows, all recent (inside the horizon) so only the cap can trim.
	base := time.Now().Unix() - int64(metricsHistoryCap+10)*60
	if _, err := s.db.Exec(`DELETE FROM node_metrics_history WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < metricsHistoryCap+5; i++ {
		if _, err := s.db.Exec(`INSERT INTO node_metrics_history(node_id,ts,cpu) VALUES(?,?,?)`,
			nodeID, base+int64(i)*60, float64(i)); err != nil {
			t.Fatal(err)
		}
	}
	// Rewind the newest row so the next heartbeat is accepted (window gate) and trims.
	if _, err := s.db.Exec(`UPDATE node_metrics_history SET ts = ? WHERE node_id=? AND ts = (SELECT MAX(ts) FROM node_metrics_history WHERE node_id=?)`,
		time.Now().Unix()-int64((metricsSampleInterval+time.Minute).Seconds()), nodeID, nodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Heartbeat(nodeID, Heartbeat{CPU: 1}, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM node_metrics_history WHERE node_id=?`, nodeID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count > metricsHistoryCap {
		t.Fatalf("ring exceeded cap: %d > %d", count, metricsHistoryCap)
	}
}

// Re-opening the database (re-running migrate) keeps the history table intact and the
// migration is a no-op — the schema uses CREATE TABLE IF NOT EXISTS.
func TestMetricsHistoryMigrationIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s := New(st, 45*time.Second)
	nodeID := registerMetricNode(t, s)
	if _, err := s.Heartbeat(nodeID, Heartbeat{CPU: 42}, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	// Re-open the same file: migrate runs again over the already-migrated schema.
	st2, err := store.Open(path)
	if err != nil {
		t.Fatalf("re-open after migrate: %v", err)
	}
	defer st2.Close()
	var count int
	if err := st2.DB.QueryRow(`SELECT COUNT(*) FROM node_metrics_history WHERE node_id=?`, nodeID).Scan(&count); err != nil {
		t.Fatalf("history table missing after reopen: %v", err)
	}
	if count != 1 {
		t.Fatalf("samples after reopen = %d, want 1 (not duplicated by migration)", count)
	}
}

// MetricsHistory limit returns only the most recent points, still ordered ascending.
func TestMetricsHistoryLimit(t *testing.T) {
	s := newSvc(t)
	nodeID := registerMetricNode(t, s)
	base := time.Now().Unix() - 1000
	for i := 0; i < 5; i++ {
		if _, err := s.db.Exec(`INSERT INTO node_metrics_history(node_id,ts,cpu) VALUES(?,?,?)`,
			nodeID, base+int64(i), float64(i)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.MetricsHistory(nodeID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].CPU != 3 || got[1].CPU != 4 {
		t.Fatalf("limit=2 returned %+v, want last two ascending (3,4)", got)
	}
}
