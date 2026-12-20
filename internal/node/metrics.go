package node

import (
	"database/sql"
	"time"
)

// The metrics-history ring (T21①). The heartbeat path already stores the current
// whole-machine numbers on the nodes row; this keeps a bounded 7-day series of them so
// the console can draw a trend line. Sampling is gated by metricsSampleInterval so a
// chatty heartbeat (every few seconds) writes at most one row per window per node, and
// the table is pruned on every accepted sample by both a 7-day horizon and a hard
// per-node cap that guards against any sampling-rate change.
const (
	metricsSampleInterval = 5 * time.Minute
	metricsHistoryHorizon = 7 * 24 * time.Hour
	// metricsHistoryCap bounds rows per node. 7d at one sample / 5min is 2016; the
	// cap sits just above that so the horizon is the usual trigger and the cap only
	// backstops a burst.
	metricsHistoryCap = 2100
	// metricsDefaultLimit is returned when a caller asks for no explicit limit.
	metricsDefaultLimit = metricsHistoryCap
)

// MetricsSample is one point on a node's history curve. The columns mirror what the
// nodes row carries, sampled at ts (unix seconds).
type MetricsSample struct {
	TS         int64   `json:"ts"`
	CPU        float64 `json:"cpu"`
	MemMB      float64 `json:"mem_mb"`
	TempC      float64 `json:"temp_c"`
	AgentCPU   float64 `json:"agent_cpu"`
	AgentMemMB float64 `json:"agent_mem_mb"`
}

// sampleMetrics appends a metrics-history row when the last sample for the node is
// older than metricsSampleInterval, then trims the ring. It runs inside the heartbeat
// transaction so a sample and its node-row update commit together, and the gate reads
// the newest stored ts rather than process-local state (so it is correct across
// restarts and multiple server instances). A node sampled for the first time is
// recorded immediately.
func (s *Service) sampleMetrics(tx *sql.Tx, nodeID string, hb Heartbeat, now int64) error {
	if nodeID == "" {
		return nil
	}
	var last int64
	err := tx.QueryRow(`SELECT COALESCE(MAX(ts), 0) FROM node_metrics_history WHERE node_id=?`, nodeID).Scan(&last)
	if err != nil {
		return err
	}
	if last != 0 && uint64(now-last) < uint64(metricsSampleInterval.Seconds()) {
		return nil
	}
	if _, err := tx.Exec(`INSERT INTO node_metrics_history
		(node_id,ts,cpu,mem_mb,temp_c,agent_cpu,agent_mem_mb) VALUES(?,?,?,?,?,?,?)`,
		nodeID, now, hb.CPU, hb.MemMB, hb.TempC, hb.AgentCPU, hb.AgentMemMB); err != nil {
		return err
	}
	// Horizon prune first (cheap, index on ts), then the per-node cap as a backstop.
	if _, err := tx.Exec(`DELETE FROM node_metrics_history WHERE ts < ?`, now-int64(metricsHistoryHorizon.Seconds())); err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM node_metrics_history WHERE node_id=? AND ts NOT IN
		(SELECT ts FROM node_metrics_history WHERE node_id=? ORDER BY ts DESC LIMIT ?)`,
		nodeID, nodeID, metricsHistoryCap)
	return err
}

// MetricsHistory returns a node's sampled metrics, oldest first, capped to the most
// recent limit points (limit <= 0 uses metricsDefaultLimit). The console draws the
// 7-day curve from this read-only view.
func (s *Service) MetricsHistory(nodeID string, limit int) ([]MetricsSample, error) {
	if limit <= 0 || limit > metricsHistoryCap {
		limit = metricsDefaultLimit
	}
	// Take the newest `limit` rows (so an over-long window is truncated from the
	// old end) then re-order ascending for plotting.
	rows, err := s.db.Query(`SELECT ts,cpu,mem_mb,temp_c,agent_cpu,agent_mem_mb FROM (
		SELECT * FROM node_metrics_history WHERE node_id=? ORDER BY ts DESC LIMIT ?
		) ORDER BY ts ASC`, nodeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MetricsSample{}
	for rows.Next() {
		var m MetricsSample
		if err := rows.Scan(&m.TS, &m.CPU, &m.MemMB, &m.TempC, &m.AgentCPU, &m.AgentMemMB); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
