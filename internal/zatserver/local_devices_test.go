package zatserver

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/node"
	"hifihub/server/internal/store"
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
	var openedMu sync.Mutex
	var opened []string
	local.local.factory = func(o localaudio.Open) (localaudio.Sink, error) {
		openedMu.Lock()
		opened = append(opened, o.Device)
		openedMu.Unlock()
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
	// The sink opens in the background play tail now; wait for the chosen output.
	openDeadline := time.Now().Add(5 * time.Second)
	for {
		openedMu.Lock()
		seen := strings.Join(opened, ",")
		openedMu.Unlock()
		if strings.HasSuffix(seen, "hw:1,0") {
			break
		}
		if time.Now().After(openDeadline) {
			t.Fatalf("sink opened for %q, want the chosen output", seen)
		}
		time.Sleep(25 * time.Millisecond)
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

func TestLocalInventoryRevisions(t *testing.T) {
	h := setupLocal(t)
	e := h.srv.endpoint(node.LocalNodeID)
	rescan := func(changed bool) {
		t.Helper()
		assertInventoryRevision(t, h.nodes, changed, func() { h.srv.syncLocalDevices(e) })
	}
	rescan(false)
	stubLocalDevices(t, []localaudio.Device{{ID: "hw:0,0", Name: "Renamed card"}, {ID: "hw:1,0", Name: "USB DAC"}}, "")
	rescan(true)
	rescan(false)
	rows, err := h.nodes.Devices(node.LocalNodeID)
	if err != nil || len(rows) != 2 || rows[0].ReportedName != "Renamed card" {
		t.Fatalf("local name-only change not persisted: %+v, %v", rows, err)
	}
	// Enumeration order is not an inventory change.
	stubLocalDevices(t, []localaudio.Device{{ID: "hw:1,0", Name: "USB DAC"}, {ID: "hw:0,0", Name: "Renamed card"}}, "")
	rescan(false)
	stubLocalDevices(t, nil, "")
	rescan(true)
	rescan(false)
	rows, err = h.nodes.Devices(node.LocalNodeID)
	if err != nil || len(rows) != 2 {
		t.Fatalf("unplug lost retained configuration: %+v, %v", rows, err)
	}
	stubLocalDevices(t, nil, "No outputs available")
	rescan(true)
	rescan(false)

	// The first heartbeat may fill the host's address. Subsequent resource
	// sampling / last_seen alone must not invalidate inventory.
	for i := 0; i < 2; i++ {
		if _, err := h.st.DB.Exec(`UPDATE nodes SET last_seen=0 WHERE node_id=?`, node.LocalNodeID); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			h.srv.syncLocalDevices(e)
		} else {
			rescan(false)
		}
	}
}

func TestLocalHotplugDetectedWithoutStatusPolling(t *testing.T) {
	h := setupLocal(t)
	_, changed := h.nodes.Changes()
	stubLocalDevices(t, []localaudio.Device{{ID: "hw:2,0", Name: "Background USB DAC"}}, "")
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not detect local hotplug without a status read")
	}
	e := h.srv.endpoint(node.LocalNodeID)
	e.mu.Lock()
	ids := append([]string(nil), e.caps.ALSADevices...)
	e.mu.Unlock()
	if !sameStrings(ids, []string{"hw:2,0"}) {
		t.Fatalf("background hotplug not reflected in capabilities: %v", ids)
	}
	rows, err := h.nodes.Devices(node.LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.HW == "hw:2,0" && row.ReportedName == "Background USB DAC" {
			return
		}
	}
	t.Fatalf("background hotplug not persisted: %+v", rows)
}

type failedAcceptListener struct {
	err    error
	closed chan struct{}
	once   sync.Once
}

func (l *failedAcceptListener) Accept() (net.Conn, error) { return nil, l.err }
func (l *failedAcceptListener) Addr() net.Addr            { return &net.TCPAddr{} }
func (l *failedAcceptListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func TestServeCancelsWorkersOnAcceptFailure(t *testing.T) {
	stubLocalDevices(t, []localaudio.Device{{ID: "hw:0,0", Name: "DAC"}}, "")
	st, err := store.Open(t.TempDir() + "/serve.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	nodes := node.New(st, time.Minute)
	srv := newServer("127.0.0.1:0", nodes, nil, st, nil, true)
	want := errors.New("listener failed")
	ln := &failedAcceptListener{err: want, closed: make(chan struct{})}
	srv.ln = ln
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Serve(ctx); !errors.Is(err, want) {
		t.Fatalf("Serve error = %v, want %v", err, want)
	}
	if ctx.Err() != nil {
		t.Fatal("Serve cancelled the caller's context")
	}
	select {
	case <-ln.closed:
	default:
		t.Fatal("Serve left its shutdown worker waiting after an early return")
	}
	if srv.LocalAudioAvailable() {
		t.Fatal("Serve returned before its workers and endpoints shut down")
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
	if _, err := h.srv.StartPlay(context.Background(), node.LocalNodeID, trackID); err != nil {
		t.Fatalf("the play POST is answered at the install: %v", err)
	}
	// The sink's refusal lands in the background tail now; the console learns of
	// it through play_error on the status poll.
	if msg := waitPlayError(t, h.srv, node.LocalNodeID, 10*time.Second); !strings.Contains(msg, localaudio.ErrUnknownDevice.Error()) {
		t.Fatalf("play with no device = %q, want the sink's refusal", msg)
	}
}
