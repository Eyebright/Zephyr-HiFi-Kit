package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/update"
)

func writeRelease(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func testOptions(dir string) options {
	return options{
		version: "1.11.0", channel: "stable", releaseDir: dir, native: "amd64",
		pagesBase:    defaultPagesBase,
		downloadBase: "https://github.com/Eyebright/Zephyr-HiFi-Kit/releases/download/v1.11.0",
		mirrors:      []string{"https://mirror.internal/hifihub/1.11.0"},
		minSupported: "1.10.0", minFrom: "1.10.0", days: 45,
		keyID: defaultKeyID,
		now:   time.Unix(1_800_000_000, 0),
	}
}

// entryByName indexes a discovery result so a test can assert on one published
// filename without depending on the table order.
func entryByName(entries []entryPair) map[string]entryPair {
	out := map[string]entryPair{}
	for _, e := range entries {
		out[e.art.Name] = e
	}
	return out
}

func TestScanReleaseMapsPublishedNames(t *testing.T) {
	dir := writeRelease(t, map[string]string{
		"Zephyr-HiFi-Kit-server-1.11.0.tar.gz":             "srv",
		"Zephyr-HiFi-Kit-server-1.11.0-arm64.tar.gz":       "srv-arm64",
		"Zephyr-HiFi-Kit-server-1.11.0-windows-amd64.zip":  "win",
		"Zephyr-HiFi-Kit-server-1.11.0-audio-amd64.tar.gz": "host-installer",
		"Zephyr-HiFi-Kit-terminal-1.11.0-linux-amd64.deb":  "deb",
		"Zephyr-HiFi-Kit-terminal-1.11.0-linux.tar.gz":     "tar",
		"Zephyr-HiFi-Kit-terminal-1.11.0-audio-arm64.tar.gz": "audio-tar",
		"hifihub-agent_1.11.0_armhf_audio.deb":             "audio-deb",
		"hifihub-agent_1.10.0_amd64.deb":                   "old",
		"SHA256SUMS":                                       "sums",
		"release-notes.md":                                 "notes",
	})
	o := testOptions(dir)
	entries, err := scanRelease(o)
	if err != nil {
		t.Fatal(err)
	}
	by := entryByName(entries)
	// The host installer and the other version's package must not be published as
	// this release's artifacts; neither may the checksum file.
	for _, absent := range []string{
		"Zephyr-HiFi-Kit-server-1.11.0-audio-amd64.tar.gz",
		"hifihub-agent_1.10.0_amd64.deb",
		"SHA256SUMS",
		"release-notes.md",
	} {
		if _, ok := by[absent]; ok {
			t.Errorf("%s should not be published", absent)
		}
	}
	if len(entries) != 7 {
		t.Fatalf("entries=%d want 7: %v", len(entries), names(entries))
	}
	cases := []struct{ name, kind, goos, arch, format, flavor string }{
		{"Zephyr-HiFi-Kit-server-1.11.0.tar.gz", "server", "linux", "amd64", "tar.gz", ""},
		{"Zephyr-HiFi-Kit-server-1.11.0-arm64.tar.gz", "server", "linux", "arm64", "tar.gz", ""},
		{"Zephyr-HiFi-Kit-server-1.11.0-windows-amd64.zip", "server", "windows", "amd64", "zip", ""},
		{"Zephyr-HiFi-Kit-terminal-1.11.0-linux-amd64.deb", "terminal", "linux", "amd64", "deb", ""},
		{"Zephyr-HiFi-Kit-terminal-1.11.0-linux.tar.gz", "terminal", "linux", "amd64", "tar.gz", ""},
		{"Zephyr-HiFi-Kit-terminal-1.11.0-audio-arm64.tar.gz", "terminal", "linux", "arm64", "tar.gz", "audio"},
		{"hifihub-agent_1.11.0_armhf_audio.deb", "terminal", "linux", "armhf", "deb", "audio"},
	}
	for _, c := range cases {
		e, ok := by[c.name]
		if !ok {
			t.Fatalf("%s not discovered", c.name)
		}
		if e.kind != c.kind || e.art.OS != c.goos || e.art.Arch != c.arch || e.art.Format != c.format {
			t.Errorf("%s = %+v/%s/%s kind=%s", c.name, e.art.OS, e.art.Arch, e.art.Format, e.kind)
		}
		if len(e.art.SHA256) != 64 || e.art.Size <= 0 {
			t.Errorf("%s digest/size not computed: %+v", c.name, e.art)
		}
		if e.art.URL != o.downloadBase+"/"+c.name {
			t.Errorf("%s url=%s", c.name, e.art.URL)
		}
		if len(e.art.Mirrors) != 1 || e.art.Mirrors[0] != "https://mirror.internal/hifihub/1.11.0/"+c.name {
			t.Errorf("%s mirrors=%v", c.name, e.art.Mirrors)
		}
		if c.kind == "terminal" && c.flavor != "" && e.flavor != c.flavor {
			t.Errorf("%s flavor=%q", c.name, e.flavor)
		}
	}
}

func TestScanReleaseRejectsEmptyAsset(t *testing.T) {
	dir := writeRelease(t, map[string]string{"Zephyr-HiFi-Kit-server-1.11.0.tar.gz": ""})
	if _, err := scanRelease(testOptions(dir)); err == nil {
		t.Fatal("expected an empty artifact to be refused")
	}
	if _, err := scanRelease(testOptions(filepath.Join(t.TempDir(), "nope"))); err == nil {
		t.Fatal("expected a missing release directory to be reported")
	}
}

func TestArchToken(t *testing.T) {
	for in, want := range map[string]string{
		"x86_64": "amd64", "aarch64": "arm64", "armv7hf": "armhf", "arm": "armhf",
		"amd64": "amd64", "riscv64": "riscv64", "": "amd64",
	} {
		if got := archToken(in, "amd64"); got != want {
			t.Errorf("archToken(%q)=%q want %q", in, got, want)
		}
	}
}

func TestBuildExtendsThePublishedChannel(t *testing.T) {
	dir := writeRelease(t, map[string]string{
		"Zephyr-HiFi-Kit-server-1.11.0.tar.gz":            "srv",
		"Zephyr-HiFi-Kit-terminal-1.11.0-linux-amd64.deb": "deb",
	})
	o := testOptions(dir)
	entries, err := discover(o)
	if err != nil {
		t.Fatal(err)
	}
	prev := &update.Manifest{
		Schema: update.ManifestSchema, Channel: "stable", Sequence: 7,
		GeneratedAt: 1, NotAfter: 2, KeyID: o.keyID,
		Server: update.ServerChannel{
			Recommended:  "1.10.0",
			MinSupported: "1.9.0",
			Versions: []update.ServerRelease{{
				Version: "1.10.0",
				Artifacts: []update.ManifestArtifact{{
					Name: "Zephyr-HiFi-Kit-server-1.10.0.tar.gz", OS: "linux", Arch: "amd64",
					Format: "tar.gz", URL: "https://github.com/Eyebright/Zephyr-HiFi-Kit/releases/download/v1.10.0/Zephyr-HiFi-Kit-server-1.10.0.tar.gz",
					SHA256: hex64("a"),
				}},
			}},
		},
		Terminals: []update.TerminalRelease{
			{Platform: "linux", Arch: "amd64", Flavor: "management", Format: "deb", Version: "1.10.0",
				URL: "https://example.invalid/1.10.0.deb", SHA256: hex64("b")},
			{Platform: "android", Arch: "arm64", Format: "apk", Version: "1.9.4",
				URL: "https://example.invalid/1.9.4.apk", SHA256: hex64("c")},
		},
	}
	m := build(o, entries, prev, o.now)
	if err := m.Validate(); err != nil {
		t.Fatalf("built manifest invalid: %v", err)
	}
	if m.Sequence != 8 {
		t.Errorf("sequence=%d want 8 (published counter +1)", m.Sequence)
	}
	if m.Server.Recommended != "1.11.0" {
		t.Errorf("recommended=%q", m.Server.Recommended)
	}
	// Older releases stay listed so a lagging instance can still pin and verify
	// the version it is on; the new one leads.
	if len(m.Server.Versions) != 2 || m.Server.Versions[0].Version != "1.11.0" || m.Server.Versions[1].Version != "1.10.0" {
		t.Fatalf("versions=%+v", m.Server.Versions)
	}
	if m.Server.Versions[0].MinFrom != "1.10.0" {
		t.Errorf("min_from not carried: %+v", m.Server.Versions[0])
	}
	if m.Server.MinSupported != "1.10.0" {
		t.Errorf("min_supported=%q", m.Server.MinSupported)
	}
	if m.NotAfter <= m.GeneratedAt {
		t.Errorf("validity window %+v..%+v", m.GeneratedAt, m.NotAfter)
	}
	// The superseded amd64 row is replaced, the untouched Android row and the
	// older agent version survive.
	if len(m.Terminals) != 3 {
		t.Fatalf("terminals=%+v", m.Terminals)
	}
	var linux11, android string
	for _, tr := range m.Terminals {
		switch {
		case tr.Platform == "android":
			if tr.Version != "1.9.4" {
				t.Errorf("android row replaced: %+v", tr)
			}
			android = tr.Version
		case tr.Version == "1.11.0":
			linux11 = tr.Flavor
			if tr.MinServer != "1.10.0" || tr.MaxServer != "1.11.0" {
				t.Errorf("compatibility window=%q..%q", tr.MinServer, tr.MaxServer)
			}
			if len(tr.Mirrors) != 1 {
				t.Errorf("mirror not carried: %+v", tr)
			}
		}
	}
	if linux11 != "management" {
		t.Errorf("terminal flavor=%q want management", linux11)
	}
	if android == "" {
		t.Error("android channel lost from the rewritten manifest")
	}
	bundle, ok := m.ServerBundle("1.11.0", "linux", "amd64")
	if !ok || bundle.Name != "Zephyr-HiFi-Kit-server-1.11.0.tar.gz" {
		t.Errorf("server bundle not resolvable: %+v ok=%v", bundle, ok)
	}
	// The console and the installers read the mirror and documentation addresses
	// from the same signed document, so they have to be published with it.
	if svc, ok := m.Service("manifest"); !ok || svc.URL != defaultPagesBase+"/update/v1/stable.json" {
		t.Errorf("manifest link=%+v ok=%v", svc, ok)
	}
	if svc, ok := m.Service("mirror"); !ok || svc.URL != "https://mirror.internal/hifihub/1.11.0" {
		t.Errorf("mirror link=%+v ok=%v", svc, ok)
	}
}

func TestBuildReplacesRepublishedRowsWithoutDuplication(t *testing.T) {
	dir := writeRelease(t, map[string]string{
		"Zephyr-HiFi-Kit-server-1.11.0.tar.gz":            "srv",
		"Zephyr-HiFi-Kit-terminal-1.11.0-linux-amd64.deb": "deb",
	})
	o := testOptions(dir)
	entries, err := discover(o)
	if err != nil {
		t.Fatal(err)
	}
	first := build(o, entries, nil, o.now)
	second := build(o, entries, first, o.now.Add(time.Hour))
	if len(second.Terminals) != 1 {
		t.Fatalf("terminals=%+v want one row after a re-publish", second.Terminals)
	}
	if second.Sequence != first.Sequence+1 {
		t.Fatalf("sequence %d did not advance past %d", second.Sequence, first.Sequence)
	}
	if err := second.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestNextSequence(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	if got := nextSequence(options{sequence: 42}, &update.Manifest{Sequence: 9}, now); got != 42 {
		t.Errorf("explicit sequence=%d", got)
	}
	if got := nextSequence(options{}, &update.Manifest{Sequence: 9}, now); got != 10 {
		t.Errorf("incremented=%d", got)
	}
	if got := nextSequence(options{}, nil, now); got != now.Unix() {
		t.Errorf("fresh channel=%d want the timestamp", got)
	}
}

func TestAndroidEntryJoinsTheMatrixUnderItsOwnVersion(t *testing.T) {
	dir := t.TempDir()
	body := `{"package_name":"hk.zephyr.hifihub","version_name":"1.9.4","version_code":10904,
		"apk_name":"Zephyr-HiFi-Kit-terminal-1.9.4.apk","size":8123,"sha256":"` + hex64("k") + `",
		"signing_cert_sha256":"` + hex64("c") + `","abis":["arm64-v8a","armeabi-v7a"]}`
	o := testOptions(dir)
	o.androidJSON = filepath.Join(dir, "android-endpoint-update.json")
	if err := os.WriteFile(o.androidJSON, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	e, err := androidEntry(o)
	if err != nil {
		t.Fatal(err)
	}
	tr := e.term
	if tr.Platform != "android" || tr.Arch != "arm64" || tr.Format != "apk" || tr.Version != "1.9.4" {
		t.Fatalf("entry=%+v", tr)
	}
	if tr.MaxServer != "1.11.0" || tr.MinServer != "1.10.0" {
		t.Fatalf("window=%q..%q", tr.MinServer, tr.MaxServer)
	}
	if tr.VersionCode != 10904 || tr.SigningCertSHA256 != hex64("c") || len(tr.ABIs) != 2 {
		t.Fatalf("android fields not carried: %+v", tr)
	}
	if tr.URL != o.downloadBase+"/Zephyr-HiFi-Kit-terminal-1.9.4.apk" {
		t.Fatalf("url=%s", tr.URL)
	}
	// A manifest built with the APK row must still answer the Android channel
	// lookup, which asks by platform only.
	if err := os.WriteFile(filepath.Join(dir, "Zephyr-HiFi-Kit-server-1.11.0.tar.gz"), []byte("srv"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := discover(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries=%v want the bundle plus the APK", names(entries))
	}
	m := build(o, entries, nil, o.now)
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	got, ok := m.TerminalFor("android", "", "", "", "1.11.0")
	if !ok || got.Version != "1.9.4" {
		t.Fatalf("TerminalFor(android)=%+v ok=%v", got, ok)
	}
}

func TestAndroidEntryRejectsGarbage(t *testing.T) {
	dir := t.TempDir()
	o := testOptions(dir)
	o.androidJSON = filepath.Join(dir, "android-endpoint-update.json")
	for _, body := range []string{`{}`, `{"version_name":"../x"}`, `not json`} {
		if err := os.WriteFile(o.androidJSON, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := androidEntry(o); err == nil {
			t.Errorf("expected rejection for %s", body)
		}
	}
}

// TestSignedDocumentsPassServerVerification is the contract between the
// publisher and the product: what this command writes must verify against the
// server-side trust root with no shared code beyond the types.
func TestSignedDocumentsPassServerVerification(t *testing.T) {
	dir := writeRelease(t, map[string]string{
		"Zephyr-HiFi-Kit-server-1.11.0.tar.gz":            "srv",
		"Zephyr-HiFi-Kit-terminal-1.11.0-linux-amd64.deb": "deb",
	})
	o := testOptions(dir)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(t.TempDir(), "release.key")
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(priv.Seed())), 0o600); err != nil {
		t.Fatal(err)
	}
	o.keyPath, o.keyID = keyFile, "zephyr-update-test"
	loaded, err := loadPrivateKey(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Equal(priv) {
		t.Fatal("hex seed did not round-trip to the same key")
	}
	entries, err := discover(o)
	if err != nil {
		t.Fatal(err)
	}
	m := build(o, entries, nil, o.now)
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	payload, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	payload = append(payload, '\n')
	sig, err := update.SignManifest(payload, priv, o.keyID)
	if err != nil {
		t.Fatal(err)
	}
	root, err := update.NewTrustRoot(map[string]string{o.keyID: update.PublicKeyBase64(pub)})
	if err != nil {
		t.Fatal(err)
	}
	keyID, raw, err := update.DecodeSignature(sig)
	if err != nil {
		t.Fatal(err)
	}
	if keyID != o.keyID {
		t.Fatalf("sidecar key id=%q", keyID)
	}
	if err := root.Verify(payload, raw, keyID); err != nil {
		t.Fatalf("server rejected the published signature: %v", err)
	}
	if err := root.Verify(append([]byte("x"), payload...), raw, keyID); err == nil {
		t.Fatal("tampered payload accepted")
	}
}

// TestShowPublicKeyRefusesAnUnshippedKey covers the publisher's pre-flight
// answer: signing with a key that no built binary trusts produces a document the
// whole fleet rejects, so -pubkey must say so before a release is published.
func TestShowPublicKeyRefusesAnUnshippedKey(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "release.key")
	if err := os.WriteFile(path, []byte(hex.EncodeToString(priv.Seed())), 0o600); err != nil {
		t.Fatal(err)
	}
	err = showPublicKey(path, "zephyr-update-test")
	if err == nil {
		t.Fatal("a key that is not compiled in was reported as trusted")
	}
	if !strings.Contains(err.Error(), "不在内置信任根内") {
		t.Fatalf("expected the trust-root refusal, got %v", err)
	}
	// The same command must not invent an answer for a key it cannot read.
	if err := showPublicKey(filepath.Join(t.TempDir(), "missing"), "zephyr-update-test"); err == nil {
		t.Fatal("missing key file reported as success")
	}
}

func TestLoadPrivateKeyRejectsBadMaterial(t *testing.T) {
	dir := t.TempDir()
	for _, body := range []string{"", "zz", hex.EncodeToString(make([]byte, 16))} {
		path := filepath.Join(dir, "k")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadPrivateKey(path); err == nil {
			t.Errorf("accepted private key %q", body)
		}
	}
	if _, err := loadPrivateKey(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing key file reported as success")
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "good")
	if err := os.WriteFile(path, []byte(hex.EncodeToString(seed)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPrivateKey(path); err != nil {
		t.Fatalf("valid seed refused: %v", err)
	}
}

func TestWriteChannelAndIndex(t *testing.T) {
	dir := writeRelease(t, map[string]string{
		"Zephyr-HiFi-Kit-server-1.11.0.tar.gz":            "srv",
		"Zephyr-HiFi-Kit-terminal-1.11.0-linux-amd64.deb": "deb",
	})
	o := testOptions(dir)
	o.out = filepath.Join(t.TempDir(), "update", "v1")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := discover(o)
	if err != nil {
		t.Fatal(err)
	}
	o.keyID = "zephyr-update-test"
	m := build(o, entries, nil, o.now)
	payload, sig, err := render(m, priv, o.keyID)
	if err != nil {
		t.Fatal(err)
	}
	if err := write(o, payload, sig); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"stable.json", "stable.json.sig", "index.json"} {
		if fi, err := os.Stat(filepath.Join(o.out, name)); err != nil || fi.Size() == 0 {
			t.Fatalf("%s not written: %v", name, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(o.out, "stable.json"))
	if err != nil {
		t.Fatal(err)
	}
	var back update.Manifest
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if err := back.Validate(); err != nil {
		t.Fatal(err)
	}
	// The sidecar must survive a round trip through the server's decoder.
	signed, err := os.ReadFile(filepath.Join(o.out, "stable.json.sig"))
	if err != nil {
		t.Fatal(err)
	}
	keyID, s, err := update.DecodeSignature(signed)
	if err != nil {
		t.Fatal(err)
	}
	root, err := update.NewTrustRoot(map[string]string{o.keyID: update.PublicKeyBase64(pub)})
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Verify(raw, s, keyID); err != nil {
		t.Fatalf("written document does not verify: %v", err)
	}
	idx, err := buildIndex(o.out, o.pagesBase, o.now)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Channels) != 1 || idx.Channels[0].Channel != "stable" || idx.Channels[0].Recommended != "1.11.0" {
		t.Fatalf("index=%+v", idx.Channels)
	}
	if idx.Channels[0].URL != "https://zephyr.hk/update/v1/stable.json" {
		t.Fatalf("index url=%s", idx.Channels[0].URL)
	}
}

func TestReadExistingRefusesCorruptHistory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "stable.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readExisting(dir, "stable"); err == nil {
		t.Fatal("corrupt published manifest accepted silently")
	}
	if m, err := readExisting(dir, "beta"); err != nil || m != nil {
		t.Fatalf("missing channel: %v %+v", err, m)
	}
}

func TestVerifyPublishedOnlyAcceptsTheShippedKey(t *testing.T) {
	dir := writeRelease(t, map[string]string{
		"Zephyr-HiFi-Kit-server-1.11.0.tar.gz":            "srv",
		"Zephyr-HiFi-Kit-terminal-1.11.0-linux-amd64.deb": "deb",
	})
	o := testOptions(dir)
	o.out = filepath.Join(t.TempDir(), "update", "v1")
	entries, err := discover(o)
	if err != nil {
		t.Fatal(err)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	m := build(o, entries, nil, o.now)
	payload, sig, err := render(m, priv, o.keyID)
	if err != nil {
		t.Fatal(err)
	}
	if err := write(o, payload, sig); err != nil {
		t.Fatal(err)
	}
	// The release job signs with the project key; a locally generated one must not
	// pass the gate, which is what stops CI from publishing a document no shipped
	// instance can read.
	err = verifyPublished(o)
	if err == nil {
		t.Fatal("document signed with an unshipped key passed verification")
	}
	if !strings.Contains(err.Error(), "签名") {
		t.Fatalf("expected a signature failure, got %v", err)
	}
	// A missing sidecar is reported rather than treated as unverified-but-usable.
	if err := os.Remove(filepath.Join(o.out, "stable.json.sig")); err != nil {
		t.Fatal(err)
	}
	if err := verifyPublished(o); err == nil {
		t.Fatal("unsigned document accepted")
	}
}

func TestSplitListTrims(t *testing.T) {
	got := splitList(" https://a.example/x ,,https://b.example,")
	if len(got) != 2 || got[0] != "https://a.example/x" || got[1] != "https://b.example" {
		t.Fatalf("got %v", got)
	}
}

func hex64(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

// names lists discovered filenames for a readable failure message.
func names(entries []entryPair) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.art.Name)
	}
	return out
}
