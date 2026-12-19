// Package alerts implements deduplicated operational messages and the rule scan
// (FR-7.1): pending reboots, license expiry, full seats, update lifecycle,
// music-source health and disk pressure.
package alerts

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/commands"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/library"
	"hifihub/server/internal/license"
	"hifihub/server/internal/metrics"
	"hifihub/server/internal/node"
	"hifihub/server/internal/store"
	"hifihub/server/internal/update"
)

// Alert kinds produced by Scan.
const (
	KindRebootRequired    = "reboot_required"
	KindLicenseExpired    = "license_expired"
	KindLicenseExpiring   = "license_expiring"
	KindSeatsFull         = "seats_full"
	KindUpdateAvailable   = "update_available"
	KindUpdateApplied     = "update_applied"
	KindUpdateFailed      = "update_failed"
	KindMountAnomaly      = "mount_anomaly"
	KindVolumePending     = "volume_pending"
	KindDiskSpace         = "disk_space"
	KindFleetUpdateFailed = "fleet_update_failed"
	// Terminal health rules (T21①): a node the offline sweep has given up on,
	// and the whole-machine temperature/CPU thresholds from its last heartbeat.
	KindNodeOffline = "node_offline"
	KindNodeTemp    = "node_temp"
	KindNodeCPU     = "node_cpu"
)

// Default terminal-health thresholds. 80°C is where a passively cooled terminal
// starts throttling, and a machine pinned at 90% CPU cannot keep a ZAT stream
// fed; both are deliberately conservative defaults, not tuned per hardware.
const (
	NodeTempThresholdC  = 80.0
	NodeCPUThresholdPct = 90.0
)

// AckSilenceSeconds is the quiet window that an acknowledgement opens for its
// node and kind: while it runs a still-failing rule neither raises a new open
// alert nor repeats the notification. The window lives in alerts.ack_at, so it
// survives a restart without extra state. Resolving an alert ends the window
// early because the next occurrence of a resolved alert is a new event; a
// recovery that nobody resolved does not, which keeps a flapping link from
// turning the window back into a stream.
const AckSilenceSeconds = 24 * 60 * 60

// Service reads/writes the alerts table and scans alert rules.
type Service struct {
	db      *sql.DB
	nodes   *node.Service
	lic     *license.Service
	cmds    *commands.Service
	upd     *update.Service
	lib     *library.Service
	dataDir string
}

// New creates an alerts service.
func New(s *store.Store, n *node.Service, l *license.Service, c *commands.Service, dataDir string) *Service {
	return &Service{db: s.DB, nodes: n, lic: l, cmds: c, dataDir: dataDir}
}

// SetUpdateService wires the update service for lifecycle alerts.
func (s *Service) SetUpdateService(u *update.Service) {
	s.upd = u
}

// SetLibraryService wires the library service for mount health alerts.
func (s *Service) SetLibraryService(l *library.Service) {
	s.lib = l
}

const alertCols = `id,first_at,CASE WHEN COALESCE(kind,'')='' THEN rule ELSE kind END,
	severity,COALESCE(node_id,''),COALESCE(message,''),COALESCE(status,'open'),
	COALESCE(ack_at,0),COALESCE(resolved_at,0)`

func scanAlert(row interface{ Scan(...any) error }) (domain.Alert, error) {
	var a domain.Alert
	err := row.Scan(&a.ID, &a.At, &a.Kind, &a.Severity, &a.NodeID, &a.Message,
		&a.Status, &a.AckAt, &a.ResolvedAt)
	return a, err
}

