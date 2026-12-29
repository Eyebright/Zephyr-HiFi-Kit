package zatserver

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"hifihub/server/internal/dsp"
	"hifihub/zat"
)

// loadDeviceDSP reads one device's remembered EQ, defaulting to a disabled flat curve.
func (s *Server) loadDeviceDSP(deviceKey string) (dsp.Config, error) {
	cfg := dsp.DefaultConfig()
	var enabled int
	var bands, peq string
	err := s.reader().QueryRow(`SELECT enabled,preset,preamp,bands,mode,peq FROM playback_device_dsp WHERE device_key=?`, deviceKey).
		Scan(&enabled, &cfg.Preset, &cfg.Preamp, &bands, &cfg.Mode, &peq)
	if errors.Is(err, sql.ErrNoRows) {
		return cfg, nil
	}
	if err != nil {
		return dsp.DefaultConfig(), err
	}
	cfg.Enabled = enabled != 0
	if json.Unmarshal([]byte(bands), &cfg.Bands) != nil {
		cfg.Bands = make([]float64, dsp.BandCount)
	}
	if json.Unmarshal([]byte(peq), &cfg.PEQ) != nil {
		cfg.PEQ = nil
	}
	return dsp.Normalize(cfg), nil
}

func (s *Server) saveDeviceDSP(deviceKey string, cfg dsp.Config) error {
	bands, err := json.Marshal(cfg.Bands)
	if err != nil {
		return err
	}
	peq, err := json.Marshal(cfg.PEQ)
	if err != nil {
		return err
	}
	enabled := 0
	if cfg.Enabled {
		enabled = 1
	}
	_, err = s.db.Exec(`INSERT INTO playback_device_dsp(device_key,enabled,preset,preamp,bands,mode,peq,updated_at) VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(device_key) DO UPDATE SET enabled=excluded.enabled,preset=excluded.preset,preamp=excluded.preamp,bands=excluded.bands,mode=excluded.mode,peq=excluded.peq,updated_at=excluded.updated_at`,
		deviceKey, enabled, cfg.Preset, cfg.Preamp, string(bands), cfg.Mode, string(peq), time.Now().Unix())
	return err
}

// deviceDSPEnabled reports whether the device's remembered curve is switched on.
// An enabled curve means the bits leave the server changed, so a bit-perfect
// negotiation on that device is pointless from the start.
func (s *Server) deviceDSPEnabled(deviceKey string) bool {
	cfg, err := s.loadDeviceDSP(deviceKey)
	return err == nil && cfg.Enabled
}

// DeviceDSP returns a device's remembered EQ. The second value is the legacy
// bit-perfect bypass flag: with volume and EQ no longer locked on a strict
// session (touching either degrades the play instead), it is always false.
func (s *Server) DeviceDSP(nodeID, deviceKey string) (dsp.Config, bool, error) {
	target, err := parseDeviceKey(nodeID, deviceKey)
	if err != nil {
		return dsp.Config{}, false, err
	}
	cfg, err := s.loadDeviceDSP(target.DeviceKey)
	if err != nil {
		return dsp.Config{}, false, err
	}
	// A saved preset can be deleted while a device still names it. The curve stays — it is the
	// device's own — but the label has to fall back, or the console shows nothing selected.
	cfg.Preset = s.presetLabel(cfg.Preset)
	return cfg, false, nil
}

// SetDeviceDSP persists a device's EQ and hot-updates a live session on that device.
func (s *Server) SetDeviceDSP(nodeID, deviceKey string, cfg dsp.Config) error {
	target, err := parseDeviceKey(nodeID, deviceKey)
	if err != nil {
		return err
	}
	cfg = dsp.Normalize(cfg)
	if !s.knownPreset(cfg.Preset) {
		return fmt.Errorf("未知 EQ 预设：%s", cfg.Preset)
	}
	if cfg.Enabled {
		if e, _, perr := s.activePlay(nodeID, target.DeviceKey); perr == nil {
			e.mu.Lock()
			strictLive := e.volumeStrict && e.play != nil && e.play.deviceKey == target.DeviceKey
			e.mu.Unlock()
			if strictLive {
				// A strict play is refused, not renegotiated: the curve stays
				// unsaved so the next play on this output is still a strict one.
				return fmt.Errorf("%w：该输出正在严格位完美播放，不能开启 EQ 曲线", ErrStrictRefused)
			}
		}
	}
	if err := s.saveDeviceDSP(target.DeviceKey, cfg); err != nil {
		return err
	}
	if e, ps, perr := s.activePlay(nodeID, target.DeviceKey); perr == nil && ps != nil {
		ps.mu.Lock()
		strict := ps.mqa || ps.dop
		if ps.dsp != nil {
			ps.dsp.Reconfigure(cfg, ps.rate, strict)
		}
		ps.mu.Unlock()
		if strict {
			// A strict stream carries untouched bits; enabling the curve means
			// the listener wants it heard, so the session renegotiates onto the
			// software chain (debounced with any volume moves). Turning it off
			// changes nothing audible and leaves the passthrough alone.
			if cfg.Enabled {
				e.mu.Lock()
				s.scheduleSoftwareDegrade(e, target)
				e.mu.Unlock()
			}
		} else {
			e.mu.Lock()
			if e.play == ps {
				e.dspApplied = cfg.Enabled
			}
			e.mu.Unlock()
		}
	}
	return nil
}

