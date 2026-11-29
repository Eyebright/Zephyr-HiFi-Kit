package remotecontrol

import (
	"encoding/binary"
	"testing"
	"unsafe"
)

func TestLinuxInputEventSize(t *testing.T) {
	if linuxInputEventSize != 16 && linuxInputEventSize != 24 {
		t.Fatalf("unexpected input_event size %d", linuxInputEventSize)
	}
	want := 24
	if unsafe.Sizeof(int(0)) == 4 {
		want = 16
	}
	if linuxInputEventSize != want {
		t.Fatalf("input_event size = %d, want %d", linuxInputEventSize, want)
	}
}

func TestParseEventLayouts(t *testing.T) {
	for _, size := range []int{16, 24} {
		b := make([]byte, size)
		off := size - 8
		binary.NativeEndian.PutUint16(b[off:], EVKey)
		binary.NativeEndian.PutUint16(b[off+2:], KeyNextSong)
		binary.NativeEndian.PutUint32(b[off+4:], 1)
		got := parseEvent(b)
		if got.Type != EVKey || got.Code != KeyNextSong || got.Value != 1 {
			t.Fatalf("size %d: got %+v", size, got)
		}
	}
}

func TestDevicePathOverride(t *testing.T) {
	got, err := devicePaths("/dev/input/event7")
	if err != nil || len(got) != 1 || got[0] != "/dev/input/event7" {
		t.Fatalf("override: %v, %v", got, err)
	}
	for _, path := range []string{"/dev/snd/pcmC0D0p", "/dev/input/eventevil", "event7"} {
		if _, err := devicePaths(path); err == nil {
			t.Fatalf("invalid input device path %q must be rejected", path)
		}
	}
}
