package node

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"time"

	"hifihub/server/internal/dlna"
	"hifihub/server/internal/domain"
)

// DLNADeviceHW is the single output a registered renderer contributes. A UPnP MediaRenderer is
// one playable thing, not a card with several sinks, and the device key has to survive a
// reboot and an address change — so it names the transport rather than the hardware.
const DLNADeviceHW = "upnp"

// ErrNotDLNA means a node id is not a registered renderer.
var ErrNotDLNA = errors.New("node: not a DLNA renderer")

// dlnaPresenceOfflineAfter is the offline threshold for renderer node rows. The heartbeat-derived
// threshold (3x the terminal heartbeat) is shorter than the discovery loop's presence interval,
// so a responding renderer would be marked offline between two M-SEARCH replies and play requests
// landing in that gap get rejected. Presence is the only heartbeat one of these rows can have, so
// its threshold derives from the discovery cadence instead: three passes tolerate two lost rounds,
// the same reasoning as dlna.PendingTTL.
const dlnaPresenceOfflineAfter = 3 * dlna.DefaultInterval

// ErrNotTerminal says a node is driven over the network by the server itself rather than by
// an agent it runs, so the remote-management machinery has nothing to talk to.
var ErrNotTerminal = errors.New("DLNA 推流设备不运行终端代理，无法远程管理")

// DLNACaps are the audio capabilities stored on one renderer's device row.
type DLNACaps struct {
	Formats []string `json:"formats"`
	MaxRate int      `json:"max_rate"`
	Gapless bool     `json:"gapless"`
}

// DLNARenderer is one registered UPnP renderer: its node row, its device key and the addresses
// needed to control it.
type DLNARenderer struct {
	NodeID    string   `json:"node_id"`
	UDN       string   `json:"udn"`
	Name      string   `json:"name"`
	Address   string   `json:"address"`
	AVTURL    string   `json:"-"`
	RCURL     string   `json:"-"`
	CMURL     string   `json:"-"`
	DeviceKey string   `json:"device_key"`
	Caps      DLNACaps `json:"caps"`
	Online    bool     `json:"online"`
	// Enabled is the one switch that makes this renderer pushable, and it lives on the device
	// row rather than here: the 播放设备管理 toggle and this list read the same column, so there
	// is no second approval to fall out of step with.
	Enabled bool `json:"enabled"`
	// ApprovedAt is when the renderer first entered the registry. It orders the list and is the
	// upgrade-migration marker for devices an older build had approved; it gates nothing.
	ApprovedAt int64 `json:"approved_at"`
	LastSeen   int64 `json:"last_seen"`
}

// dlnaSelect reads a renderer, the capability row of its output and its node status in one
// statement: split across queries, the list would depend on which of them a rescan happened to
// interrupt, and status is the column the stale-node sweep writes.
const dlnaSelect = `SELECT d.node_id,d.udn,d.name,d.address,d.avt_url,d.rc_url,d.cm_url,d.approved_at,d.last_seen,
	COALESCE(v.formats,''),COALESCE(v.max_rate,0),COALESCE(v.gapless,0),COALESCE(n.status,'unknown'),COALESCE(v.enabled,0)
	FROM dlna_renderers d
	LEFT JOIN node_devices v ON v.node_id=d.node_id AND v.hw='` + DLNADeviceHW + `'
	LEFT JOIN nodes n ON n.node_id=d.node_id`

func scanDLNARow(scan func(dest ...any) error) (DLNARenderer, error) {
	var (
		r       DLNARenderer
		formats string
		gapless int
		status  string
		enabled int
	)
	err := scan(&r.NodeID, &r.UDN, &r.Name, &r.Address, &r.AVTURL, &r.RCURL, &r.CMURL,
		&r.ApprovedAt, &r.LastSeen, &formats, &r.Caps.MaxRate, &gapless, &status, &enabled)
	r.DeviceKey = r.NodeID + "::" + DLNADeviceHW
	r.Online = status == domain.NodeOnline
	r.Enabled = enabled != 0
	r.Caps.Gapless = gapless != 0
	if formats != "" {
		r.Caps.Formats = strings.Split(formats, ",")
	}
	return r, err
}