// List returns alerts newest first, optionally filtered by status.
func (s *Service) List(status string) ([]domain.Alert, error) {
	q := `SELECT ` + alertCols + ` FROM alerts`
	args := []any{}
	if status != "" {
		q += ` WHERE status=?`
		args = append(args, status)
	}
	q += ` ORDER BY first_at DESC, rowid DESC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Alert{}
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Get returns one alert.
func (s *Service) Get(id string) (domain.Alert, error) {
	row := s.db.QueryRow(`SELECT `+alertCols+` FROM alerts WHERE id=?`, id)
	a, err := scanAlert(row)
	if errors.Is(err, sql.ErrNoRows) {
		return a, catalog.ErrNotFound
	}
	return a, err
}

// Ack acknowledges an open alert.
func (s *Service) Ack(id string) (domain.Alert, error) {
	a, err := s.Get(id)
	if err != nil {
		return a, err
	}
	if a.Status == domain.AlertResolved {
		return a, fmt.Errorf("消息已解决，无法确认")
	}
	if a.Status != domain.AlertAck {
		if _, err := s.db.Exec(`UPDATE alerts SET status=?,ack_at=? WHERE id=?`,
			domain.AlertAck, time.Now().Unix(), id); err != nil {
			return a, err
		}
	}
	return s.Get(id)
}

// Resolve marks an alert resolved.
func (s *Service) Resolve(id string) (domain.Alert, error) {
	a, err := s.Get(id)
	if err != nil {
		return a, err
	}
	if a.Status != domain.AlertResolved {
		if _, err := s.db.Exec(`UPDATE alerts SET status=?,resolved_at=? WHERE id=?`,
			domain.AlertResolved, time.Now().Unix(), id); err != nil {
			return a, err
		}
	}
	return s.Get(id)
}

// AckAll acknowledges every open alert, returning the affected count.
func (s *Service) AckAll() (int64, error) {
	res, err := s.db.Exec(`UPDATE alerts SET status=?,ack_at=? WHERE status=?`,
		domain.AlertAck, time.Now().Unix(), domain.AlertOpen)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Scan evaluates all alert rules and upserts deduplicated open alerts. It
// returns the number of active conditions found.
func (s *Service) Scan() (int, error) {
	now := time.Now().Unix()
	count := 0
	nodes, err := s.nodes.List()
	if err != nil {
		return 0, err
	}
	health, err := s.scanNodeHealth(nodes, now)
	if err != nil {
		return count, err
	}
	count += health
	for _, n := range nodes {
		st, err := s.cmds.OSUpdates(n.NodeID)
		if err == nil && st.RebootRequired {
			raised, err := s.upsertOpen(KindRebootRequired, n.NodeID, domain.SeverityWarning,
				fmt.Sprintf("终端 %s 系统更新后需要重启", n.Alias), now)
			if err != nil {
				return count, err
			}
			if raised {
				count++
			}
		}
	}
	lic, err := s.lic.Get()
	if err != nil {
		return count, err
	}
	switch lic.Status {
	case domain.LicenseExpired:
		raised, err := s.upsertOpen(KindLicenseExpired, "", domain.SeverityCritical,
			fmt.Sprintf("许可证已过期，已回退内置授权（%d 台终端），请及时续期", license.BuiltinSeats), now)
		if err != nil {
			return count, err
		}
		if raised {
			count++
		}
	case domain.LicenseActivated:
		if remain := lic.ExpiresAt - now; remain <= 7*86400 {
			days := remain / 86400
			if days < 0 {
				days = 0
			}
			raised, err := s.upsertOpen(KindLicenseExpiring, "", domain.SeverityWarning,
				fmt.Sprintf("许可证将在 %d 天内到期，请及时续期", days), now)
			if err != nil {
				return count, err
			}
			if raised {
				count++
			}
		}
	}
	seats, licensed, err := s.lic.SeatLimit()
	if err != nil {
		return count, err
	}
	used, err := s.nodes.AuthorizedCount()
	if err != nil {
		return count, err
	}
	if used >= seats {
		msg := fmt.Sprintf("内置授权席位已满（%d/%d），激活许可证可授权更多终端", used, seats)
		if licensed {
			msg = fmt.Sprintf("许可证席位已满（%d/%d），新终端将无法授权", used, seats)
		}
		raised, err := s.upsertOpen(KindSeatsFull, "", domain.SeverityWarning, msg, now)
		if err != nil {
			return count, err
		}
		if raised {
			count++
		}
	}
	// Update lifecycle alerts.
	if s.upd != nil {
		st := s.upd.ServerStatus()
		if st.Available && (!st.AutoApply || st.State == "waiting_idle") {
			msg := fmt.Sprintf("新版本 %s 可用", st.Latest)
			if !st.AutoApply {
				msg += "，自动升级已关闭"
			} else if st.State == "waiting_idle" {
				msg += "，等待空闲后自动升级"
			}
			raised, err := s.upsertOpen(KindUpdateAvailable, "", domain.SeverityInfo, msg, now)
			if err != nil {
				return count, err
			}
			if raised {
				count++
			}
		} else {
			// Auto-resolve update_available when condition clears.
			if err := s.resolveByKind(KindUpdateAvailable, ""); err != nil {
				return count, err
			}
		}
		if st.State == "idle" && st.Latest != "" && st.Current == st.Latest {
			// Restart completed successfully — raise a transient info alert.
			raised, err := s.upsertOpen(KindUpdateApplied, "", domain.SeverityInfo,
				fmt.Sprintf("已升级到 %s", st.Current), now)
			if err != nil {
				return count, err
			}
			if raised {
				count++
			}
			// Immediately resolve it — this is a success notification, not a persistent condition.
			if err := s.resolveByKind(KindUpdateApplied, ""); err != nil {
				return count, err
			}
		}
		if st.State == "failed" {
			msg := "升级失败"
			if st.LastError != "" {
				msg += "：" + st.LastError
			}
			raised, err := s.upsertOpen(KindUpdateFailed, "", domain.SeverityWarning, msg, now)
			if err != nil {
				return count, err
			}
			if raised {
				count++
			}
		} else {
			// Auto-resolve update_failed when condition clears.
			if err := s.resolveByKind(KindUpdateFailed, ""); err != nil {
				return count, err
			}
		}
	}
	// Mount health alerts.
	if s.lib != nil {
		mounts, err := s.lib.ListMounts()
		if err != nil {
			return count, err
		}
		for _, m := range mounts {
			if m.Status == "error" {
				msg := fmt.Sprintf("音乐源 %s 异常", m.Share)
				if m.Detail != "" {
					msg += "：" + m.Detail
				}
				raised, err := s.upsertOpen(KindMountAnomaly, m.ID, domain.SeverityWarning, msg, now)
				if err != nil {
					return count, err
				}
				if raised {
					count++
				}
			} else {
				// Auto-resolve when mount recovers.
				if err := s.resolveByKind(KindMountAnomaly, m.ID); err != nil {
					return count, err
				}
			}
		}
	}
	// USB discovery prompts: every pending volume keeps one open info alert
	// (keyed by volume UUID) until the operator mounts or ignores it. Ignoring
	// and confirmation both remove the row from the pending list, which is what
	// auto-resolves the notice here.
	if s.lib != nil {
		discoveries, err := s.lib.ListDiscoveredVolumes()
		if err != nil {
			return count, err
		}
		pending := map[string]bool{}
		for _, d := range discoveries {
			if d.State != library.DiscoveryPending {
				continue
			}
			pending[d.UUID] = true
			name := d.Label
			if name == "" {
				name = d.MountPoint
			}
			msg := "发现 U 盘 " + name + "（" + volumeSizeText(d.TotalBytes)
			if d.FsType != "" {
				msg += " " + d.FsType
			}
			msg += "），等待确认是否添加为音乐源"
			raised, err := s.upsertOpen(KindVolumePending, d.UUID, domain.SeverityInfo, msg, now)
			if err != nil {
				return count, err
			}
			if raised {
				count++
			}
		}
		if err := s.resolvePendingVolumes(pending); err != nil {
			return count, err
		}
	}
	// Disk pressure alerts.
	targets := []metrics.DiskTarget{{Path: s.dataDir, Kind: "data"}}
	if s.lib != nil {
		mounts, err := s.lib.ListMounts()
		if err != nil {
			return count, err
		}
		for _, m := range mounts {
			if m.Target != "" {
				targets = append(targets, metrics.DiskTarget{Path: m.Target, Kind: "music"})
			}
		}
	}
	disks := metrics.Disks(targets)
	for _, d := range disks {
		if d.Percent >= 97 {
			msg := fmt.Sprintf("磁盘 %s 使用率 %d%%，严重不足", d.Path, d.Percent)
			raised, err := s.upsertOpen(KindDiskSpace, d.Path, domain.SeverityCritical, msg, now)
			if err != nil {
				return count, err
			}
			if raised {
				count++
			}
		} else if d.Percent >= 90 {
			msg := fmt.Sprintf("磁盘 %s 使用率 %d%%，空间不足", d.Path, d.Percent)
			raised, err := s.upsertOpen(KindDiskSpace, d.Path, domain.SeverityWarning, msg, now)
			if err != nil {
				return count, err
			}
			if raised {
				count++
			}
		} else {
			// Auto-resolve when disk usage drops below threshold.
			if err := s.resolveByKind(KindDiskSpace, d.Path); err != nil {
				return count, err
			}
		}
	}
	// Fleet update failure alert.
	if s.upd != nil {
		fleetReport := s.upd.FleetStatus()
		for _, ns := range fleetReport.Nodes {
			if ns.State == "suspended" {
				msg := fmt.Sprintf("终端 %s 升级失败，已暂停", ns.NodeID)
				if ns.Detail != "" {
					msg += "：" + ns.Detail
				}
				raised, err := s.upsertOpen(KindFleetUpdateFailed, ns.NodeID, domain.SeverityWarning, msg, now)
				if err != nil {
					return count, err
				}
				if raised {
					count++
				}
			} else {
				// Auto-resolve when fleet update recovers.
				if err := s.resolveByKind(KindFleetUpdateFailed, ns.NodeID); err != nil {
					return count, err
				}
			}
		}
	}
	return count, nil
}

// scanNodeHealth applies the terminal-health rules over one fleet listing. The
// offline verdict is exactly SweepOffline's: a node the sweep already marked, or
// one whose heartbeat is older than its own offline_after window while still
// shown online (the sweep runs right before Scan in the server loop, so the two
// agree; the direct check keeps the rule honest even if the sweep is skipped).
// The host row is excluded for the same reason the sweep excludes it, and DLNA
// renderers are excluded because their liveness comes from discovery — a
// switched-off speaker is a normal state, not an incident. Every raise goes
// through upsertOpen, so an acknowledged kind+node stays quiet for
// AckSilenceSeconds; a cleared condition auto-resolves its open alert.
func (s *Service) scanNodeHealth(nodes []domain.Node, now int64) (int, error) {
	count := 0
	raise := func(kind, nodeID, severity, msg string) error {
		raised, err := s.upsertOpen(kind, nodeID, severity, msg, now)
		if raised {
			count++
		}
		return err
	}
	for _, n := range nodes {
		if domain.IsLocalNode(n) || domain.IsDLNANode(n) {
			continue
		}
		offline := n.Status == domain.NodeOffline ||
			(n.Status == domain.NodeOnline && n.LastSeen < now-int64(n.OfflineAfter))
		if offline {
			msg := fmt.Sprintf("终端 %s 已离线，超过 %d 秒无心跳", n.Alias, n.OfflineAfter)
			if err := raise(KindNodeOffline, n.NodeID, domain.SeverityWarning, msg); err != nil {
				return count, err
			}
		} else if err := s.resolveByKind(KindNodeOffline, n.NodeID); err != nil {
			return count, err
		}
		if n.TempC >= NodeTempThresholdC {
			msg := fmt.Sprintf("终端 %s 温度 %.0f°C，达到告警阈值 %.0f°C", n.Alias, n.TempC, NodeTempThresholdC)
			if err := raise(KindNodeTemp, n.NodeID, domain.SeverityCritical, msg); err != nil {
				return count, err
			}
		} else if err := s.resolveByKind(KindNodeTemp, n.NodeID); err != nil {
			return count, err
		}
		if n.CPU >= NodeCPUThresholdPct {
			msg := fmt.Sprintf("终端 %s 整机 CPU %.0f%%，达到告警阈值 %.0f%%", n.Alias, n.CPU, NodeCPUThresholdPct)
			if err := raise(KindNodeCPU, n.NodeID, domain.SeverityWarning, msg); err != nil {
				return count, err
			}
		} else if err := s.resolveByKind(KindNodeCPU, n.NodeID); err != nil {
			return count, err
		}
	}
	return count, nil
}

// upsertOpen refreshes an existing open alert of the same kind+node, or inserts a
// new one (dedup-open semantics). It reports whether the condition raised an
// alert; a condition still inside the quiet window opened by an acknowledgement
// leaves the table untouched.
func (s *Service) upsertOpen(kind, nodeID, severity, message string, now int64) (bool, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM alerts WHERE kind=? AND COALESCE(node_id,'')=? AND status=?`,
		kind, nodeID, domain.AlertOpen).Scan(&id)
	if err == nil {
		_, err = s.db.Exec(`UPDATE alerts SET last_at=?,count=count+1,message=?,severity=? WHERE id=?`,
			now, message, severity, id)
		return true, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	quiet, err := s.silenced(kind, nodeID, now)
	if err != nil || quiet {
		return false, err
	}
	_, err = s.db.Exec(`INSERT INTO alerts
		(id,rule,kind,severity,node_id,message,first_at,last_at,count,status,ack_at,resolved_at,acked_by)
		VALUES(?,?,?,?,?,?,?,?,1,?,0,0,'')`,
		"al-"+uuid.NewString(), kind, kind, severity, nodeID, message, now, now, domain.AlertOpen)
	return err == nil, err
}

