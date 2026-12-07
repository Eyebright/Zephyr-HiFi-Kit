package node

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"hifihub/server/internal/domain"
)

// DLNADeviceHW is the single output an approved renderer contributes. A UPnP MediaRenderer is
// one playable thing, not a card with several sinks, and the device key has to survive a
// reboot and an address change — so it names the transport rather than the hardware.
const DLNADeviceHW = "upnp"

// ErrNotDLNA means a node id is not an approved renderer.
var ErrNotDLNA = errors.New("node: not a DLNA renderer")

// ErrNotTerminal says a node is driven over the network by the server itself rather than by
// an agent it runs, so the remote-management machinery has nothing to talk to.
var ErrNotTerminal = errors.New("DLNA 推流设备不运行终端代理，无法远程管理")

// DLNACaps are the audio capabilities stored on one renderer's device row.
type DLNACaps struct {
	Formats []string `json:"formats"`
	MaxRate int      `json:"max_rate"`
	Gapless bool     `json:"gapless"`
}

// DLNARenderer is one approved UPnP renderer: its node row, its device key and the addresses
// needed to control it.
type DLNARenderer struct {
	NodeID     string   `json:"node_id"`
	UDN        string   `json:"udn"`
	Name       string   `json:"name"`
	Address    string   `json:"address"`
	AVTURL     string   `json:"-"`
	RCURL      string   `json:"-"`
	CMURL      string   `json:"-"`
	DeviceKey  string   `json:"device_key"`
	Caps       DLNACaps `json:"caps"`
	Online     bool     `json:"online"`
	ApprovedAt int64    `json:"approved_at"`
	LastSeen   int64    `json:"last_seen"`
}

// dlnaSelect reads a renderer, the capability row of its output and its node status in one
// statement: split across queries, the list would depend on which of them a rescan happened to
// interrupt, and status is the column the stale-node sweep writes.
const dlnaSelect = `SELECT d.node_id,d.udn,d.name,d.address,d.avt_url,d.rc_url,d.cm_url,d.approved_at,d.last_seen,
	COALESCE(v.formats,''),COALESCE(v.max_rate,0),COALESCE(v.gapless,0),COALESCE(n.status,'unknown')
	FROM dlna_renderers d
	LEFT JOIN node_devices v ON v.node_id=d.node_id AND v.hw='` + DLNADeviceHW + `'
	LEFT JOIN nodes n ON n.node_id=d.node_id`

func scanDLNARow(scan func(dest ...any) error) (DLNARenderer, error) {
	var (
		r       DLNARenderer
		formats string
		gapless int
		status  string
	)
	err := scan(&r.NodeID, &r.UDN, &r.Name, &r.Address, &r.AVTURL, &r.RCURL, &r.CMURL,
		&r.ApprovedAt, &r.LastSeen, &formats, &r.Caps.MaxRate, &gapless, &status)
	r.DeviceKey = r.NodeID + "::" + DLNADeviceHW
	r.Online = status == domain.NodeOnline
	r.Caps.Gapless = gapless != 0
	if formats != "" {
		r.Caps.Formats = strings.Split(formats, ",")
	}
	return r, err
}

// ApproveDLNA registers one renderer as a node with a single output. Re-approving the same
// UDN keeps its node id, so the queue, volume and DSP bound to that device key survive a
// re-approval — which is how a device that rebooted and changed address comes back as the
// same player rather than as a new one with an empty queue.
//
// No agent machinery is involved: no secret, no certificate, no registration token. The
// operator's approval is what makes a renderer trusted, and that decision is this row.
//
// The node's alias is written once. A renderer's friendly name is whatever its firmware
// advertises, and a firmware update is not a reason to throw away a name the operator typed.
func (s *Service) ApproveDLNA(r DLNARenderer) (DLNARenderer, error) {
	r.UDN = strings.TrimSpace(r.UDN)
	if r.UDN == "" {
		return DLNARenderer{}, errors.New("node: renderer has no udn")
	}
	if r.NodeID == "" {
		return DLNARenderer{}, errors.New("node: renderer has no node id")
	}
	now := time.Now().Unix()
	var existing string
	err := s.db.QueryRow(`SELECT node_id FROM dlna_renderers WHERE udn=?`, r.UDN).Scan(&existing)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return DLNARenderer{}, err
	}
	if errors.Is(err, sql.ErrNoRows) {
		existing = r.NodeID
	} else {
		r.NodeID = existing
	}
	if _, err := s.db.Exec(`INSERT INTO nodes
		(node_id,alias,status,last_seen,registered_at,authorized,authorized_at,kind,ip,dac_device,build_flavor,offline_after)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(node_id) DO UPDATE SET
			kind=excluded.kind,
			alias=CASE WHEN COALESCE(nodes.alias,'')<>'' THEN nodes.alias ELSE excluded.alias END,
			authorized=1,status=excluded.status,last_seen=excluded.last_seen,dac_device=excluded.dac_device,
			ip=CASE WHEN excluded.ip<>'' THEN excluded.ip ELSE nodes.ip END`,
		r.NodeID, r.Name, domain.NodeOnline, now, now, 1, now, domain.NodeKindDLNA, r.Address, DLNADeviceHW,
		"", int64(s.offlineAfter/time.Second)); err != nil {
		return DLNARenderer{}, err
	}
	if _, err := s.db.Exec(`INSERT INTO dlna_renderers
		(node_id,udn,name,address,avt_url,rc_url,cm_url,approved_at,last_seen) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(node_id) DO UPDATE SET udn=excluded.udn,name=excluded.name,address=excluded.address,
			avt_url=excluded.avt_url,rc_url=excluded.rc_url,cm_url=excluded.cm_url,last_seen=excluded.last_seen`,
		r.NodeID, r.UDN, r.Name, r.Address, r.AVTURL, r.RCURL, r.CMURL, now, now); err != nil {
		return DLNARenderer{}, err
	}
	r.DeviceKey = r.NodeID + "::" + DLNADeviceHW
	if err := s.upsertDLNADevice(r); err != nil {
		return DLNARenderer{}, err
	}
	// The console is handed the row as stored rather than the argument it sent: the device key,
	// the approval time and whether the renderer answers come from the database, and a caller
	// that reads them back gets the same truth the device list will show.
	return s.GetDLNA(r.NodeID)
}