// RegisterDLNA puts one discovered renderer into the registry as a node with a single output.
// Re-registering the same UDN keeps its node id, so the queue, volume and DSP bound to that
// device key survive a reboot and an address change — the device comes back as the same player
// rather than as a new one with an empty queue.
//
// Registration is not permission. The row it writes starts switched off, exactly like a freshly
// detected sound card, and the only thing that makes a renderer pushable is the 播放设备管理
// switch on its device row. That is deliberate: discovery now writes these rows on its own, so
// a build that treated discovery as an opt-in to playback would turn an unrelated neighbour's
// speaker into a target the moment it answered a search.
//
// No agent machinery is involved: no secret, no certificate, no registration token. What makes
// one trusted is the operator switching it on, and that decision is the enabled column.
//
// The node's alias is written once. A renderer's friendly name is whatever its firmware
// advertises, and a firmware update is not a reason to throw away a name the operator typed.
func (s *Service) RegisterDLNA(r DLNARenderer) (DLNARenderer, error) {
	r.UDN = strings.TrimSpace(r.UDN)
	if r.UDN == "" {
		return DLNARenderer{}, errors.New("node: renderer has no udn")
	}
	if r.NodeID == "" {
		return DLNARenderer{}, errors.New("node: renderer has no node id")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return DLNARenderer{}, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	var existing string
	err = tx.QueryRow(`SELECT node_id FROM dlna_renderers WHERE udn=?`, r.UDN).Scan(&existing)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return DLNARenderer{}, err
	}
	if errors.Is(err, sql.ErrNoRows) {
		existing = r.NodeID
	} else {
		r.NodeID = existing
	}
	beforeNode, err := scanNode(tx.QueryRow(`SELECT `+nodeCols+` FROM nodes WHERE node_id=?`, r.NodeID))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return DLNARenderer{}, err
	}
	before, err := scanDLNARow(tx.QueryRow(dlnaSelect+` WHERE d.node_id=?`, r.NodeID).Scan)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return DLNARenderer{}, err
	}
	if _, err := tx.Exec(`INSERT INTO nodes
		(node_id,alias,status,last_seen,registered_at,authorized,authorized_at,kind,ip,dac_device,build_flavor,offline_after)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(node_id) DO UPDATE SET
			kind=excluded.kind,
			alias=CASE WHEN COALESCE(nodes.alias,'')<>'' THEN nodes.alias ELSE excluded.alias END,
			authorized=1,status=excluded.status,last_seen=excluded.last_seen,dac_device=excluded.dac_device,
			ip=CASE WHEN excluded.ip<>'' THEN excluded.ip ELSE nodes.ip END,
			offline_after=CASE WHEN COALESCE(nodes.offline_after,0)<excluded.offline_after THEN excluded.offline_after ELSE nodes.offline_after END`,
		r.NodeID, r.Name, domain.NodeOnline, now, now, 1, now, domain.NodeKindDLNA, r.Address, DLNADeviceHW,
		"", int64(dlnaPresenceOfflineAfter/time.Second)); err != nil {
		return DLNARenderer{}, err
	}
	if _, err := tx.Exec(`INSERT INTO dlna_renderers
		(node_id,udn,name,address,avt_url,rc_url,cm_url,approved_at,last_seen) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(node_id) DO UPDATE SET udn=excluded.udn,name=excluded.name,address=excluded.address,
			avt_url=excluded.avt_url,rc_url=excluded.rc_url,cm_url=excluded.cm_url,last_seen=excluded.last_seen`,
		r.NodeID, r.UDN, r.Name, r.Address, r.AVTURL, r.RCURL, r.CMURL, now, now); err != nil {
		return DLNARenderer{}, err
	}
	deviceChanged, err := upsertDLNADevice(tx, r)
	if err != nil {
		return DLNARenderer{}, err
	}
	afterNode, err := scanNode(tx.QueryRow(`SELECT `+nodeCols+` FROM nodes WHERE node_id=?`, r.NodeID))
	if err != nil {
		return DLNARenderer{}, err
	}
	after, err := scanDLNARow(tx.QueryRow(dlnaSelect+` WHERE d.node_id=?`, r.NodeID).Scan)
	if err != nil {
		return DLNARenderer{}, err
	}
	if err := tx.Commit(); err != nil {
		return DLNARenderer{}, err
	}
	before.LastSeen = after.LastSeen
	if deviceChanged || !sameNodeState(beforeNode, afterNode) || !reflect.DeepEqual(before, after) {
		s.NotifyChanges()
	}
	return after, nil
}

