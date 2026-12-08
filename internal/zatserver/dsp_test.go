package zatserver

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"hifihub/server/internal/dsp"
)

func TestDeviceDSPDefaultsAndPersistsPerDevice(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "dsp-node", true)
	key1 := nodeID + "::hw:1,0"
	key2 := nodeID + "::hw:2,0"

	cfg, bypass, err := h.srv.DeviceDSP(nodeID, key1)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Enabled || bypass || cfg.Preset != "flat" {
		t.Fatalf("default dsp = %+v bypass=%v", cfg, bypass)
	}

	bass, _ := dsp.PresetByID("bass")
	want := dsp.Config{Enabled: true, Preset: "bass", Preamp: bass.Preamp, Bands: bass.Bands}
	if err := h.srv.SetDeviceDSP(nodeID, key1, want); err != nil {
		t.Fatal(err)
	}
	got, _, err := h.srv.DeviceDSP(nodeID, key1)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Enabled || got.Preset != "bass" || got.Bands[0] != bass.Bands[0] {
		t.Fatalf("persisted dsp = %+v", got)
	}
	// The other device keeps its own (default) memory.
	other, _, err := h.srv.DeviceDSP(nodeID, key2)
	if err != nil {
		t.Fatal(err)
	}
	if other.Enabled || other.Preset != "flat" {
		t.Fatalf("second device leaked config: %+v", other)
	}
}

func TestSetDeviceDSPRejectsUnknownPresetAndBadKey(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "dsp-node", true)
	if err := h.srv.SetDeviceDSP(nodeID, nodeID+"::hw:1,0", dsp.Config{Enabled: true, Preset: "nope"}); err == nil {
		t.Fatal("unknown preset accepted")
	}
	if err := h.srv.SetDeviceDSP(nodeID, "wrong::hw:1,0", dsp.DefaultConfig()); err == nil {
		t.Fatal("mismatched device key accepted")
	}
}

func TestDSPPresetSaveListDelete(t *testing.T) {
	h := setup(t)
	h.register(t, "dsp-node", true)

	before, err := h.srv.DSPPresets()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range before {
		if p.User {
			t.Fatal("a fresh install already stores presets")
		}
	}
	bass, ok := dsp.PresetByID("bass")
	if !ok {
		t.Fatal("reference table lost bass")
	}
	cfg := dsp.Config{Enabled: true, Preset: "bass", Preamp: -3, Bands: bass.Bands, Mode: "graphic"}
	saved, err := h.srv.SaveDSPPreset("书房 + 低音", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.User || saved.ID == "" || saved.NameZH != "书房 + 低音" || saved.NameEN != saved.NameZH {
		t.Fatalf("saved view = %+v", saved)
	}
	list, err := h.srv.DSPPresets()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != len(before)+1 {
		t.Fatalf("preset list = %d, want %d", len(list), len(before)+1)
	}
	if list[len(list)-1].ID != saved.ID {
		t.Fatalf("a new preset must join the end, got %+v", list[len(list)-1])
	}
	// Saving again under the same name is the tweak-and-save loop, not a second entry.
	again, err := h.srv.SaveDSPPreset("  书房 + 低音  ", dsp.Config{Enabled: true, Preset: "custom", Preamp: 1, Bands: make([]float64, dsp.BandCount), Mode: "graphic"})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != saved.ID {
		t.Fatalf("renaming in place produced a new id: %s vs %s", again.ID, saved.ID)
	}
	list, err = h.srv.DSPPresets()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != len(before)+1 {
		t.Fatalf("duplicate name added a row: %d entries", len(list))
	}
	if list[len(list)-1].Preamp != 1 {
		t.Fatalf("duplicate name kept the old curve: %+v", list[len(list)-1])
	}
	if _, err := h.srv.SaveDSPPreset("   ", cfg); !errors.Is(err, dsp.ErrPresetName) {
		t.Fatalf("blank name error = %v, want ErrPresetName", err)
	}
	if _, err := h.srv.SaveDSPPreset(strings.Repeat("曲", dsp.MaxPresetNameRunes+1), cfg); !errors.Is(err, dsp.ErrPresetName) {
		t.Fatalf("long name error = %v, want ErrPresetName", err)
	}
	if err := h.srv.DeleteDSPPreset("bass"); !errors.Is(err, dsp.ErrPresetBuiltIn) {
		t.Fatalf("built-in delete error = %v, want ErrPresetBuiltIn", err)
	}
	if err := h.srv.DeleteDSPPreset(saved.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.srv.DeleteDSPPreset(saved.ID); !errors.Is(err, dsp.ErrPresetMissing) {
		t.Fatalf("second delete error = %v, want ErrPresetMissing", err)
	}
	list, err = h.srv.DSPPresets()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != len(before) {
		t.Fatalf("deleted preset still listed: %d entries", len(list))
	}
}

// The stored ceiling exists so the dropdown stays usable; reaching it must read as a refusal rather
// than a silently truncated list.
func TestDSPPresetLimit(t *testing.T) {
	h := setup(t)
	h.register(t, "dsp-node", true)
	for i := 0; i < dsp.MaxUserPresets; i++ {
		if _, err := h.srv.SaveDSPPreset(fmt.Sprintf("曲线 %d", i), dsp.DefaultConfig()); err != nil {
			t.Fatalf("preset %d: %v", i, err)
		}
	}
	if _, err := h.srv.SaveDSPPreset("溢出", dsp.DefaultConfig()); !errors.Is(err, dsp.ErrPresetLimit) {
		t.Fatalf("over-limit save error = %v, want ErrPresetLimit", err)
	}
	list, err := h.srv.DSPPresets()
	if err != nil {
		t.Fatal(err)
	}
	var user int
	for _, p := range list {
		if p.User {
			user++
		}
	}
	if user != dsp.MaxUserPresets {
		t.Fatalf("stored presets = %d, want %d", user, dsp.MaxUserPresets)
	}
}

// A device keeps the curve it was dialed with even after the name it points at is gone: the label
// degrades, the gains stay, and the write path refuses nothing it already accepted.
func TestSetDeviceDSPWithSavedPresetAndDanglingLabel(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "dsp-node", true)
	key := nodeID + "::hw:1,0"
	bass, _ := dsp.PresetByID("bass")
	saved, err := h.srv.SaveDSPPreset("低音量感", dsp.Config{Enabled: true, Preamp: -2, Bands: bass.Bands, Mode: "graphic"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.srv.SetDeviceDSP(nodeID, key, dsp.Config{Enabled: true, Preset: saved.ID, Preamp: saved.Preamp, Bands: saved.Bands, Mode: saved.Mode}); err != nil {
		t.Fatalf("device rejected a saved preset: %v", err)
	}
	got, _, err := h.srv.DeviceDSP(nodeID, key)
	if err != nil {
		t.Fatal(err)
	}
	if got.Preset != saved.ID || !got.Enabled {
		t.Fatalf("device dsp = %+v", got)
	}
	if err := h.srv.DeleteDSPPreset(saved.ID); err != nil {
		t.Fatal(err)
	}
	got, _, err = h.srv.DeviceDSP(nodeID, key)
	if err != nil {
		t.Fatal(err)
	}
	if got.Preset != "custom" {
		t.Fatalf("dangling label = %q, want custom", got.Preset)
	}
	if got.Bands[0] != bass.Bands[0] || got.Preamp != -2 {
		t.Fatalf("deleting a preset changed the device curve: %+v", got)
	}
}
