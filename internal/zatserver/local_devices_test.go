package zatserver

import (
	"context"
	"errors"
	"strings"
	"testing"

	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/node"
)

func localDevice(t *testing.T, st PlayStatus, hw string) PlayDevice {
	t.Helper()
	for _, d := range st.PlayDevices {
		if d.HW == hw {
			return d
		}
	}
	t.Fatalf("no local device %q in %+v", hw, st.PlayDevices)
	return PlayDevice{}
}

// The server's own outputs are enumerated, not invented: what the machine has
// reaches the registry with the name the OS/ALSA reported. Detected is not chosen,
// so the picker only offers an output once an operator has switched it on, and a
// later rescan leaves that choice alone.
func TestLocalDevicesComeFromEnumeration(t *testing.T) {
	h := setupLocal(t)
	st, err := h.srv.Status(node.LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.PlayDevices) != 0 {
		t.Fatalf("local devices = %+v, want nothing switched on by itself", st.PlayDevices)
	}
	rows, err := h.nodes.Devices(node.LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("enumerated rows = %+v, want the two outputs of the machine", rows)
	}
	for _, r := range rows {
		if r.Enabled {
			t.Fatalf("enumeration activated %s on its own", r.HW)
		}
	}
	for _, hw := range []string{"hw:0,0", "hw:1,0"} {
		if err := h.nodes.SetDeviceEnabled(node.LocalNodeID, hw, true); err != nil {
			t.Fatalf("switch %s on: %v", hw, err)
		}
	}
	// This status read re-registers the outputs, the way a hotplug scan does.
	st, err = h.srv.Status(node.LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.PlayDevices) != 2 {
		t.Fatalf("local devices = %+v, want the two switched-on outputs", st.PlayDevices)
	}
	for hw, name := range map[string]string{"hw:0,0": "测试声卡", "hw:1,0": "USB DAC"} {
		d := localDevice(t, st, hw)
		if d.Name != name || !d.Present || !d.Online || !d.Local {
			t.Errorf("%s = %+v, want present, online and named %q", hw, d, name)
		}
		if d.DeviceKey != makeDeviceKey(node.LocalNodeID, hw) {
			t.Errorf("device key = %q", d.DeviceKey)
		}
	}
	var keys []string
	for _, d := range h.srv.ActiveDevices() {
		if d.NodeID == node.LocalNodeID {
			keys = append(keys, d.DeviceKey)
		}
	}
	if strings.Join(keys, ",") != "local::hw:0,0,local::hw:1,0" {
		t.Fatalf("active local devices = %v", keys)
	}
}