// upsertDLNADevice writes the one output row a renderer contributes. A row that does not exist
// yet is created switched off and untouched-by-the-operator, because discovery is what calls
// this now and being found is not being chosen. A row that exists keeps its enabled,
// enabled_set, operator label and sort position through every later sighting: the switch is the
// operator's, and an address or capability refresh must not reach it.
//
// The advertised name goes into reported_name, the column that means "what the device called
// itself"; name stays empty so the operator's own label, if they set one, is what the console
// keeps showing.
func upsertDLNADevice(tx *sql.Tx, r DLNARenderer) (bool, error) {
	res, err := tx.Exec(`INSERT INTO node_devices
		(node_id,hw,name,reported_name,enabled,enabled_set,sort,volume,transport,formats,max_rate,gapless)
		VALUES(?,?,'',?,0,0,(SELECT COALESCE(MAX(sort),-1)+1 FROM node_devices WHERE node_id=?),100,'dlna',?,?,?)
		ON CONFLICT(node_id,hw) DO UPDATE SET transport='dlna',formats=excluded.formats,
			max_rate=excluded.max_rate,gapless=excluded.gapless,
			reported_name=CASE WHEN excluded.reported_name<>'' AND node_devices.reported_name IS NOT excluded.reported_name
				THEN excluded.reported_name ELSE node_devices.reported_name END
		WHERE node_devices.transport IS NOT 'dlna' OR node_devices.formats IS NOT excluded.formats
			OR node_devices.max_rate IS NOT excluded.max_rate OR node_devices.gapless IS NOT excluded.gapless
			OR (excluded.reported_name<>'' AND node_devices.reported_name IS NOT excluded.reported_name)`,
		r.NodeID, DLNADeviceHW, r.Name, r.NodeID, strings.Join(r.Caps.Formats, ","), r.Caps.MaxRate, boolInt(r.Caps.Gapless))
	if err != nil {
		return false, err
	}
	count, err := res.RowsAffected()
	return count > 0, err
}

// GetDLNA returns one registered renderer by node id.
func (s *Service) GetDLNA(nodeID string) (DLNARenderer, error) {
	row := s.db.QueryRow(dlnaSelect+` WHERE d.node_id=?`, nodeID)
	r, err := scanDLNARow(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return DLNARenderer{}, ErrNotDLNA
	}
	return r, err
}

// FindDLNA returns one registered renderer by the UDN it advertised.
func (s *Service) FindDLNA(udn string) (DLNARenderer, bool) {
	row := s.db.QueryRow(dlnaSelect+` WHERE d.udn=?`, udn)
	r, err := scanDLNARow(row.Scan)
	if err != nil {
		return DLNARenderer{}, false
	}
	return r, true
}

