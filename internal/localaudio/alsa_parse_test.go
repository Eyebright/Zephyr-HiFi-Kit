package localaudio

import (
	"reflect"
	"testing"
)

// The parsers are platform-neutral so the Linux enumeration can be checked
// without a Linux box: only the code that shells out is build-tagged.

func TestParseAplayL(t *testing.T) {
	out := "card 0: PCH [HDA Intel PCH], device 0: ALC892 Analog [ALC892 Analog]\n" +
		"  Subdevices: 0/1\n" +
		"  Subdevice #0: subdevice #0\n" +
		"card 0: PCH [HDA Intel PCH], device 3: HDMI 0 [HDMI 0]\n" +
		"  Subdevices: 1/1\n" +
		"  Subdevice #0: subdevice #0\n" +
		"card 1: Device [USB Audio Device], device 0: USB Audio [USB Audio]\n" +
		"  Subdevices: 1/1\n"
	got := parseAplayL(out)
	want := []Device{
		{ID: "hw:0,0", Name: "HDA Intel PCH · ALC892 Analog"},
		{ID: "hw:0,3", Name: "HDA Intel PCH · HDMI 0"},
		{ID: "hw:1,0", Name: "USB Audio Device · USB Audio"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseAplayL = %+v, want %+v", got, want)
	}
	if got := parseAplayL("No soundcards found\n"); len(got) != 0 {
		t.Fatalf("footer text became a device: %+v", got)
	}
}

func TestParseAplayLSkipsSoundServerAliases(t *testing.T) {
	// An `aplay -L` blob: alias names with a description under each. None of them
	// name a card and a device, so none of them are outputs a person can pick.
	aliasOnly := "default\n    Default Audio Device\nsysdefault\n    System Default\n" +
		"pulse\n    PulseAudio Sound Server\npipewire\n    PipeWire Sound Server\n"
	if got := parseAplayL(aliasOnly); len(got) != 0 {
		t.Fatalf("aliases became devices: %+v", got)
	}
}

func TestBracketOrRaw(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"PCH [HDA Intel PCH]", "HDA Intel PCH"},
		{"ALC892 Analog [ALC892 Analog]", "ALC892 Analog"},
		{"Plain Name,", "Plain Name"},
	} {
		if got := bracketOrRaw(tc.in); got != tc.want {
			t.Errorf("bracketOrRaw(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