// Choosing a local output has to survive to the next session: the choice is
// stored on the node and reaches the sink as the device it must open.
func TestSetLocalDeviceIsPersisted(t *testing.T) {
	h := setupLocal(t)
	local := h.srv.endpoint(node.LocalNodeID)
	var opened []string
	local.local.factory = func(o localaudio.Open) (localaudio.Sink, error) {
		opened = append(opened, o.Device)
		return &fakeLocalSink{align: 4}, nil
	}
	if err := h.srv.SetDeviceKey(node.LocalNodeID, "local::hw:1,0", ""); !errors.Is(err, ErrDeviceNotActivated) {
		t.Fatalf("select a switched-off output = %v, want an activation refusal", err)
	}
	if err := h.nodes.SetDeviceEnabled(node.LocalNodeID, "hw:1,0", true); err != nil {
		t.Fatalf("switch the USB DAC on: %v", err)
	}
	if err := h.srv.SetDeviceKey(node.LocalNodeID, "local::hw:1,0", ""); err != nil {
		t.Fatalf("select the USB DAC: %v", err)
	}
	n, err := h.nodes.Get(node.LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	if n.DacDevice != "hw:1,0" {
		t.Fatalf("stored preference = %q", n.DacDevice)
	}
	trackID, _ := h.addWAVTrack(t, 2000)
	if _, err := h.srv.StartPlay(context.Background(), node.LocalNodeID, trackID); err != nil {
		t.Fatalf("play on the chosen output: %v", err)
	}
	if len(opened) == 0 || opened[len(opened)-1] != "hw:1,0" {
		t.Fatalf("sink opened for %v, want the chosen output", opened)
	}
	h.srv.Stop(node.LocalNodeID)
}

// The machine default is the alias the enumerated cards resolve to, not an output
// of its own, so it stays out of the picker even when a row for it was activated.
// A hand-made choice of local::default must still be refused rather than silently
// played, while an unset choice keeps reaching that same alias.
func TestStaleLocalDeviceNeedsReselecting(t *testing.T) {
	h := setupLocal(t)
	if err := h.nodes.SetDeviceEnabled(node.LocalNodeID, node.LocalDeviceHW, true); err != nil {
		t.Fatal(err)
	}
	st, err := h.srv.Status(node.LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range st.PlayDevices {
		if d.HW == node.LocalDeviceHW {
			t.Fatalf("the machine default is offered as an output: %+v", st.PlayDevices)
		}
	}
	var opened []string
	local := h.srv.endpoint(node.LocalNodeID)
	local.local.factory = func(o localaudio.Open) (localaudio.Sink, error) {
		opened = append(opened, o.Device)
		return &fakeLocalSink{align: 4}, nil
	}
	trackID, _ := h.addWAVTrack(t, 2000)
	if _, err := h.srv.StartPlayDevice(context.Background(), node.LocalNodeID, trackID,
		makeDeviceKey(node.LocalNodeID, node.LocalDeviceHW)); !errors.Is(err, ErrDeviceNotActivated) {
		t.Fatalf("explicit alias device = %v, want an activation refusal", err)
	}
	if _, err := h.srv.StartPlay(context.Background(), node.LocalNodeID, trackID); err != nil {
		t.Fatalf("an unset choice still plays through the machine default: %v", err)
	}
	h.srv.Stop(node.LocalNodeID)
}

// Hotplug reaches the server the same way an agent's rescan reaches a terminal:
// the next status read re-registers the outputs.
func TestLocalDevicesRescanOnStatus(t *testing.T) {
	h := setupLocal(t)
	stubLocalDevices(t, []localaudio.Device{{ID: "hw:2,0", Name: "新接的 DAC"}}, "")
	st, err := h.srv.Status(node.LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	// A newly plugged output joins the registry switched off like every other host
	// output; switching it on is what puts it in the picker, and the following
	// rescans keep that choice.
	for _, d := range st.PlayDevices {
		if d.HW == "hw:2,0" {
			t.Fatalf("hotplugged output came up switched on: %+v", st.PlayDevices)
		}
	}
	if err := h.nodes.SetDeviceEnabled(node.LocalNodeID, "hw:2,0", true); err != nil {
		t.Fatalf("switch the new DAC on: %v", err)
	}
	if st, err = h.srv.Status(node.LocalNodeID); err != nil {
		t.Fatal(err)
	}
	d := localDevice(t, st, "hw:2,0")
	if !d.Present || d.Name != "新接的 DAC" {
		t.Fatalf("newly plugged output = %+v", d)
	}
	if st.Devices == nil || st.Devices[0] != "hw:2,0" {
		t.Fatalf("caps not refreshed: %v", st.Devices)
	}
	if _, err := h.nodes.Get(node.LocalNodeID); err != nil {
		t.Fatal(err)
	}
	// The gone one stays registered but reads as absent, so its volume and
	// label are still there when it comes back.
	rows, err := h.nodes.Devices(node.LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	var gone bool
	for _, r := range rows {
		if r.HW == "hw:0,0" {
			gone = true
		}
	}
	if !gone {
		t.Fatalf("unplugged output dropped its row: %+v", rows)
	}
}

// Enumeration that finds nothing must still explain itself rather than show an
// empty picker with no reason.
func TestLocalDevicesWithoutHardware(t *testing.T) {
	h := setupLocal(t)
	stubLocalDevices(t, nil, "服务端未发现可用的 Windows 音频输出设备")
	st, err := h.srv.Status(node.LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range st.PlayDevices {
		if d.Present {
			t.Fatalf("nothing enumerated but %s still looks usable: %+v", d.HW, d)
		}
	}
	local := h.srv.endpoint(node.LocalNodeID)
	local.mu.Lock()
	detail := local.localDetail
	local.mu.Unlock()
	if !strings.Contains(detail, "未发现") {
		t.Fatalf("the reason must be kept for the console, got %q", detail)
	}
	// An unset preference still reaches the machine default, which is the only
	// output left to try, and the sink's own error is what the user sees.
	local.local.factory = func(o localaudio.Open) (localaudio.Sink, error) {
		return nil, localaudio.ErrUnknownDevice
	}
	trackID, _ := h.addWAVTrack(t, 2000)
	if _, err := h.srv.StartPlay(context.Background(), node.LocalNodeID, trackID); err == nil ||
		!errors.Is(err, localaudio.ErrUnknownDevice) {
		t.Fatalf("play with no device = %v, want the sink's refusal", err)
	}
}