// attachDSP builds the per-stream EQ engine and publishes it on the play state.
func (s *Server) attachDSP(ps *playState, channels int) *dsp.Engine {
	cfg, err := s.loadDeviceDSP(ps.deviceKey)
	if err != nil {
		cfg = dsp.DefaultConfig()
	}
	ps.mu.Lock()
	bypass := ps.mqa || ps.dop
	rate, format := ps.rate, ps.format
	ps.mu.Unlock()
	eng := dsp.NewEngine(cfg, rate, channels, format, bypass)
	ps.mu.Lock()
	ps.dsp = eng
	ps.mu.Unlock()
	return eng
}

// processAudioFrame applies the stream EQ to an AUDIO frame's PCM in place and
// feeds the analyzer the PCM that leaves the server.
func processAudioFrame(ps *playState, f zat.Frame) {
	if f.Header.Type != zat.TypeAudio || len(f.Payload) < 12 {
		return
	}
	off := 12 + int(binary.BigEndian.Uint32(f.Payload[8:12]))
	if off > len(f.Payload) {
		return
	}
	ps.mu.Lock()
	eng := ps.dsp
	spec := ps.spectrum
	ps.mu.Unlock()
	if eng != nil {
		eng.Process(f.Payload[off:])
	}
	if spec != nil {
		spec.Feed(f.Payload[off:])
	}
}

// --- saved EQ presets ---
//
// A preset is a curve the listener named; the device keeps its own memory of what it is playing
// with. Storing the two separately is what lets one curve be tried on a second DAC without
// rewriting either.

// DSPPresets answers the dropdown: the reference curves first, then whatever was saved, oldest
// first so editing a preset cannot make it jump to another position in the list.
func (s *Server) DSPPresets() ([]dsp.PresetView, error) {
	out := dsp.BuiltInViews()
	rows, err := s.db.Query(`SELECT id,name,preamp,bands,mode,peq FROM dsp_user_presets ORDER BY created_at,id`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var p dsp.SavedPreset
		var bands, peq string
		if err := rows.Scan(&p.ID, &p.Name, &p.Preamp, &bands, &p.Mode, &peq); err != nil {
			return out, err
		}
		if json.Unmarshal([]byte(bands), &p.Bands) != nil {
			p.Bands = make([]float64, dsp.BandCount)
		}
		if json.Unmarshal([]byte(peq), &p.PEQ) != nil {
			p.PEQ = nil
		}
		// Reading back through Config clamps a row written by an older build, so the sliders and
		// the engine can never disagree about what a preset means.
		cfg := p.Config()
		out = append(out, dsp.PresetView{ID: p.ID, NameZH: p.Name, NameEN: p.Name, Preamp: cfg.Preamp, Bands: cfg.Bands, Mode: cfg.Mode, PEQ: cfg.PEQ, User: true})
	}
	return out, rows.Err()
}

// SaveDSPPreset keeps a curve under a name. Reusing a name replaces that preset rather than adding
// a second one with the same label: "save" from a slider panel is expected to be pressed again after
// a tweak.
func (s *Server) SaveDSPPreset(name string, cfg dsp.Config) (dsp.PresetView, error) {
	name = strings.TrimSpace(name)
	if !dsp.ValidPresetName(name) {
		return dsp.PresetView{}, dsp.ErrPresetName
	}
	id := ""
	err := s.db.QueryRow(`SELECT id FROM dsp_user_presets WHERE name=? COLLATE NOCASE`, name).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return dsp.PresetView{}, err
	}
	if id == "" {
		var count int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM dsp_user_presets`).Scan(&count); err != nil {
			return dsp.PresetView{}, err
		}
		if count >= dsp.MaxUserPresets {
			return dsp.PresetView{}, dsp.ErrPresetLimit
		}
		id = uuid.NewString()
	}
	saved, err := dsp.NormalizeSaved(id, name, cfg)
	if err != nil {
		return dsp.PresetView{}, err
	}
	bands, err := json.Marshal(saved.Bands)
	if err != nil {
		return dsp.PresetView{}, err
	}
	peq, err := json.Marshal(saved.PEQ)
	if err != nil {
		return dsp.PresetView{}, err
	}
	now := time.Now().Unix()
	if _, err := s.db.Exec(`INSERT INTO dsp_user_presets(id,name,preamp,bands,mode,peq,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name,preamp=excluded.preamp,bands=excluded.bands,mode=excluded.mode,peq=excluded.peq,updated_at=excluded.updated_at`,
		saved.ID, saved.Name, saved.Preamp, string(bands), saved.Mode, string(peq), now, now); err != nil {
		return dsp.PresetView{}, err
	}
	return saved.View(), nil
}

// DeleteDSPPreset forgets one saved curve. A device that names it keeps its own gains; only the
// dropdown entry goes away, which is why DeviceDSP downgrades an unrecognised label to custom.
func (s *Server) DeleteDSPPreset(id string) error {
	if _, ok := dsp.PresetByID(id); ok {
		return dsp.ErrPresetBuiltIn
	}
	res, err := s.db.Exec(`DELETE FROM dsp_user_presets WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return dsp.ErrPresetMissing
	}
	return nil
}

// knownPreset accepts a label the console could honestly have picked: the reference curves, a
// saved one, or custom for a hand-dialed slider set.
func (s *Server) knownPreset(id string) bool {
	if id == "" || id == "custom" {
		return true
	}
	if _, ok := dsp.PresetByID(id); ok {
		return true
	}
	var one int
	return s.db.QueryRow(`SELECT 1 FROM dsp_user_presets WHERE id=?`, id).Scan(&one) == nil
}

// presetLabel is knownPreset's mirror: keep a recognised name, downgrade anything else.
func (s *Server) presetLabel(id string) string {
	if s.knownPreset(id) {
		return id
	}
	return "custom"
}
