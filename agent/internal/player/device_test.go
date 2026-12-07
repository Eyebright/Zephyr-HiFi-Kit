package player

import "testing"

func TestAndroidDeviceID(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"and:7", 7, true},
		{"and:0", 0, true},
		{"and:2147483647", 2147483647, true},
		{"and:", 0, false},
		{"and:abc", 0, false},
		{"and:-1", 0, false},
		{"and:99999999999999", 0, false},
		{"and:1x", 0, false},
		{"default", 0, false},
		{"hw:0,0", 0, false},
		{"usb:1234:5678", 0, false},
		{"", 0, false},
	}
	for _, c := range cases {
		got, ok := androidDeviceID(c.in)
		if got != c.want || ok != c.ok {
			t.Fatalf("androidDeviceID(%q) = %d,%v want %d,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestPlugDeviceFallback(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"hw:3,0", "plughw:3,0", true},
		{"hw:0,1", "plughw:0,1", true},
		{"default", "", false},
		{"null", "", false},
		{"plughw:3,0", "", false},
	}
	for _, c := range cases {
		got, ok := plugDevice(c.in)
		if got != c.want || ok != c.ok {
			t.Fatalf("plugDevice(%q) = %q,%v want %q,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}
