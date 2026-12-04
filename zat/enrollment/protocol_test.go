package enrollment

import (
	"strings"
	"testing"

	"hifihub/zat"
)

func TestTXTRoundTrip(t *testing.T) {
	want := Metadata{Protocol: Protocol, MachineID: "machine-1", Arch: "arm64", Version: "0.89", Fingerprint: zat.SPKIPin([]byte("test")), Port: 45321}
	got, err := ParseTXT(want.TXT())
	if err != nil || got != want {
		t.Fatalf("round trip: %v %+v", err, got)
	}
}

func TestTXTRejectsMalformed(t *testing.T) {
	valid := Metadata{Protocol: Protocol, MachineID: "machine-1", Arch: "arm64", Version: "0.89", Fingerprint: zat.SPKIPin([]byte("test")), Port: 45321}.TXT()
	for _, pair := range [][2]string{
		{"protocol=1", "protocol=2"}, {"machine_id=machine-1", "machine_id="},
		{"arch=arm64", "arch=bad\narch"}, {"version=0.89", "version=" + strings.Repeat("x", 256)},
		{"port=45321", "port=65536"}, {"port=45321", "port=0"}, {"port=45321", "port=oops"},
		{"arch=arm64", "protocol=1"}, {"version=0.89", "unknown=0.89"},
		{valid[4], "fingerprint=sha256/bad"}, {valid[4], "fingerprint="},
	} {
		t.Run(pair[1], func(t *testing.T) {
			text := append([]string(nil), valid...)
			for i := range text {
				if text[i] == pair[0] {
					text[i] = pair[1]
				}
			}
			if _, err := ParseTXT(text); err == nil {
				t.Fatal("accepted invalid TXT")
			}
		})
	}
	if _, err := ParseTXT(valid[:5]); err == nil {
		t.Fatal("accepted incomplete TXT")
	}
}
