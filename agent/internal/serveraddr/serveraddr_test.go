package serveraddr

import (
	"os"
	"path/filepath"
	"testing"
)

// The pin and the policy describe one endpoint, so moving the endpoint must not
// carry the trust across: a terminal that follows its server to a new address has
// to start trust-on-first-use again.
func TestWithEndpointKeepsPolicyAndDropsForeignPin(t *testing.T) {
	st := State{
		ServerURL: "http://192.168.1.10:8080",
		ZATAddr:   "192.168.1.10:7800",
		ZATTLS:    "require",
		ZATSPKI:   "sha256/AAAA",
	}
	same := st.WithEndpoint("http://192.168.1.10:9000", "192.168.1.10:7800")
	if same.ZATSPKI != "sha256/AAAA" || same.ZATTLS != "require" {
		t.Fatalf("unchanged source lost its trust: %+v", same)
	}
	moved := st.WithEndpoint("http://192.168.1.20:8080", "192.168.1.20:7800")
	if moved.ZATSPKI != "" {
		t.Fatalf("pin followed the terminal to another host: %q", moved.ZATSPKI)
	}
	if moved.ZATTLS != "require" {
		t.Fatalf("policy = %q, want the operator setting preserved", moved.ZATTLS)
	}
}

// SavePin records the key of the endpoint that is already saved and refuses to
// annotate any other one, since a pin written against the wrong address would lock
// the terminal out of the server it is actually talking to.
func TestSavePinOnlyAnnotatesTheCurrentEndpoint(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, State{ServerURL: "http://h:8080", ZATAddr: "h:7800", ZATTLS: "auto"}); err != nil {
		t.Fatal(err)
	}
	if err := SavePin(dir, "other:7800", "sha256/BBBB"); err != nil {
		t.Fatal(err)
	}
	if st, _ := Load(dir); st.ZATSPKI != "" {
		t.Fatalf("pin written for a different source: %q", st.ZATSPKI)
	}
	if err := SavePin(dir, "h:7800", ""); err != nil {
		t.Fatal(err)
	}
	if err := SavePin(dir, "h:7800", "sha256/BBBB"); err != nil {
		t.Fatal(err)
	}
	st, ok := Load(dir)
	if !ok || st.ZATSPKI != "sha256/BBBB" || st.ZATTLS != "auto" || st.ServerURL != "http://h:8080" {
		t.Fatalf("state after pinning = %+v", st)
	}
}

// An advertisement only carries a policy the terminal can understand, and a key it has
// no reason to distrust. Three rules matter here: an unrecognised policy leaves the
// operator's setting alone, a pin this address already earned is never replaced
// quietly, and a moved address starts from the advertised key.
func TestWithTransportAdoptsOnlyWhatItCanTrust(t *testing.T) {
	st := State{
		ServerURL: "http://192.168.1.10:8080",
		ZATAddr:   "192.168.1.10:7800",
		ZATTLS:    "auto",
		ZATSPKI:   "sha256/AAAA",
	}
	// Same address, different key: that is the MITM signal pinning exists for, so
	// the recorded pin stands and the next handshake fails instead of trusting it.
	swapped := st.WithTransport(st.ServerURL, st.ZATAddr, "require", "sha256/EVIL")
	if swapped.ZATSPKI != "sha256/AAAA" {
		t.Fatalf("advertised key replaced an earned pin: %q", swapped.ZATSPKI)
	}
	if swapped.ZATTLS != "require" {
		t.Fatalf("policy = %q, want the advertised require", swapped.ZATTLS)
	}
	// Junk policy, including the empty advertisement an older server sends, keeps
	// the configured mode; a stripped field must not read as "use plaintext".
	for _, mode := range []string{"", "maybe", "off-ish"} {
		got := st.WithTransport(st.ServerURL, st.ZATAddr, mode, "")
		if got.ZATTLS != "auto" {
			t.Fatalf("policy %q changed the setting to %q", mode, got.ZATTLS)
		}
		if got.ZATSPKI != "sha256/AAAA" {
			t.Fatalf("empty advertisement cleared the pin: %q", got.ZATSPKI)
		}
	}
	// A moved address has no pin to protect, so the advertised key becomes the
	// starting point and a bare digest is normalised to the sha256/ form.
	moved := st.WithTransport("http://192.168.1.20:8080", "192.168.1.20:7800", "require", "QUJD")
	if moved.ZATSPKI != "sha256/QUJD" || moved.ZATTLS != "require" {
		t.Fatalf("moved endpoint = %+v", moved)
	}
	// Moving without an advertisement leaves trust-on-first-use to fill the key in.
	blind := st.WithTransport("http://192.168.1.20:8080", "192.168.1.20:7800", "", "")
	if blind.ZATSPKI != "" {
		t.Fatalf("foreign pin carried to a new source: %q", blind.ZATSPKI)
	}
	if blind.ZATTLS != "auto" {
		t.Fatalf("policy = %q, want auto carried across the move", blind.ZATTLS)
	}
}

// A state file written by an agent that predates TLS has no transport fields at all.
// Loading it must not invent a policy, and re-saving the endpoint must not corrupt it.
func TestOldStateFileHasNoTransportFields(t *testing.T) {
	dir := t.TempDir()
	old := `{"server_url":"http://192.168.1.10:8080","zat_addr":"192.168.1.10:7800"}`
	if err := os.WriteFile(filepath.Join(dir, "server-url.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	st, ok := Load(dir)
	if !ok {
		t.Fatal("legacy state rejected")
	}
	if st.ZATTLS != "" || st.ZATSPKI != "" {
		t.Fatalf("legacy state invented transport fields: %+v", st)
	}
	if err := Save(dir, st.WithEndpoint("http://192.168.1.11:8080", "192.168.1.11:7800")); err != nil {
		t.Fatal(err)
	}
	again, ok := Load(dir)
	if !ok || again.ZATTLS != "" || again.ZATSPKI != "" {
		t.Fatalf("rewritten legacy state = %+v", again)
	}
}