// upsertDLNADevice writes the one output row a renderer contributes. The row is enabled by
// definition: approval is an operator's choice, which is a stronger statement than the
// enumeration default that leaves a freshly detected ALSA card switched off.
//
// The advertised name goes into reported_name, the column that means "what the device called
// itself"; name stays empty so the operator's own label, if they set one, is what the console
// keeps showing.
func (s *Service) upsertDLNADevice(r DLNARenderer) error {
	formats := strings.Join(r.Caps.Formats, ",")
	gapless := 0
	if r.Caps.Gapless {
		gapless = 1
	}
	res, err := s.db.Exec(`UPDATE node_devices SET transport='dlna',formats=?,max_rate=?,gapless=?,reported_name=?,enabled=1,enabled_set=1
		WHERE node_id=? AND hw=?`, formats, r.Caps.MaxRate, gapless, r.Name, r.NodeID, DLNADeviceHW)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	_, err = s.db.Exec(`INSERT INTO node_devices
		(node_id,hw,name,reported_name,enabled,enabled_set,sort,volume,transport,formats,max_rate,gapless)
		VALUES(?,?,'',?,1,1,(SELECT COALESCE(MAX(sort),-1)+1 FROM node_devices WHERE node_id=?),100,'dlna',?,?,?)`,
		r.NodeID, DLNADeviceHW, r.Name, r.NodeID, formats, r.Caps.MaxRate, gapless)
	return err
}

// GetDLNA returns one approved renderer by node id.
func (s *Service) GetDLNA(nodeID string) (DLNARenderer, error) {
	row := s.db.QueryRow(dlnaSelect+` WHERE d.node_id=?`, nodeID)
	r, err := scanDLNARow(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return DLNARenderer{}, ErrNotDLNA
	}
	return r, err
}

// FindDLNA returns one approved renderer by the UDN it advertised.
func (s *Service) FindDLNA(udn string) (DLNARenderer, bool) {
	row := s.db.QueryRow(dlnaSelect+` WHERE d.udn=?`, udn)
	r, err := scanDLNARow(row.Scan)
	if err != nil {
		return DLNARenderer{}, false
	}
	return r, true
}

// ListDLNA lists every approved renderer, newest approval first.
func (s *Service) ListDLNA() ([]DLNARenderer, error) {
	rows, err := s.db.Query(dlnaSelect + ` ORDER BY d.approved_at DESC, d.name`)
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

// DLNAUDNs returns the UDNs already approved, which is how the discovery loop tells a device
// it may drive from a device it must first ask about.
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
	now := time.Now().Unix()
	var was string
	if err := s.db.QueryRow(`SELECT status FROM nodes WHERE node_id=? AND kind=?`,
		nodeID, domain.NodeKindDLNA).Scan(&was); err != nil {
		return false, err
	}
	args := []any{now, nodeID}
	update := `UPDATE dlna_renderers SET last_seen=? WHERE node_id=?`
	if address != "" {
		update = `UPDATE dlna_renderers SET address=?,last_seen=? WHERE node_id=?`
		args = []any{address, now, nodeID}
	}
	if _, err := s.db.Exec(update, args...); err != nil {
		return false, err
	}
	if address != "" {
		if _, err := s.db.Exec(`UPDATE nodes SET ip=? WHERE node_id=?`, address, nodeID); err != nil {
			return false, err
		}
	}
	if _, err := s.db.Exec(`UPDATE nodes SET status=?,last_seen=? WHERE node_id=?`,
		domain.NodeOnline, now, nodeID); err != nil {
		return false, err
	}
	if err := s.setDLNACaps(nodeID, caps); err != nil {
		return false, err
	}
	return was == domain.NodeOnline, nil
}

// SetDLNAOffline marks a renderer unreachable when a control call proves it, so the console
// does not keep offering a device that answered a search minutes ago and is gone now.
func (s *Service) SetDLNAOffline(nodeID string) error {
	_, err := s.db.Exec(`UPDATE nodes SET status=? WHERE node_id=? AND kind=?`,
		domain.NodeOffline, nodeID, domain.NodeKindDLNA)
	return err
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
	for _, q := range stmts {
		if _, err := tx.Exec(q.stmt, q.args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) setDLNACaps(nodeID string, caps DLNACaps) error {
	if len(caps.Formats) == 0 && caps.MaxRate == 0 && !caps.Gapless {
		return nil
	}
	gapless := 0
	if caps.Gapless {
		gapless = 1
	}
	_, err := s.db.Exec(`UPDATE node_devices SET formats=?,max_rate=?,gapless=? WHERE node_id=? AND hw=?`,
		strings.Join(caps.Formats, ","), caps.MaxRate, gapless, nodeID, DLNADeviceHW)
	return err
}
