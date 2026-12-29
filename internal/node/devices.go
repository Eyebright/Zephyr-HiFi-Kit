package node

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"hifihub/server/internal/domain"
)

// Device is one registered playback output of a terminal. Name is the
// operator-assigned label; empty falls back to the agent-reported name.
type Device struct {
	HW           string `json:"hw"`
	Name         string `json:"name"`
	ReportedName string `json:"reported_name,omitempty"`
	Enabled      bool   `json:"enabled"`
	Sort         int    `json:"sort"`
	Volume       int    `json:"volume"`
	DSPEnabled   bool   `json:"dsp_enabled"`
	DSDMode      string `json:"dsd_mode"`
	// MQASoftware opts this output into degraded MQA play: the track streams as
	// decoded core PCM so software volume and EQ work, instead of the locked
	// bit-perfect passthrough that keeps the DAC's unfold and auth intact.
	MQASoftware bool `json:"mqa_software"`
	// VolumeMode is the output's gain policy: "auto" (hardware master volume
	// when present, software degrade otherwise), "software" (always the
	// processed chain) or "fixed" (bit-perfect pinned at unity, preamp downstream).
	VolumeMode string `json:"volume_mode"`
	// Transport says how the server reaches this output: "alsa" for a sound card an
	// agent drives, "dlna" for a renderer the server tells to pull a stream. Without
	// it every output looks like a local card, and the console cannot say why one of
	// them has no sample-rate readout.
	Transport string   `json:"transport,omitempty"`
	Formats   []string `json:"formats,omitempty"`
	MaxRate   int      `json:"max_rate,omitempty"`
	Gapless   bool     `json:"gapless,omitempty"`
}

