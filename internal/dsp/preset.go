package dsp

import (
	"errors"
	"strings"
	"unicode"
)

// A preset is a curve somebody wants to keep. The built-in reference curves in dsp.go are the
// product's own opinion; what was missing is the listener's: an EQ dialed in by ear on one album is
// worth applying to the next machine, and worth finding again after a restore.
//
// These types deliberately do not reuse Preset. Preset is a positional literal in the built-in
// table and a wire shape the released console already reads, so growing it would touch both for no
// gain. PresetView is what the dropdown consumes, SavedPreset is what gets stored.

// Limits for one stored preset. The name bound matches the console's display-name rule so a preset
// never arrives at a device list it cannot render; the count bound keeps the dropdown on one screen
// and turns a forgotten cleanup into an error rather than silent truncation.
const (
	MaxPresetNameRunes = 40
	MaxUserPresets     = 50
)

// ErrPresetName reports a name the console cannot store: blank, too long, or carrying control
// characters that would break the option list.
var ErrPresetName = errors.New("dsp: 预设名称无效")

// ErrPresetLimit reports that the stored presets fill the dropdown already.
var ErrPresetLimit = errors.New("dsp: 预设数量已达上限")

// ErrPresetMissing reports a saved preset that is not in the table.
var ErrPresetMissing = errors.New("dsp: 预设不存在")

// ErrPresetBuiltIn reports an attempt to delete one of the reference curves.
var ErrPresetBuiltIn = errors.New("dsp: 内置预设不可删除")

// SavedPreset is one operator-named curve: the whole Config except the enable switch. Whether a
// device is equalised belongs to the device, not to a preset — picking a preset changes the curve,
// not the decision to use EQ at all.
type SavedPreset struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	Preamp float64   `json:"preamp"`
	Bands  []float64 `json:"bands"`
	Mode   string    `json:"mode"`
	PEQ    []PEQBand `json:"peq"`
}

// PresetView is one option in the console's preset dropdown. Built-in curves and stored ones look
// the same here, because the slider panel only cares about gains; User is what tells the settings
// page which rows it may offer to delete.
type PresetView struct {
	ID     string    `json:"id"`
	NameZH string    `json:"name_zh"`
	NameEN string    `json:"name_en"`
	Preamp float64   `json:"preamp"`
	Bands  []float64 `json:"bands"`
	Mode   string    `json:"mode,omitempty"`
	PEQ    []PEQBand `json:"peq,omitempty"`
	User   bool      `json:"user,omitempty"`
}

// ValidPresetName accepts what the console can render as one option label: 1-40 runes, no control
// characters, and no padding that would make two names look identical in a list.
func ValidPresetName(name string) bool {
	n := strings.TrimSpace(name)
	if n == "" || utf8Len(n) > MaxPresetNameRunes {
		return false
	}
	return !strings.ContainsFunc(n, func(r rune) bool { return unicode.IsControl(r) })
}

func utf8Len(s string) int {
	n := 0
	for range s {
		n++
	}
	return n
}

// NormalizeSaved builds the row to store from a name and a config. The curve goes through Normalize
// first, so a stored preset cannot hold a gain or a filter the engine would refuse anyway.
func NormalizeSaved(id, name string, cfg Config) (SavedPreset, error) {
	n := strings.TrimSpace(name)
	if !ValidPresetName(n) {
		return SavedPreset{}, ErrPresetName
	}
	cfg = Normalize(cfg)
	return SavedPreset{
		ID: strings.TrimSpace(id), Name: n, Preamp: cfg.Preamp,
		Bands: append([]float64(nil), cfg.Bands...), Mode: cfg.Mode, PEQ: cfg.PEQ,
	}, nil
}

// Config answers the question the console asks when a preset is picked: the curve to load into the
// sliders. Enabled is deliberately false — applying a preset must not switch a device's EQ on
// behind the listener, who may only want to see what the curve looks like.
func (p SavedPreset) Config() Config {
	cfg := Normalize(Config{Enabled: false, Preset: p.ID, Preamp: p.Preamp, Bands: p.Bands, Mode: p.Mode, PEQ: p.PEQ})
	return cfg
}

// View renders a stored preset as a dropdown option. The name is used for both languages: it is
// what the listener typed.
func (p SavedPreset) View() PresetView {
	return PresetView{ID: p.ID, NameZH: p.Name, NameEN: p.Name, Preamp: p.Preamp, Bands: p.Bands, Mode: p.Mode, PEQ: p.PEQ, User: true}
}

// BuiltInViews renders the reference curves in the dropdown's shape so one list can carry both
// kinds. The "custom" entry stays the console's own: it is not a curve but the marker that the
// sliders disagree with every named one, and the released panel already appends it itself.
func BuiltInViews() []PresetView {
	out := make([]PresetView, 0, len(Presets))
	for _, p := range Presets {
		out = append(out, PresetView{ID: p.ID, NameZH: p.NameZH, NameEN: p.NameEN, Preamp: p.Preamp, Bands: p.Bands})
	}
	return out
}