// ListDLNA lists every registered renderer, oldest registration last: a device that has been
// in the registry longest is the one the operator has already made choices about.
func (s *Service) ListDLNA() ([]DLNARenderer, error) {
	rows, err := s.db.Query(dlnaSelect + ` ORDER BY d.name, d.approved_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DLNARenderer
	for rows.Next() {
		r, err := scanDLNARow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DLNAUDNs returns the UDNs already in the registry, which is how the discovery loop tells a
// device it tracks from a device it has to add. Being listed says nothing about whether the
// operator switched it on: that is the device row's enabled column.
func (s *Service) DLNAUDNs() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT udn FROM dlna_renderers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out[u] = true
	}
	return out, rows.Err()
}

// DLNAPresence records that a renderer answered a search, and reports whether it was already
// marked online — the caller logs a device coming back, not a device staying up. A renderer
// that stopped answering is swept offline by the ordinary stale-node sweep, because presence
// is the only heartbeat one of these rows can have.
func (s *Service) DLNAPresence(nodeID, address string, caps DLNACaps) (bool, error) {
	wasOnline := false
	_, err := s.updateNode(nodeID, false, func(tx *sql.Tx, n domain.Node) (bool, error) {
		if !domain.IsDLNANode(n) {
			return false, ErrNotDLNA
		}
		wasOnline = n.Status == domain.NodeOnline
		now := time.Now().Unix()
		changed := false
		if address != "" {
			res, err := tx.Exec(`UPDATE dlna_renderers SET address=? WHERE node_id=? AND address IS NOT ?`, address, nodeID, address)
			if err != nil {
				return false, err
			}
			count, err := res.RowsAffected()
			if err != nil {
				return false, err
			}
			changed = count > 0
		}
		if _, err := tx.Exec(`UPDATE dlna_renderers SET last_seen=? WHERE node_id=?`, now, nodeID); err != nil {
			return false, err
		}
		// A row registered before the presence-tier threshold existed still carries the
		// heartbeat tier, so each presence raises it to the discovery cadence. One answer to a
		// search then buys three passes of grace, not less than the interval between answers.
		if _, err := tx.Exec(`UPDATE nodes SET status=?,last_seen=?,
			offline_after=CASE WHEN COALESCE(offline_after,0)<? THEN ? ELSE offline_after END,
			ip=CASE WHEN ?<>'' THEN ? ELSE ip END WHERE node_id=?`,
			domain.NodeOnline, now, int64(dlnaPresenceOfflineAfter/time.Second), int64(dlnaPresenceOfflineAfter/time.Second),
			address, address, nodeID); err != nil {
			return false, err
		}
		capsChanged, err := setDLNACaps(tx, nodeID, caps)
		return changed || capsChanged, err
	})
	if err != nil {
		return false, err
	}
	return wasOnline, nil
}

// SetDLNAOffline marks a renderer unreachable when a control call proves it, so the console
// does not keep offering a device that answered a search minutes ago and is gone now.
func (s *Service) SetDLNAOffline(nodeID string) error {
	return s.notifyAffected(s.db.Exec(`UPDATE nodes SET status=? WHERE node_id=? AND kind=? AND status<>?`,
		domain.NodeOffline, nodeID, domain.NodeKindDLNA, domain.NodeOffline))
}

// RemoveDLNA deletes a renderer's addressing, device and node rows. What is bound to its
// device key goes with it — queue, DSP, sleep timer: a queue for a device nobody has approved
// has nothing to advance through, and leaving it behind would resurrect an output the operator
// deliberately removed the next time the same UDN was approved. Play history stays, keyed to
// the node id, because what was played is a fact about the library rather than about a device.
func (s *Service) RemoveDLNA(nodeID string) error {
	n, err := s.Get(nodeID)
	if err != nil {
		return err
	}
	if !domain.IsDLNANode(n) {
		return ErrNotDLNA
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	key := nodeID + "::" + DLNADeviceHW
	stmts := []struct {
		stmt string
		args []any
	}{
		{`DELETE FROM dlna_renderers WHERE node_id=?`, []any{nodeID}},
		{`DELETE FROM node_devices WHERE node_id=?`, []any{nodeID}},
		{`DELETE FROM node_queue WHERE node_id=?`, []any{nodeID}},
		{`DELETE FROM node_sleep_timer WHERE node_id=?`, []any{nodeID}},
		{`DELETE FROM playback_queue WHERE device_key=?`, []any{key}},
		{`DELETE FROM playback_device_dsp WHERE device_key=?`, []any{key}},
		{`DELETE FROM playback_sleep_timer WHERE device_key=?`, []any{key}},
		{`DELETE FROM nodes WHERE node_id=? AND kind=?`, []any{nodeID, domain.NodeKindDLNA}},
	}
	var res sql.Result
	for _, q := range stmts {
		res, err = tx.Exec(q.stmt, q.args...)
		if err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.notifyAffected(res, nil)
}

func setDLNACaps(tx *sql.Tx, nodeID string, caps DLNACaps) (bool, error) {
	if len(caps.Formats) == 0 && caps.MaxRate == 0 && !caps.Gapless {
		return false, nil
	}
	formats, gapless := strings.Join(caps.Formats, ","), boolInt(caps.Gapless)
	res, err := tx.Exec(`UPDATE node_devices SET formats=?,max_rate=?,gapless=? WHERE node_id=? AND hw=?
		AND (formats IS NOT ? OR max_rate IS NOT ? OR gapless IS NOT ?)`,
		formats, caps.MaxRate, gapless, nodeID, DLNADeviceHW, formats, caps.MaxRate, gapless)
	if err != nil {
		return false, err
	}
	count, err := res.RowsAffected()
	return count > 0, err
}