// silenced reports whether an acknowledged alert still holds this kind and node
// quiet. A key acknowledged exactly AckSilenceSeconds ago is due again.
func (s *Service) silenced(kind, nodeID string, now int64) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM alerts WHERE kind=? AND COALESCE(node_id,'')=? AND status=?
		AND ack_at>? LIMIT 1`, kind, nodeID, domain.AlertAck, now-AckSilenceSeconds).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// resolveByKind marks all open alerts of the given kind and node as resolved.
// Used for auto-resolution when a condition clears.
func (s *Service) resolveByKind(kind, nodeID string) error {
	_, err := s.db.Exec(`UPDATE alerts SET status=?,resolved_at=? WHERE kind=? AND COALESCE(node_id,'')=? AND status=?`,
		domain.AlertResolved, time.Now().Unix(), kind, nodeID, domain.AlertOpen)
	return err
}

// resolvePendingVolumes closes volume_pending alerts whose UUID is no longer
// awaiting confirmation (mounted, ignored or removed since the last scan).
func (s *Service) resolvePendingVolumes(stillPending map[string]bool) error {
	rows, err := s.db.Query(`SELECT DISTINCT COALESCE(node_id,'') FROM alerts WHERE kind=? AND status=?`,
		KindVolumePending, domain.AlertOpen)
	if err != nil {
		return err
	}
	stale := []string{}
	for rows.Next() {
		var uuid string
		if err := rows.Scan(&uuid); err != nil {
			rows.Close()
			return err
		}
		if !stillPending[uuid] {
			stale = append(stale, uuid)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, uuid := range stale {
		if err := s.resolveByKind(KindVolumePending, uuid); err != nil {
			return err
		}
	}
	return nil
}

// volumeSizeText renders a capacity for the alert message; an unreadable
// capacity shows as unknown rather than a misleading zero.
func volumeSizeText(bytes int64) string {
	if bytes <= 0 {
		return "容量未知"
	}
	const gib = 1024 * 1024 * 1024
	const mib = 1024 * 1024
	if bytes >= gib {
		return fmt.Sprintf("%.0fGB", float64(bytes)/gib)
	}
	return fmt.Sprintf("%.0fMB", float64(bytes)/mib)
}

// Cleanup removes resolved or acknowledged alerts older than the given cutoff,
// plus audit log rows older than the cutoff. Returns the number of rows deleted.
func (s *Service) Cleanup(cutoff int64) (int64, error) {
	var total int64
	// Delete resolved/acked alerts older than cutoff.
	res, err := s.db.Exec(`DELETE FROM alerts WHERE (status=? OR status=?) AND COALESCE(resolved_at,ack_at,0)<?`,
		domain.AlertResolved, domain.AlertAck, cutoff)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		total += n
	}
	// Delete audit rows older than cutoff.
	res, err = s.db.Exec(`DELETE FROM audit WHERE at<?`, cutoff)
	if err != nil {
		return total, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		total += n
	}
	return total, nil
}
