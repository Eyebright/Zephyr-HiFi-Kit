package main

import (
	"path/filepath"
	"testing"
)

// TestResolveDeviceKey pins the two spellings a user has. The server only ever
// accepts "<node>::<hw>", but the console prints the bare ALSA name, so the
// remote must accept both and store only the canonical one.
func TestResolveDeviceKey(t *testing.T) {
	const node = "n-30ce27ec"
	for _, tc := range []struct{ in, want string }{
		{"hw:0,0", "n-30ce27ec::hw:0,0"},
		{"  hw:2,0 ", "n-30ce27ec::hw:2,0"},
		{"n-30ce27ec::hw:1,0", "n-30ce27ec::hw:1,0"},
	} {
		if got := resolveDeviceKey(node, tc.in); got != tc.want {
			t.Errorf("resolveDeviceKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := hwOfDeviceKey("n-30ce27ec::hw:3,0"); got != "hw:3,0" {
		t.Errorf("hwOfDeviceKey = %q, want hw:3,0", got)
	}
	if got := hwOfDeviceKey("hw:3,0"); got != "hw:3,0" {
		t.Errorf("hwOfDeviceKey on bare name = %q", got)
	}
}

// TestDeviceBodyCarriesKey guards the real contract bug: the server decodes
// device_key from the JSON body on volume/seek/sleep/queue-mode, and a client
// that sends it only as a query parameter has its target silently replaced by
// the node's configured output.
func TestDeviceBodyCarriesKey(t *testing.T) {
	body := deviceBody("n-1::hw:0,0", map[string]any{"volume": 45})
	if body["device_key"] != "n-1::hw:0,0" {
		t.Fatalf("device_key missing from body: %v", body)
	}
	if body["volume"] != 45 {
		t.Fatalf("existing fields must survive: %v", body)
	}
	// An empty key is the "server, pick your default" case and must not send a
	// blank field that the handler would read as an unknown device.
	if b := deviceBody("", nil); len(b) != 0 {
		t.Fatalf("empty key should add nothing, got %v", b)
	}
}

func TestParsePosition(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{
		{"90", 90000},
		{"1:30", 90000},
		{"0:05", 5000},
		{"90000ms", 90000},
		{"90000MS", 90000},
		{"0", 0},
	} {
		got, err := parsePosition(tc.in)
		if err != nil {
			t.Errorf("parsePosition(%q) error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parsePosition(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "abc", "-5", "1:2:3:4", "1:x"} {
		if _, err := parsePosition(bad); err == nil {
			t.Errorf("parsePosition(%q) should fail", bad)
		}
	}
}

func TestNewClientCanonicalization(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"192.168.0.6", "http://192.168.0.6"},
		{"http://192.168.0.6/", "http://192.168.0.6"},
		{"http://192.168.0.6:80", "http://192.168.0.6"},
		{"https://zephyr.local:443", "https://zephyr.local"},
		{"http://192.168.0.6:8080", "http://192.168.0.6:8080"},
		{"[::1]:7800", "http://[::1]:7800"},
	} {
		c, err := newClient(tc.in)
		if err != nil {
			t.Errorf("newClient(%q) error: %v", tc.in, err)
			continue
		}
		if c.base != tc.want {
			t.Errorf("newClient(%q).base = %q, want %q", tc.in, c.base, tc.want)
		}
	}
	for _, bad := range []string{"", "ftp://host", "http://host/path", "http://user:pw@host"} {
		if _, err := newClient(bad); err == nil {
			t.Errorf("newClient(%q) should fail", bad)
		}
	}
}

func TestMatchNode(t *testing.T) {
	nodes := []nodeView{
		{NodeID: "n-aaa111", Alias: "moode"},
		{NodeID: "n-bbb222", Alias: "Armbian-61"},
	}
	for _, tc := range []struct{ arg, want string }{
		{"moode", "n-aaa111"},
		{"MOODE", "n-aaa111"},
		{"n-bbb", "n-bbb222"},
		{"0", "n-aaa111"},
		{"1", "n-bbb222"},
		{"armbian", "n-bbb222"},
	} {
		got, ok := matchNode(nodes, tc.arg)
		if !ok || got != tc.want {
			t.Errorf("matchNode(%q) = %q,%v want %q,true", tc.arg, got, ok, tc.want)
		}
	}
	if _, ok := matchNode(nodes, ""); ok {
		t.Error("empty argument must not match")
	}
	if _, ok := matchNode(nodes, "9"); ok {
		t.Error("out-of-range index must not match")
	}
}

// TestConfigDeviceMemory covers the two ways a remembered output goes wrong: a
// node switch must not reuse the old terminal's key, and a value written by an
// earlier build as a bare hw name must stop being read.
func TestConfigDeviceMemory(t *testing.T) {
	cfg := &config{Version: configVersion, path: filepath.Join(t.TempDir(), "config.json")}
	const base = "http://192.168.0.6"

	if err := cfg.remember(base, "西风", "n-one", "n-one::hw:3,0"); err != nil {
		t.Fatal(err)
	}
	if got := cfg.deviceFor(base, "n-one"); got != "n-one::hw:3,0" {
		t.Fatalf("deviceFor same node = %q", got)
	}
	if got := cfg.deviceFor(base, "n-two"); got != "" {
		t.Fatalf("deviceFor other node = %q, want empty", got)
	}
	if cfg.find(base).DeviceKey != "n-one::hw:3,0" {
		t.Fatal("querying another node must not erase this node's memory")
	}

	// Legacy bare value: deviceFor reports empty and clears it in memory, so the
	// next save writes the corrected row.
	row := cfg.find(base)
	row.DeviceKey = "hw:2,0"
	if got := cfg.deviceFor(base, "n-one"); got != "" {
		t.Fatalf("bare legacy key = %q, want empty", got)
	}
	if row.DeviceKey != "" {
		t.Fatalf("legacy key was not dropped in memory: %q", row.DeviceKey)
	}

	// An explicit clear survives a reload.
	row.DeviceKey = "n-one::hw:0,0"
	if err := cfg.save(); err != nil {
		t.Fatal(err)
	}
	if err := cfg.clearDevice(base, "n-one"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZEPHYR_REMOTE_CONFIG", cfg.path)
	reloaded, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.deviceFor(base, "n-one"); got != "" {
		t.Fatalf("cleared device came back: %q", got)
	}
	if reloaded.find(base).Name != "西风" {
		t.Fatalf("reload lost the server name: %+v", reloaded.find(base))
	}
}

func TestConfigEmptyRememberKeepsMemory(t *testing.T) {
	cfg := &config{Version: configVersion, path: filepath.Join(t.TempDir(), "config.json")}
	const base = "http://127.0.0.1:8080"
	if err := cfg.remember(base, "西风", "n-one", "n-one::hw:3,0"); err != nil {
		t.Fatal(err)
	}
	// A verb that only knows the address must not wipe a working pick.
	if err := cfg.remember(base, "", "", ""); err != nil {
		t.Fatal(err)
	}
	s := cfg.find(base)
	if s.NodeID != "n-one" || s.DeviceKey != "n-one::hw:3,0" || s.Name != "西风" {
		t.Fatalf("remember with empty fields lost state: %+v", s)
	}
	// touch keeps the row too, and an unknown base becomes the default.
	if err := cfg.touch(base); err != nil {
		t.Fatal(err)
	}
	if cfg.Last != base {
		t.Fatalf("Last = %q", cfg.Last)
	}
}
