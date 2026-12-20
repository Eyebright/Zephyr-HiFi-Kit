package config

import (
	"os"
	"strings"
	"testing"
)

// The mDNS host label and the certificate SAN entry come from one cleaned name: a
// hostname has been seen arriving with a port, upper case, padding or a trailing
// dot, and none of those survive a DNS label or read back as the name the
// advertisement published. Cleaning must be idempotent on everything already valid.

func TestCleanHostNameShapes(t *testing.T) {
	cases := []struct{ in, want string }{
		{"hifi-pi", "hifi-pi"},
		{"HiFi-Pi", "hifi-pi"},
		{"  hifi-pi  ", "hifi-pi"},
		{"hifi-pi.", "hifi-pi"},
		{"hifi-pi.local.", "hifi-pi.local"},
		{"192.168.0.7:8443", "192.168.0.7"},
		{"[fe80::1%eth0]:5353", "fe80::1%eth0"},
		{"hifi-pi:8080", "hifi-pi"},
		{"", ""},
		{".", ""},
		{":8080", ""},
	}
	for _, tc := range cases {
		if got := cleanHostName(tc.in); got != tc.want {
			t.Errorf("cleanHostName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// Whichever form the host reports, the config-facing name must already be in label
// shape: the same value feeds the SRV target and the SAN set, and one stray dot or
// port would make the two disagree about which host is being advertised.
func TestSystemHostNameIsAlreadyClean(t *testing.T) {
	raw, err := os.Hostname()
	if err != nil {
		t.Skipf("host has no readable name: %v", err)
	}
	got := systemHostName()
	if got != cleanHostName(got) {
		t.Fatalf("systemHostName() = %q, not its own normal form", got)
	}
	if strings.ContainsAny(got, " \t:") {
		t.Fatalf("systemHostName() kept decoration from %q: %q", raw, got)
	}
}

func TestMDNSHostnameEnvOverrideAndDefault(t *testing.T) {
	t.Setenv("HIFIHUB_DATA_DIR", t.TempDir())
	t.Setenv("HIFIHUB_DISCOVERY_ID", "mdns-hostname")

	t.Setenv("HIFIHUB_MDNS_HOSTNAME", "Studio.Server.9:9000")
	if got := Load().MDNSHostname; got != "studio.server.9" {
		t.Fatalf("override not cleaned: %q, want %q", got, "studio.server.9")
	}

	t.Setenv("HIFIHUB_MDNS_HOSTNAME", "")
	if got := Load().MDNSHostname; got != systemHostName() {
		t.Fatalf("default = %q, want the machine name %q", got, systemHostName())
	}
}
