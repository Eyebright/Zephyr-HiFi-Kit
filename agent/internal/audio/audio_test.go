package audio

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

const aplaySample = `**** List of PLAYBACK Hardware Devices ****
card 0: HDMI [HDMI ATI HDMI], device 3: HDMI 0 [HDMI 0]
  Subdevices: 1/1
  Subdevice #0: subdevice #0
card 1: DAC [USB Audio DAC], device 0: USB Audio [USB Audio]
  Subdevices: 1/1
  Subdevice #0: subdevice #0
`

func TestParseAplayL(t *testing.T) {
	devs := ParseAplayL(aplaySample)
	if len(devs) != 2 {
		t.Fatalf("expected 2 devices, got %d: %+v", len(devs), devs)
	}
	if devs[1].HW != "hw:1,0" || devs[1].Name != "USB Audio DAC · USB Audio" {
		t.Fatalf("device[1]=%+v", devs[1])
	}
	if devs[0].HW != "hw:0,3" {
		t.Fatalf("device[0]=%+v", devs[0])
	}
}

func TestParseAplayLFullNames(t *testing.T) {
	for _, tt := range []struct {
		name, card, pcm, want string
	}{
		{"card and PCM", "PCH [HDA Intel PCH]", "ALC3253 Analog [ALC3253 Analog]", "HDA Intel PCH · ALC3253 Analog"},
		{"different output", "PCH [HDA Intel PCH]", "HDMI 0 [HDMI 0]", "HDA Intel PCH · HDMI 0"},
		{"identical descriptions", "DAC [USB Audio]", "Audio [USB Audio]", "USB Audio"},
		{"raw names", "Raw Card", "Raw PCM", "Raw Card · Raw PCM"},
		{"trim descriptions", "DAC [ USB DAC ]", "Audio [ Analog ]", "USB DAC · Analog"},
		{"empty card", "DAC []", "Audio [Analog]", "Analog"},
		{"empty descriptions", "DAC []", "Audio []", "ALSA 2,3"},
		{"unclosed bracket", "Raw [Card", "Analog", "Raw [Card · Analog"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			devs := ParseAplayL("card 2: " + tt.card + ", device 3: " + tt.pcm + "\n  Subdevices: 1/1\ninvalid row")
			if len(devs) != 1 || devs[0] != (ALSADevice{Card: 2, Device: 3, HW: "hw:2,3", Name: tt.want}) {
				t.Fatalf("devices = %+v, want full name %q and unchanged hardware identity", devs, tt.want)
			}
		})
	}
}

type fakeProc struct {
	pids []int
	comm map[int]string
	fds  map[int][]string
}

func (f fakeProc) PIDs() ([]int, error)                { return f.pids, nil }
func (f fakeProc) Comm(pid int) string                 { return f.comm[pid] }
func (f fakeProc) FDTargets(pid int) ([]string, error) { return f.fds[pid], nil }

func TestDetectHolders(t *testing.T) {
	fp := fakeProc{
		pids: []int{100, 200, 300},
		comm: map[int]string{100: "shairport-sync", 200: "roonbridge", 300: "bash"},
		fds: map[int][]string{
			100: {"/dev/snd/pcmC1D0p", "/dev/null", "/dev/snd/pcmC1D0p"},
			200: {"/dev/snd/pcmC1D0p"},
			300: {"/dev/snd/controlC1", "/dev/pts/0"},
		},
	}
	h := DetectHolders(fp)
	if len(h) != 2 {
		t.Fatalf("expected 2 holders (dedup), got %d: %+v", len(h), h)
	}
	procs := map[string]bool{}
	for _, x := range h {
		procs[x.Process] = true
		if x.Device != "/dev/snd/pcmC1D0p" {
			t.Fatalf("unexpected device %q", x.Device)
		}
	}
	if !procs["shairport-sync"] || !procs["roonbridge"] {
		t.Fatalf("holders=%+v", h)
	}
}

func TestPCMPlaybackRegex(t *testing.T) {
	for _, ok := range []string{"/dev/snd/pcmC0D0p", "/dev/snd/pcmC1D3p"} {
		if !pcmPlayback.MatchString(ok) {
			t.Fatalf("should match %q", ok)
		}
	}
	for _, no := range []string{"/dev/snd/pcmC0D0c", "/dev/snd/controlC0", "/dev/null"} {
		if pcmPlayback.MatchString(no) {
			t.Fatalf("should not match %q", no)
		}
	}
}

func TestServiceProcesses(t *testing.T) {
	got := ServiceProcesses(fakeProc{
		pids: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12},
		comm: map[int]string{
			1: "systemd", 2: "shairport-sync", 3: "shairport-sync-", 4: "networkaudiod",
			5: "RoonBridge", 6: "RAATServer", 7: "upmpdcli", 8: "mpd",
			9: "spotifyd", 10: "snapclient", 11: "squeezelite", 12: "gmediarenderer",
		},
	})
	want := map[string]int{
		"shairport-sync": 2, "networkaudiod": 1, "roonbridge": 2, "upmpdcli": 1,
		"mpd": 1, "spotifyd": 1, "snapclient": 1, "squeezelite": 1, "gmediarenderer": 1,
	}
	if len(got) != len(want) {
		t.Fatalf("unexpected discoveries: %v", got)
	}
	for app, n := range want {
		if len(got[app]) != n {
			t.Errorf("%s: expected %d processes, got %v", app, n, got[app])
		}
	}
	if got["shairport-sync"][0].PID != 2 || got["shairport-sync"][1].PID != 3 {
		t.Errorf("shairport pids not in order: %v", got["shairport-sync"])
	}
	if got["mpd"][0].Comm != "mpd" {
		t.Errorf("mpd comm lost: %v", got["mpd"])
	}
}

func TestServiceProcessesMPDAlone(t *testing.T) {
	// A pure-MPD terminal (no upmpdcli process) must not light the UPnP/DLNA card.
	got := ServiceProcesses(fakeProc{pids: []int{1, 2}, comm: map[int]string{1: "mpd", 2: "systemd"}})
	if _, ok := got["upmpdcli"]; ok {
		t.Fatal("bare mpd must not be attributed to upmpdcli")
	}
	if len(got) != 1 || len(got["mpd"]) != 1 {
		t.Fatalf("expected only mpd discovered, got %v", got)
	}
}

type fakeRunner struct {
	out string
	err error
}

func (f fakeRunner) Run(context.Context, string, ...string) (string, error) {
	return f.out, f.err
}

func TestProbeDevicesAt(t *testing.T) {
	dir := t.TempDir()
	report := ProbeDevicesAt(fakeRunner{out: aplaySample}, dir)
	if !report.Available || report.Error != "" || len(report.Devices) != 2 {
		t.Fatalf("report=%+v", report)
	}
}

func TestProbeDevicesAtErrors(t *testing.T) {
	report := ProbeDevicesAt(fakeRunner{}, filepath.Join(t.TempDir(), "missing"))
	if report.Available || report.Error == "" || len(report.Devices) != 0 {
		t.Fatalf("missing device dir report=%+v", report)
	}
	report = ProbeDevicesAt(fakeRunner{err: errors.New("permission denied")}, t.TempDir())
	if !report.Available || report.Error == "" || len(report.Devices) != 0 {
		t.Fatalf("aplay error report=%+v", report)
	}
}
