//go:build windows

package localaudio

import (
	"os"
	"strings"
	"testing"
)

func TestWindowsDevicesEnumerate(t *testing.T) {
	list, detail := Devices()
	seen := map[string]bool{}
	used := map[uintptr]string{}
	for _, d := range list {
		if !strings.HasPrefix(d.ID, "win:") {
			t.Fatalf("device id %q is not namespaced", d.ID)
		}
		if seen[d.ID] {
			t.Fatalf("duplicate device id %q", d.ID)
		}
		seen[d.ID] = true
		if d.Name == "" {
			t.Fatalf("device %q has no display name", d.ID)
		}
		// One speaker listed twice is the failure an operator would notice: the
		// same output, two rows, two labels. Resolving ids touches no hardware.
		if index, _, err := waveOutIndex(d.ID); err == nil {
			if other, dup := used[index]; dup {
				t.Errorf("%s and %s are both waveOut %d", other, d.ID, index)
			}
			used[index] = d.ID
		}
		t.Logf("%s = %s", d.ID, d.Name)
	}
	if len(list) == 0 && detail == "" {
		t.Fatal("an empty list must say why")
	}
	if len(list) > 0 && detail != "" {
		t.Fatalf("a usable list must not also complain: %s", detail)
	}
}

// TestWindowsDeviceMapping resolves each enumerated output to the waveOut
// device it plays through. It touches no audio hardware, so it is safe anywhere
// with a render endpoint; the machine default must always resolve.
func TestWindowsDeviceMapping(t *testing.T) {
	if os.Getenv("HIFIHUB_TEST_LOCAL_AUDIO") != "1" {
		t.Skip("set HIFIHUB_TEST_LOCAL_AUDIO=1 to resolve this machine's outputs")
	}
	if _, _, err := waveOutIndex(""); err != nil {
		t.Fatalf("the machine default must open: %v", err)
	}
	list, _ := Devices()
	used := map[uintptr]string{}
	for _, d := range list {
		index, label, err := waveOutIndex(d.ID)
		if err != nil {
			t.Errorf("%s (%s): %v", d.ID, d.Name, err)
			continue
		}
		// Two ids for one speaker would give the operator the same output twice,
		// with different labels for it.
		if other, dup := used[index]; dup {
			t.Errorf("%s and %s both resolve to waveOut %d", other, d.ID, index)
		}
		used[index] = d.ID
		t.Logf("%s -> waveOut %d as %q", d.ID, index, label)
	}
}

// Opening the sink is where a mapping mistake becomes a playback failure, so the
// same opt-in run that resolves each id also opens it. No frame is written, so
// nothing reaches the speaker.
func TestWindowsSinkOpensEachOutput(t *testing.T) {
	if os.Getenv("HIFIHUB_TEST_LOCAL_AUDIO") != "1" {
		t.Skip("set HIFIHUB_TEST_LOCAL_AUDIO=1 to open this machine's outputs")
	}
	list, _ := Devices()
	for _, d := range list {
		sink, err := newSink(d.ID, 48000, 2, 50)
		if err != nil {
			t.Errorf("open %s (%s): %v", d.ID, d.Name, err)
			continue
		}
		if err := sink.Close(); err != nil {
			t.Errorf("close %s: %v", d.ID, err)
		}
		t.Logf("opened %s (%s)", d.ID, d.Name)
	}
}
