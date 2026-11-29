package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoteControlConfig(t *testing.T) {
	c := Default()
	if !c.RemoteControl || c.RemoteDevice != "" {
		t.Fatalf("remote defaults = %+v", c)
	}
	t.Setenv("HIFIHUB_AGENT_DATA_DIR", t.TempDir())
	t.Setenv("HIFIHUB_AGENT_REMOTE_CONTROL", "false")
	t.Setenv("HIFIHUB_AGENT_REMOTE_DEVICE", "/dev/input/event3")
	c = Load()
	if c.RemoteControl || c.RemoteDevice != "/dev/input/event3" {
		t.Fatalf("remote overrides = %+v", c)
	}
}

func TestDiscoveredURLOverridesDefault(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server-url.json"),
		[]byte(`{"server_url":"http://192.168.0.41:8080","zat_addr":"192.168.0.41:7800"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HIFIHUB_AGENT_DATA_DIR", dir)
	t.Setenv("HIFIHUB_AGENT_SERVER_URL", "")
	c := Load()
	if c.ServerURL != "http://192.168.0.41:8080" || c.ZATAddr != "192.168.0.41:7800" {
		t.Fatalf("config = %+v", c)
	}
}