// Devices lists the registered outputs, seeding the terminal's current
// preferred device once so an upgrade never leaves playback without a choice.
func (s *Service) Devices(nodeID string) ([]Device, error) {
	n, err := s.Get(nodeID)
	if err != nil {
		return nil, err
	}
	// The host's outputs come from enumeration, not from a seeded fallback row:
	// an unset preference stays unset and plays through the machine default, and a
	// stale choice shows up as unavailable instead of inventing a device nobody
	// picked. A terminal's agent always has a machine default, so its row counts.
	if !n.Local {
		seed := n.DacDevice
		if seed == "" {
			seed = "default"
		}
		if err := s.notifyAffected(s.db.Exec(`INSERT OR IGNORE INTO node_devices(node_id,hw,name,enabled,sort) VALUES(?,?, '',1,0)`, nodeID, seed)); err != nil {
			return nil, err
		}
	}
	rows, err := s.db.Query(`SELECT d.hw,d.name,d.reported_name,d.enabled,d.sort,d.volume,COALESCE(e.enabled,0),d.dsd_mode,
		COALESCE(d.transport,'alsa'),COALESCE(d.formats,''),COALESCE(d.max_rate,0),COALESCE(d.gapless,0),COALESCE(d.mqa_software,0),
		COALESCE(NULLIF(d.volume_mode,''),'auto')
		FROM node_devices d LEFT JOIN playback_device_dsp e ON e.device_key = d.node_id || '::' || d.hw
		WHERE d.node_id=? ORDER BY d.sort, d.hw`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		var d Device
		var enabled, dspEnabled, gapless, mqaSoftware int
		var formats string
		if err := rows.Scan(&d.HW, &d.Name, &d.ReportedName, &enabled, &d.Sort, &d.Volume, &dspEnabled, &d.DSDMode,
			&d.Transport, &formats, &d.MaxRate, &gapless, &mqaSoftware, &d.VolumeMode); err != nil {
			return nil, err
		}
		if formats != "" {
			d.Formats = strings.Split(formats, ",")
		}
		d.Gapless = gapless != 0
		d.MQASoftware = mqaSoftware != 0
		if n.Local && d.HW == LocalDeviceHW {
			// "default" names no output on the machine running the server: it is the
			// alias ALSA resolves to whatever the card table points at. A session
			// with no chosen device still plays through it, but listing it beside
			// the cards it stands for only offers a second way to be wrong.
			continue
		}
		d.Enabled = enabled != 0
		d.DSPEnabled = dspEnabled != 0
		if n.Local {
			// The server's own outputs decode DSD to PCM; there is no bit path.
			d.DSDMode = "pcm"
		} else if d.DSDMode != "dop" {
			d.DSDMode = "pcm"
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SyncDevices registers every reported output without changing activation or
// operator labels, so hotplugged DACs become available in Terminal Center.
// Being detected is not being chosen: a host output is registered switched off and
// an operator turns it on to play through it.
//
// A row an operator has switched by hand is what enabled_set records, and it keeps
// that state through every later rescan. Rows nobody touched sit at the off default
// even when an older build forced them on, so an install that was switched on
// automatically goes back to the state the operator has to opt into.
//
// A terminal is left alone: its one seeded row carries the machine default the
// agent always has, and its reported outputs still wait for an explicit choice.
func (s *Service) SyncDevices(nodeID string, reported map[string]string) error {
	n, err := s.Get(nodeID)
	if err != nil {
		return err
	}
	local := 0
	if n.Local {
		local = 1
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var nextSort int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(sort),-1)+1 FROM node_devices WHERE node_id=?`, nodeID).Scan(&nextSort); err != nil {
		return err
	}
	hws := make([]string, 0, len(reported))
	for hw := range reported {
		hws = append(hws, hw)
	}
	sort.Strings(hws)
	changed := false
	for _, hw := range hws {
		name := reported[hw]
		if hw == "" || len(hw) > 256 {
			continue
		}
		res, err := tx.Exec(`INSERT INTO node_devices(node_id,hw,reported_name,enabled,sort) VALUES(?,?,?,0,?)
			ON CONFLICT(node_id,hw) DO UPDATE SET
				reported_name=CASE WHEN excluded.reported_name<>'' THEN excluded.reported_name ELSE node_devices.reported_name END,
				enabled=CASE WHEN ?=1 AND node_devices.enabled_set=0 THEN 0 ELSE node_devices.enabled END
			WHERE (excluded.reported_name<>'' AND node_devices.reported_name IS NOT excluded.reported_name)
				OR (?=1 AND node_devices.enabled_set=0 AND node_devices.enabled<>0)`,
			nodeID, hw, name, nextSort, local, local)
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return err
		}
		changed = changed || count > 0
		nextSort++
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if changed {
		s.NotifyChanges()
	}
	return nil
}

// SetDeviceEnabled activates or deactivates one output for the player picker.
func (s *Service) SetDeviceEnabled(nodeID, hw string, enabled bool) error {
	if hw == "" {
		return fmt.Errorf("device hw required")
	}
	_, err := s.updateNode(nodeID, false, func(tx *sql.Tx, _ domain.Node) (bool, error) {
		res, err := tx.Exec(`INSERT INTO node_devices(node_id,hw,enabled,enabled_set) VALUES(?,?,?,1)
			ON CONFLICT(node_id,hw) DO UPDATE SET enabled=excluded.enabled,enabled_set=1
			WHERE node_devices.enabled IS NOT excluded.enabled`, nodeID, hw, boolInt(enabled))
		if err != nil {
			return false, err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return false, err
		}
		_, err = tx.Exec(`UPDATE node_devices SET enabled_set=1 WHERE node_id=? AND hw=? AND enabled_set=0`, nodeID, hw)
		return count > 0, err
	})
	return err
}

// SetDeviceDSDMode selects how DSD is delivered to one output: "pcm" converts
// server-side (safe for any DAC), "dop" passes DoP only for DoP-capable DACs.
func (s *Service) SetDeviceDSDMode(nodeID, hw, mode string) error {
	if hw == "" {
		return fmt.Errorf("device hw required")
	}
	if mode != "pcm" && mode != "dop" {
		return fmt.Errorf("invalid dsd mode %q", mode)
	}
	n, err := s.Get(nodeID)
	if err != nil {
		return err
	}
	if n.Local {
		mode = "pcm" // 服务端本机解码到 PCM，没有位完美通路。
	}
	return s.notifyAffected(s.db.Exec(`INSERT INTO node_devices(node_id,hw,dsd_mode) VALUES(?,?,?)
		ON CONFLICT(node_id,hw) DO UPDATE SET dsd_mode=excluded.dsd_mode
		WHERE node_devices.dsd_mode IS NOT excluded.dsd_mode`, nodeID, hw, mode))
}

// SetDeviceMQASoftware opts one output in or out of degraded (software-
// processed) MQA play. On, MQA tracks are served as decoded core PCM with
// volume and EQ usable; off keeps the strict bit-perfect passthrough.
func (s *Service) SetDeviceMQASoftware(nodeID, hw string, allow bool) error {
	if hw == "" {
		return fmt.Errorf("device hw required")
	}
	if _, err := s.Get(nodeID); err != nil {
		return err
	}
	return s.notifyAffected(s.db.Exec(`INSERT INTO node_devices(node_id,hw,mqa_software) VALUES(?,?,?)
		ON CONFLICT(node_id,hw) DO UPDATE SET mqa_software=excluded.mqa_software
		WHERE node_devices.mqa_software IS NOT excluded.mqa_software`, nodeID, hw, boolInt(allow)))
}

// SetDeviceVolumeMode pins one output's gain policy: "auto" lets the server
// choose (DAC master volume when the device has one, software chain
// otherwise), "software" always applies processed volume, "fixed" keeps
// bit-perfect tracks at unity for a downstream preamp to attenuate, and
// "strict" refuses any play that could only run processed instead of
// silently degrading it.
func (s *Service) SetDeviceVolumeMode(nodeID, hw, mode string) error {
	if hw == "" {
		return fmt.Errorf("device hw required")
	}
	switch mode {
	case "auto", "software", "fixed", "strict":
	default:
		return fmt.Errorf("invalid volume mode %q", mode)
	}
	if _, err := s.Get(nodeID); err != nil {
		return err
	}
	return s.notifyAffected(s.db.Exec(`INSERT INTO node_devices(node_id,hw,volume_mode) VALUES(?,?,?)
		ON CONFLICT(node_id,hw) DO UPDATE SET volume_mode=excluded.volume_mode
		WHERE node_devices.volume_mode IS NOT excluded.volume_mode`, nodeID, hw, mode))
}

// SetDeviceVolume stores one output's volume without changing other outputs.
func (s *Service) SetDeviceVolume(nodeID, hw string, volume int) error {
	if hw == "" {
		return fmt.Errorf("device hw required")
	}
	if volume < 0 {
		volume = 0
	}
	if volume > 100 {
		volume = 100
	}
	if _, err := s.Get(nodeID); err != nil {
		return err
	}
	return s.notifyAffected(s.db.Exec(`INSERT INTO node_devices(node_id,hw,volume) VALUES(?,?,?)
		ON CONFLICT(node_id,hw) DO UPDATE SET volume=excluded.volume
		WHERE node_devices.volume IS NOT excluded.volume`, nodeID, hw, volume))
}

// RenameDevice sets (or clears, with an empty name) the operator label.
func (s *Service) RenameDevice(nodeID, hw, name string) error {
	if hw == "" {
		return fmt.Errorf("device hw required")
	}
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 40 {
		return fmt.Errorf("device name must be at most 40 characters")
	}
	for _, r := range name {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return fmt.Errorf("device name must not contain control characters")
		}
	}
	if _, err := s.Get(nodeID); err != nil {
		return err
	}
	return s.notifyAffected(s.db.Exec(`INSERT INTO node_devices(node_id,hw,name) VALUES(?,?,?)
		ON CONFLICT(node_id,hw) DO UPDATE SET name=excluded.name
		WHERE node_devices.name IS NOT excluded.name`, nodeID, hw, name))
}
