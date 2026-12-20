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

// TestLocalReadonlyAuth pins the T19 switch: off by default (the console keeps
// its byte-identical open-read behaviour), on via env or config-file key.
func TestLocalReadonlyAuth(t *testing.T) {
	if c := Default(); c.LocalReadonlyAuth {
		t.Fatal("LocalReadonlyAuth must default to false")
	}
	t.Setenv("HIFIHUB_AGENT_DATA_DIR", t.TempDir())
	if c := Load(); c.LocalReadonlyAuth {
		t.Fatal("Load default must stay false")
	}
	t.Setenv("HIFIHUB_AGENT_LOCAL_READONLY_AUTH", "true")
	if c := Load(); !c.LocalReadonlyAuth {
		t.Fatal("env true must enable readonly auth")
	}
	t.Setenv("HIFIHUB_AGENT_LOCAL_READONLY_AUTH", "false")
	if c := Load(); c.LocalReadonlyAuth {
		t.Fatal("env false must keep it disabled")
	}
	// The shipped agent.env style accepts both bare and prefixed keys. Clear the
	// env override first: Load applies env after the file, so it would mask it.
	os.Unsetenv("HIFIHUB_AGENT_LOCAL_READONLY_AUTH")
	dir := t.TempDir()
	envFile := filepath.Join(dir, "agent.env")
	if err := os.WriteFile(envFile, []byte("LOCAL_READONLY_AUTH=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HIFIHUB_AGENT_CONFIG", envFile)
	if c := Load(); !c.LocalReadonlyAuth {
		t.Fatal("config-file key must enable readonly auth")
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
	// A state file written before TLS existed carries no transport fields, so the
	// upgraded terminal falls back to today's opportunistic default: try TLS, and
	// keep working in plaintext against a source that refuses it.
	if c.ZATTLS != "auto" || c.ZATSPKI != "" {
		t.Fatalf("legacy state resolved to %q pin %q", c.ZATTLS, c.ZATSPKI)
	}
}

func TestZATTLSPolicyAndPin(t *testing.T) {
	t.Setenv("HIFIHUB_AGENT_DATA_DIR", t.TempDir())
	t.Setenv("HIFIHUB_AGENT_ZAT_TLS", "require")
	t.Setenv("HIFIHUB_AGENT_ZAT_SPKI", " sha256/AAAA ")
	c := Load()
	if c.ZATTLS != "require" || c.ZATSPKI != "sha256/AAAA" {
		t.Fatalf("explicit policy = %q pin %q", c.ZATTLS, c.ZATSPKI)
	}
	t.Setenv("HIFIHUB_AGENT_ZAT_TLS", "false")
	t.Setenv("HIFIHUB_AGENT_ZAT_SPKI", "BBBB")
	c = Load()
	if c.ZATTLS != "off" || c.ZATSPKI != "sha256/BBBB" {
		t.Fatalf("alias policy = %q pin %q", c.ZATTLS, c.ZATSPKI)
	}
	// An unreadable value is off, never a silent "probably encrypted".
	t.Setenv("HIFIHUB_AGENT_ZAT_TLS", "requier")
	c = Load()
	if c.ZATTLS != "off" {
		t.Fatalf("typo resolved to %q, want off", c.ZATTLS)
	}
	// With no environment override the persisted endpoint decides.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server-url.json"),
		[]byte(`{"server_url":"http://10.0.0.2:8080","zat_addr":"10.0.0.2:7800","zat_tls":"auto","zat_spki":"sha256/CCCC"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HIFIHUB_AGENT_DATA_DIR", dir)
	t.Setenv("HIFIHUB_AGENT_ZAT_TLS", "")
	t.Setenv("HIFIHUB_AGENT_ZAT_SPKI", "")
	c = Load()
	if c.ZATTLS != "auto" || c.ZATSPKI != "sha256/CCCC" {
		t.Fatalf("persisted transport = %q pin %q", c.ZATTLS, c.ZATSPKI)
	}
	// The environment still wins over what a previous run recorded.
	t.Setenv("HIFIHUB_AGENT_ZAT_TLS", "require")
	if c = Load(); c.ZATTLS != "require" {
		t.Fatalf("environment did not override the state file: %q", c.ZATTLS)
	}
}

// TestPersistedExplicitOffSurvivesDefaultChange is the operator's opt-out guarantee:
// switching the shipped default to opportunistic TLS must not silently re-enable
// TLS on a terminal that was told to stay in plaintext.
func TestPersistedExplicitOffSurvivesDefaultChange(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server-url.json"),
		[]byte(`{"server_url":"http://10.0.0.3:8080","zat_addr":"10.0.0.3:7800","zat_tls":"off","zat_spki":"sha256/DDDD"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HIFIHUB_AGENT_DATA_DIR", dir)
	t.Setenv("HIFIHUB_AGENT_ZAT_TLS", "")
	t.Setenv("HIFIHUB_AGENT_ZAT_SPKI", "")
	if c := Load(); c.ZATTLS != "off" || c.ZATSPKI != "sha256/DDDD" {
		t.Fatalf("persisted off was rewritten to %q pin %q", c.ZATTLS, c.ZATSPKI)
	}
	// A terminal with nothing persisted at all gets the opportunistic default.
	t.Setenv("HIFIHUB_AGENT_DATA_DIR", t.TempDir())
	if c := Load(); c.ZATTLS != "auto" {
		t.Fatalf("fresh terminal policy = %q, want auto", c.ZATTLS)
	}
}

// TestDiscoveryPortOverride asserts the sweep/browse fallback port is env-overridable
// while an unset or invalid value keeps the conservative 8080 default.
func TestDiscoveryPortOverride(t *testing.T) {
	t.Setenv("HIFIHUB_AGENT_DATA_DIR", t.TempDir())
	if c := Load(); c.DiscoveryPort != 8080 {
		t.Fatalf("default discovery port = %d, want 8080", c.DiscoveryPort)
	}
	t.Setenv("HIFIHUB_AGENT_DISCOVERY_PORT", "9600")
	if c := Load(); c.DiscoveryPort != 9600 {
		t.Fatalf("env port = %d, want 9600", c.DiscoveryPort)
	}
	for _, bad := range []string{"", "0", "-1", "70000", "abc"} {
		t.Setenv("HIFIHUB_AGENT_DISCOVERY_PORT", bad)
		if c := Load(); c.DiscoveryPort != 8080 {
			t.Fatalf("invalid port %q changed default to %d", bad, c.DiscoveryPort)
		}
	}
}
