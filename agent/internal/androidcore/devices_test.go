package androidcore

import (
	"testing"

	"hifihub/zat"
)

// The shell's report is the only thing that decides what the server may cast to,
// so the rules for accepting it are covered here rather than on a device.
func TestAudioDeviceReport(t *testing.T) {
	if got := androidAudio.list(); len(got) != 1 || got[0].HW != "default" {
		t.Fatalf("before the first report the machine default must be listed, got %+v", got)
	}
	in := []byte(`[{"hw":"and:2","name":"内置扬声器"},{"hw":"and:8","name":"USB 声卡"}]`)
	if err := applyAudioDeviceReport(in); err != nil {
		t.Fatalf("report: %v", err)
	}
	got := androidAudio.list()
	if len(got) != 2 || got[0].HW != "and:2" || got[0].Name != "内置扬声器" || got[1].HW != "and:8" {
		t.Fatalf("report not applied: %+v", got)
	}
	// An empty report is a shell bug, not "the device has no outputs": the last
	// list has to survive so playback keeps a target.
	if err := applyAudioDeviceReport(nil); err == nil {
		t.Fatal("empty report accepted")
	}
	if len(androidAudio.list()) != 2 {
		t.Fatalf("a failed report changed the list: %+v", androidAudio.list())
	}
	if err := applyAudioDeviceReport([]byte(`not json`)); err == nil {
		t.Fatal("broken json accepted")
	}
	// Hotplug: the next report replaces the list outright.
	if err := applyAudioDeviceReport([]byte(`[{"hw":"and:9","name":"蓝牙"}]`)); err != nil {
		t.Fatal(err)
	}
	if got := androidAudio.list(); len(got) != 1 || got[0].HW != "and:9" {
		t.Fatalf("stale output survived a rescan: %+v", got)
	}
}

// A report is untrusted text until it names a routable output, so anything that
// cannot be handed to the player is dropped instead of registered.
func TestCleanAndroidDevices(t *testing.T) {
	long := make([]rune, 200)
	for i := range long {
		long[i] = '号'
	}
	got := cleanAndroidDevices([]zat.ALSADevice{
		{HW: "and:1", Name: "ok"},
		{HW: "and:1", Name: "duplicate"},
		{HW: "and:007", Name: "leading zeros still name a real id"},
		{HW: " hw:0,0 ", Name: "alsa name"},
		{HW: "and:", Name: "no id"},
		{HW: "and:-2", Name: "negative"},
		{HW: "and:99999999999999999999", Name: "wider than an int"},
		{HW: "", Name: "no name"},
		{HW: "and:2", Name: "  带控制符\t名称  "},
		{HW: "and:3", Name: string(long)},
	})
	var hws []string
	for _, d := range got {
		hws = append(hws, d.HW)
	}
	if len(got) != 4 || hws[0] != "and:1" || hws[3] != "and:3" {
		t.Fatalf("kept %+v", got)
	}
	if got[2].Name != "带控制符名称" {
		t.Fatalf("label not cleaned: %q", got[2].Name)
	}
	if r := []rune(got[3].Name); len(r) > 80 || r[0] != '号' {
		t.Fatalf("label not capped at 80 characters: %d", len(r))
	}
}

// The cached list is handed to zatclient on every caps and status report, so it
// must be a copy: the client appends USB outputs to what it gets back.
func TestAudioDeviceListIsACopy(t *testing.T) {
	if err := applyAudioDeviceReport([]byte(`[{"hw":"and:5","name":"A"}]`)); err != nil {
		t.Fatal(err)
	}
	got := androidAudio.list()
	got[0].HW = "usb:1"
	if again := androidAudio.list(); len(again) != 1 || again[0].HW != "and:5" {
		t.Fatalf("the caller mutated the shared list: %+v", again)
	}
}
