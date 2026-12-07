package node

import (
	"fmt"
	"sort"
	"unicode/utf8"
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
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO node_devices(node_id,hw,name,enabled,sort) VALUES(?,?, '',1,0)`, nodeID, seed); err != nil {
			return nil, err
		}
	}
	rows, err := s.db.Query(`SELECT d.hw,d.name,d.reported_name,d.enabled,d.sort,d.volume,COALESCE(e.enabled,0),d.dsd_mode
		FROM node_devices d LEFT JOIN playback_device_dsp e ON e.device_key = d.node_id || '::' || d.hw
		WHERE d.node_id=? ORDER BY d.sort, d.hw`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		var d Device
		var enabled, dspEnabled int
		if err := rows.Scan(&d.HW, &d.Name, &d.ReportedName, &enabled, &d.Sort, &d.Volume, &dspEnabled, &d.DSDMode); err != nil {
			return nil, err
		}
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
// A row seen for the first time is activated only on the host: these are outputs
// the machine is presenting right now, and refusing to play until someone clicks
// "activate" would be a regression for the path that existed before the host had
// a node row. A terminal's reported list still needs an explicit choice.
//
// On the host that adoption also repairs rows the other way: an output registered
// while the node row was not yet marked local, or by a write that had to create
// the row to store a name or a volume, came in with the column default of off and
// nothing ever revisited it. So a host row switches on with enumeration unless an
// operator has set the switch by hand, which is what enabled_set records.
func (s *Service) SyncDevices(nodeID string, reported map[string]string) error {
	n, err := s.Get(nodeID)
	if err != nil {
		return err
	}
	enabled := 0
	if n.Local {
		enabled = 1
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
	for _, hw := range hws {
		name := reported[hw]
		if hw == "" || len(hw) > 256 {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO node_devices(node_id,hw,reported_name,enabled,sort) VALUES(?,?,?,?,?)
			ON CONFLICT(node_id,hw) DO UPDATE SET
				reported_name=CASE WHEN excluded.reported_name<>'' THEN excluded.reported_name ELSE node_devices.reported_name END,
				enabled=CASE WHEN excluded.enabled=1 AND node_devices.enabled_set=0 THEN 1 ELSE node_devices.enabled END`,
			nodeID, hw, name, enabled, nextSort); err != nil {
			return err
		}
		nextSort++
	}
	return tx.Commit()
}

// SetDeviceEnabled activates or deactivates one output for the player picker.
func (s *Service) SetDeviceEnabled(nodeID, hw string, enabled bool) error {
	if hw == "" {
		return fmt.Errorf("device hw required")
	}
	if _, err := s.Get(nodeID); err != nil {
		return err
	}
	v := 0
	if enabled {
		v = 1
	}
	_, err := s.db.Exec(`INSERT INTO node_devices(node_id,hw,enabled,enabled_set) VALUES(?,?,?,1)
		ON CONFLICT(node_id,hw) DO UPDATE SET enabled=excluded.enabled,enabled_set=1`, nodeID, hw, v)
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
	_, err = s.db.Exec(`INSERT INTO node_devices(node_id,hw,dsd_mode) VALUES(?,?,?)
		ON CONFLICT(node_id,hw) DO UPDATE SET dsd_mode=excluded.dsd_mode`, nodeID, hw, mode)
	return err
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
	_, err := s.db.Exec(`INSERT INTO node_devices(node_id,hw,volume) VALUES(?,?,?)
		ON CONFLICT(node_id,hw) DO UPDATE SET volume=excluded.volume`, nodeID, hw, volume)
	return err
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
	_, err := s.db.Exec(`INSERT INTO node_devices(node_id,hw,name) VALUES(?,?,?)
		ON CONFLICT(node_id,hw) DO UPDATE SET name=excluded.name`, nodeID, hw, name)
	return err
}
