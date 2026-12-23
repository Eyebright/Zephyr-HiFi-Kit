package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/domain"
)

/* ---------- fixtures ---------- */

// testKey builds a throwaway release key pair. Nothing here touches the
// compiled-in root, so a leaked or rotated publication key cannot make these
// tests depend on it.
func testKey(t *testing.T, id string) (ed25519.PrivateKey, *TrustRoot) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root, err := NewTrustRoot(map[string]string{id: base64.StdEncoding.EncodeToString(pub)})
	if err != nil {
		t.Fatal(err)
	}
	return priv, root
}

func hex64(c byte) string { return strings.Repeat(string([]byte{c}), 64) }

// signedManifest renders a document and its sidecar as published bytes.
func signedManifest(t *testing.T, m Manifest, priv ed25519.PrivateKey, id string) ([]byte, []byte) {
	t.Helper()
	payload, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := SignManifest(payload, priv, id)
	if err != nil {
		t.Fatal(err)
	}
	return payload, sig
}

// manifestChannel is the httptest stand-in for the GitHub Pages tree: one
// document plus one sidecar, with ETag/If-None-Match support and request
// counters, because "the poller stopped knocking" is part of the contract.
type manifestChannel struct {
	mu        sync.Mutex
	payload   []byte
	sig       []byte
	code      int
	sigCode   int
	etags     map[string]string
	manifest  int
	downloads int
	sigs      int
	lastNM    string
}

func (c *manifestChannel) handler(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, ".sig") {
		c.sigs++
		c.lastNM = r.Header.Get("If-None-Match")
		if c.sigCode != 0 && c.sigCode != http.StatusOK {
			http.Error(w, "gone", c.sigCode)
			return
		}
		if et := c.etags[".sig"]; et != "" && r.Header.Get("If-None-Match") == et {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `W/"sig-2"`)
		w.Write(c.sig)
		return
	}
	c.manifest++
	c.lastNM = r.Header.Get("If-None-Match")
	if c.code != 0 && c.code != http.StatusOK {
		http.Error(w, "gone", c.code)
		return
	}
	if et := c.etags[".json"]; et != "" && r.Header.Get("If-None-Match") == et {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("ETag", `W/"json-2"`)
	c.downloads++
	w.Write(c.payload)
}

func (c *manifestChannel) counts() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.manifest, c.sigs
}

// served counts full document transfers, which is what a conditional request is
// supposed to eliminate; the GET itself still happens every poll.
func (c *manifestChannel) served() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.downloads
}

/* ---------- schema ---------- */

func TestManifestValidateAcceptsPublishedShape(t *testing.T) {
	m := publishedManifest(time.Now().Unix())
	if err := m.Validate(); err != nil {
		t.Fatalf("published shape rejected: %v", err)
	}
	// json.Unmarshal tolerates fields a newer publisher added, which is what keeps
	// an old server reading a new channel.
	var decoded Manifest
	payload, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	future := map[string]any{}
	if err := json.Unmarshal(payload, &future); err != nil {
		t.Fatal(err)
	}
	future["signature_algorithm"] = "ed25519-v2"
	future["extra_section"] = map[string]any{"x": 1}
	raw, err := json.Marshal(future)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := decoded.Validate(); err != nil {
		t.Fatalf("forward-compatible document rejected: %v", err)
	}
}

func TestManifestValidateRejectsBrokenShapes(t *testing.T) {
	now := time.Now().Unix()
	cases := []struct {
		name string
		mut  func(*Manifest)
		want string
	}{
		{"schema", func(m *Manifest) { m.Schema = "update/v2" }, "schema"},
		{"channel", func(m *Manifest) { m.Channel = "Stable " }, "channel"},
		{"sequence", func(m *Manifest) { m.Sequence = 0 }, "sequence"},
		{"generated", func(m *Manifest) { m.GeneratedAt = 0 }, "generated_at"},
		{"not_after", func(m *Manifest) { m.NotAfter = 0 }, "not_after"},
		{"window", func(m *Manifest) { m.NotAfter = m.GeneratedAt - 1 }, "not_after"},
		{"recommended", func(m *Manifest) { m.Server.Recommended = "9.9.9" }, "versions"},
		{"dup version", func(m *Manifest) { m.Server.Versions = append(m.Server.Versions, m.Server.Versions[0]) }, "重复"},
		{"no artifact", func(m *Manifest) { m.Server.Versions[0].Artifacts = nil }, "没有制品"},
		{"missing digest", func(m *Manifest) { m.Server.Versions[0].Artifacts[0].SHA256 = "" }, "sha256"},
		{"bad url", func(m *Manifest) { m.Server.Versions[0].Artifacts[0].URL = "ftp://mirror/x" }, "协议"},
		{"min_from", func(m *Manifest) { m.Server.Versions[0].MinFrom = "v1" }, "min_from"},
		{"min_supported", func(m *Manifest) { m.Server.MinSupported = "9.9.9" }, "min_supported"},
		{"terminal arch", func(m *Manifest) { m.Terminals[0].Arch = "" }, "arch"},
		{"terminal window", func(m *Manifest) {
			m.Terminals[0].MinServer = "2.0.0"
			m.Terminals[0].MaxServer = "1.0.0"
		}, "兼容区间"},
		{"android cert", func(m *Manifest) { m.Terminals[2].SigningCertSHA256 = "zz" }, "signing_cert_sha256"},
		{"service role", func(m *Manifest) { m.Services[0].Role = "" }, "role"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := publishedManifest(now)
			tc.mut(&m)
			err := m.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestManifestServerBundleSelection(t *testing.T) {
	m := publishedManifest(time.Now().Unix())
	// Exact os/arch hit, with the historical filename filled in when the publisher
	// left "name" out.
	a, ok := m.ServerBundle("1.11.0", "linux", "amd64")
	if !ok || a.Name != serverBundleName("1.11.0") || a.SHA256 != hex64('b') || len(a.Mirrors) != 1 {
		t.Fatalf("bundle=%+v ok=%v", a, ok)
	}
	if b, ok := m.ServerBundle("1.11.0", "linux", "aarch64"); !ok || b.Arch != "arm64" {
		t.Fatalf("arch alias resolution failed: %+v ok=%v", b, ok)
	}
	// Same os, different arch: an x86-only publication still serves an arm host no
	// better than nothing, so the fallback is deliberately same-os only.
	solo := publishedManifest(time.Now().Unix())
	solo.Server.Versions[1].Artifacts = []ManifestArtifact{
		{OS: "linux", Arch: "armhf", Format: FormatTarGz, URL: "https://m/arm.tgz", SHA256: hex64('a')},
	}
	if c, ok := solo.ServerBundle("1.11.0", "linux", "amd64"); !ok || c.Arch != "armhf" {
		t.Fatalf("same-os fallback failed: %+v ok=%v", c, ok)
	}
	if _, ok := m.ServerBundle("1.11.0", "darwin", "amd64"); ok {
		t.Fatal("must not offer a linux bundle to darwin")
	}
	if _, ok := m.ServerBundle("1.12.0", "linux", "amd64"); ok {
		t.Fatal("unpublished version must not resolve")
	}
}

func TestManifestTerminalMatrixChoosesByServerWindow(t *testing.T) {
	m := publishedManifest(time.Now().Unix())
	// A 1.11.0 server is inside the newest entry's window, so the terminal converges
	// to the agent the matrix allows rather than to the server's own version.
	if tr, ok := m.TerminalFor("linux", "amd64", "", FormatDeb, "1.11.0"); !ok || tr.Version != "1.11.0" {
		t.Fatalf("newest window: %+v ok=%v", tr, ok)
	}
	// Below the window the older publication is the only compatible agent.
	if tr, ok := m.TerminalFor("linux", "amd64", "", FormatDeb, "1.9.5"); !ok || tr.Version != "1.10.0" {
		t.Fatalf("old-server window: %+v ok=%v", tr, ok)
	}
	// Above every window nothing is publishable: the caller must keep the terminal on
	// its current agent instead of guessing.
	if tr, ok := m.TerminalFor("linux", "amd64", "", FormatDeb, "2.0.0"); ok {
		t.Fatalf("expected no compatible agent, got %+v", tr)
	}
	if _, ok := m.TerminalFor("linux", "x86_64", "", FormatDeb, "1.11.0"); !ok {
		t.Fatal("arch alias x86_64 must match the amd64 entry")
	}
	if _, ok := m.TerminalFor("linux", "arm64", "", FormatDeb, "1.11.0"); ok {
		t.Fatal("no arm64 agent is published")
	}
	if _, ok := m.TerminalFor("linux", "amd64", "", "rpm", "1.11.0"); ok {
		t.Fatal("format must be honoured")
	}
	// An entry that declares no flavor matches any terminal; one that declares it
	// only matches that flavor.
	withFlavor := publishedManifest(time.Now().Unix())
	withFlavor.Terminals = append(withFlavor.Terminals, TerminalRelease{
		Platform: "linux", Arch: "amd64", Format: FormatDeb, Flavor: "lite",
		Version: "1.11.1", MinServer: "1.11.0", URL: "https://m/lite.deb", SHA256: hex64('9'),
	})
	if tr, ok := withFlavor.TerminalFor("linux", "amd64", "full", FormatDeb, "1.11.0"); !ok || tr.Version != "1.11.0" {
		t.Fatalf("flavor mismatch leaked: %+v ok=%v", tr, ok)
	}
	if tr, ok := withFlavor.TerminalFor("linux", "amd64", "lite", FormatDeb, "1.11.0"); !ok || tr.Version != "1.11.1" {
		t.Fatalf("flavor-specific entry missed: %+v ok=%v", tr, ok)
	}
	// Android entries keep the app-store fields the APK endpoint already reads.
	if tr, ok := m.TerminalFor("android", "arm64", "", "", "1.11.0"); !ok || tr.VersionCode != 11100 || !validSHA256(tr.SigningCertSHA256) {
		t.Fatalf("android entry: %+v ok=%v", tr, ok)
	}
	if _, ok := m.Service("manifest"); !ok {
		t.Fatal("service links missing")
	}
}

/* ---------- trust ---------- */

func TestTrustRootVerifiesOnlyItsOwnKeys(t *testing.T) {
	priv, root := testKey(t, "test-2026a")
	other, _ := testKey(t, "other-2026b")
	payload := []byte(`{"schema":"update/v1"}`)
	sig, err := SignManifest(payload, priv, "test-2026a")
	if err != nil {
		t.Fatal(err)
	}
	id, raw, err := DecodeSignature(sig)
	if err != nil || id != "test-2026a" {
		t.Fatalf("decode id=%q err=%v", id, err)
	}
	if err := root.Verify(payload, raw, id); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	// Tampering anywhere in the payload invalidates the detached signature.
	if err := root.Verify(append([]byte{}, append(payload, ' ')...), raw, id); err == nil {
		t.Fatal("tampered payload accepted")
	}
	// A key the server does not know cannot vouch for a publication, even with a
	// structurally perfect sidecar.
	id2, raw2, err := DecodeSignature(mustSign(t, payload, other, "other-2026b"))
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Verify(payload, raw2, id2); err == nil || !strings.Contains(err.Error(), "不在信任根内") {
		t.Fatalf("unknown key accepted: %v", err)
	}
	// A bare signature carries no key id, so it only resolves when exactly one key
	// is trusted; a rotating root with two keys needs the id.
	if err := root.Verify(payload, raw, ""); err != nil {
		t.Fatalf("single-key root should resolve an unnamed signature: %v", err)
	}
	both, err := NewTrustRoot(map[string]string{
		"test-2026a":  base64.StdEncoding.EncodeToString(pubOf(priv)),
		"other-2026b": base64.StdEncoding.EncodeToString(pubOf(other)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := both.Verify(payload, raw, ""); err == nil {
		t.Fatal("multi-key root must require key_id")
	}
	empty, err := NewTrustRoot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !empty.Empty() {
		t.Fatal("empty root misreported")
	}
	if err := empty.Verify(payload, raw, id); err == nil {
		t.Fatal("a root with no keys must verify nothing")
	}
}

// TestTrustRootHasAnswersBeforeSigning is the publisher-side gate: Has lets the
// release tool say, before a channel is signed, whether the key it was handed is
// one any shipped instance trusts. The compiled-in production key must report
// true here, otherwise the gate would reject its own releases.
func TestTrustRootHasAnswersBeforeSigning(t *testing.T) {
	priv, root := testKey(t, "test-2026a")
	other, _ := testKey(t, "other-2026b")
	if !root.Has(pubOf(priv)) {
		t.Fatal("the root's own public key was not recognised")
	}
	if root.Has(pubOf(other)) {
		t.Fatal("an untrusted key reported as trusted")
	}
	if root.Has(nil) || root.Has(ed25519.PublicKey(make([]byte, 8))) {
		t.Fatal("malformed key accepted by Has")
	}
	var nilRoot *TrustRoot
	if nilRoot.Has(pubOf(priv)) {
		t.Fatal("a nil root trusts nothing")
	}
	embedded, err := EmbeddedTrustRoot()
	if err != nil {
		t.Fatal(err)
	}
	if embedded.Empty() {
		t.Fatal("the shipped build has no release key, so no published channel can verify")
	}
	for _, id := range embedded.IDs() {
		if !strings.HasPrefix(id, "zephyr-update-") {
			t.Errorf("unexpected built-in key id %q", id)
		}
	}
}

func mustSign(t *testing.T, payload []byte, priv ed25519.PrivateKey, id string) []byte {
	t.Helper()
	sig, err := SignManifest(payload, priv, id)
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func pubOf(priv ed25519.PrivateKey) ed25519.PublicKey { return priv.Public().(ed25519.PublicKey) }

func TestDecodeSignatureAcceptsHandSignedForms(t *testing.T) {
	priv, _ := testKey(t, "test-2026a")
	payload := []byte("manifest bytes")
	raw := ed25519.Sign(priv, payload)
	if id, got, err := DecodeSignature([]byte(base64.StdEncoding.EncodeToString(raw))); err != nil || id != "" || !ed25519.Verify(pubOf(priv), payload, got) {
		t.Fatalf("base64 form: id=%q err=%v", id, err)
	}
	if id, got, err := DecodeSignature([]byte(hex.EncodeToString(raw))); err != nil || id != "" || len(got) != ed25519.SignatureSize {
		t.Fatalf("hex form: id=%q err=%v", id, err)
	}
	if _, _, err := DecodeSignature([]byte("not-a-signature")); err == nil {
		t.Fatal("garbage sidecar accepted")
	}
	if _, _, err := DecodeSignature([]byte(`{"schema":"update-sig/v1","sig":"AAAA"}`)); err == nil {
		t.Fatal("sidecar without key_id accepted")
	}
	if _, _, err := DecodeSignature([]byte(`{"schema":"other/v9","key_id":"k","sig":"AAAA"}`)); err == nil {
		t.Fatal("unknown sidecar schema accepted")
	}
}

func TestLoadKeysFileAddsButNeverShadows(t *testing.T) {
	dir := t.TempDir()
	altPriv, _ := testKey(t, "ignored")
	altPub := base64.StdEncoding.EncodeToString(pubOf(altPriv))
	operator := filepath.Join(dir, "keys.json")
	body, err := json.Marshal(map[string]string{
		"operator-2026c": altPub,
		// A file may try to replace the built-in key; it must not be able to.
		"zephyr-update-2026a": altPub,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(operator, body, 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := EmbeddedTrustRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err := root.LoadKeysFile(operator); err != nil {
		t.Fatal(err)
	}
	ids := root.IDs()
	if !strings.Contains(strings.Join(ids, ","), "operator-2026c") {
		t.Fatalf("operator key not merged: %v", ids)
	}
	// The built-in value survives, so a stray file can widen the root but never
	// retire the compiled-in key.
	if got := PublicKeyBase64(root.keys["zephyr-update-2026a"]); got != embeddedReleaseKeys["zephyr-update-2026a"] {
		t.Fatalf("operator file shadowed the embedded key: %s", got)
	}
	lines := filepath.Join(dir, "keys.txt")
	if err := os.WriteFile(lines, []byte("# rotation\n\noperator-2026d "+altPub+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.LoadKeysFile(lines); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(root.IDs(), ","), "operator-2026d") {
		t.Fatal("line-format key file not merged")
	}
	if err := root.LoadKeysFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("unreadable key file reported as success")
	}
	if err := root.LoadKeysFile(""); err != nil {
		t.Fatalf("empty path must be a no-op: %v", err)
	}
}

/* ---------- feed: verified path ---------- */

func TestManifestFeedPollVerifiesAndPinsArtifacts(t *testing.T) {
	priv, root := testKey(t, "test-2026a")
	m := publishedManifest(time.Now().Unix())
	payload, sig := signedManifest(t, m, priv, "test-2026a")
	ch := &manifestChannel{payload: payload, sig: sig}
	srv := httptest.NewServer(http.HandlerFunc(ch.handler))
	defer srv.Close()

	fb := &countingFeed{rel: Release{Tag: "v9.9.9"}}
	f := NewManifestFeed(ManifestConfig{
		URL: srv.URL + "/update/v1/stable.json", CacheDir: t.TempDir(),
		Trust: root, Fallback: fb, GOOS: "linux", GOARCH: "amd64",
		MinRetry: time.Minute, MaxRetry: 5 * time.Minute,
	})
	rel, err := f.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rel.Tag != "v1.11.0" || rel.Source != SourceManifest {
		t.Fatalf("release=%+v", rel)
	}
	bundle, ok := rel.Asset(serverBundleName("1.11.0"))
	if !ok || bundle.Digest != "sha256:"+hex64('b') || len(bundle.Mirrors) != 1 || bundle.Size != 4242 {
		t.Fatalf("bundle asset=%+v ok=%v", bundle, ok)
	}
	if fb.calls != 0 {
		t.Fatalf("legacy feed consulted on a verified answer (%d)", fb.calls)
	}
	st := f.(FeedStatus).Status()
	if st.Trust != TrustVerified || st.Kind != "manifest" || st.Channel != "stable" || st.Sequence != 7 ||
		st.Version != "1.11.0" || st.ExpiresAt != m.NotAfter || st.Terminals != len(m.Terminals) ||
		st.CheckedAt == 0 || st.VerifiedAt == 0 || len(st.KeyIDs) != 1 || st.Error != "" {
		t.Fatalf("status=%+v", st)
	}
	// The planner answers between polls too, from the same verified document.
	pl := f.(TerminalPlanner)
	if tr, ok := pl.TerminalRelease("linux", "amd64", "", FormatDeb, "1.11.0"); !ok || tr.Version != "1.11.0" {
		t.Fatalf("matrix from cache: %+v ok=%v", tr, ok)
	}
	if from, ok := pl.MinUpgradeFrom("1.11.0"); !ok || from != "1.10.0" {
		t.Fatalf("min_from from cache: %q ok=%v", from, ok)
	}
	if art, ok := pl.BundleArtifact("1.11.0"); !ok || art.Arch != "amd64" {
		t.Fatalf("bundle pin from cache: %+v ok=%v", art, ok)
	}
	if an, ok := pl.AndroidRelease("1.11.0"); !ok || an.Version != "1.11.0" {
		t.Fatalf("android channel from cache: %+v ok=%v", an, ok)
	}
}

func TestManifestFeedConditionalRequestReportsCached(t *testing.T) {
	priv, root := testKey(t, "test-2026a")
	payload, sig := signedManifest(t, publishedManifest(time.Now().Unix()), priv, "test-2026a")
	ch := &manifestChannel{payload: payload, sig: sig, etags: map[string]string{".json": `W/"json-2"`, ".sig": `W/"sig-2"`}}
	srv := httptest.NewServer(http.HandlerFunc(ch.handler))
	defer srv.Close()
	f := NewManifestFeed(ManifestConfig{URL: srv.URL + "/update/v1/stable.json", Trust: root, GOOS: "linux", GOARCH: "amd64"})
	if _, err := f.Latest(context.Background()); err != nil {
		t.Fatal(err)
	}
	first, _ := ch.counts()
	rel, err := f.Latest(context.Background())
	if err != nil {
		t.Fatalf("304 must answer successfully: %v", err)
	}
	if rel.Tag != "v1.11.0" {
		t.Fatalf("release after 304 = %+v", rel)
	}
	second, _ := ch.counts()
	if second <= first {
		t.Fatalf("conditional poll stopped asking the source: %d -> %d", first, second)
	}
	if got := ch.served(); got != 1 {
		t.Fatalf("document re-downloaded on an unchanged channel: served=%d", got)
	}
	ch.mu.Lock()
	nmi := ch.lastNM
	ch.mu.Unlock()
	if nmi != `W/"json-2"` {
		t.Fatalf("If-None-Match not sent: %q", nmi)
	}
	if st := f.(FeedStatus).Status(); st.Trust != TrustCached {
		t.Fatalf("trust after 304 = %+v", st)
	}
}

func TestManifestFeedFallsBackToLegacyOnlyOnTransportFailure(t *testing.T) {
	_, root := testKey(t, "test-2026a")
	ch := &manifestChannel{code: http.StatusNotFound}
	srv := httptest.NewServer(http.HandlerFunc(ch.handler))
	defer srv.Close()
	fb := &countingFeed{rel: Release{Tag: "v1.11.0", Assets: []Asset{{Name: serverBundleName("1.11.0"), URL: "https://m/x.tgz"}}}}
	f := NewManifestFeed(ManifestConfig{URL: srv.URL + "/update/v1/stable.json", Trust: root, Fallback: fb, CacheDir: t.TempDir()})
	rel, err := f.Latest(context.Background())
	if err != nil {
		t.Fatalf("a reachable legacy feed is not an outage: %v", err)
	}
	if rel.Source != SourceGitHub || fb.calls != 1 {
		t.Fatalf("rel=%+v fallback calls=%d", rel, fb.calls)
	}
	st := f.(FeedStatus).Status()
	if st.Trust != TrustFallback || st.Kind != "github" || !strings.Contains(st.Error, "回退") {
		t.Fatalf("status=%+v", st)
	}
}

/* ---------- feed: trust failures ---------- */

func TestManifestFeedRejectsBadSignatureWithoutFallback(t *testing.T) {
	_, root := testKey(t, "test-2026a")
	attacker, _ := testKey(t, "rogue-2026x")
	m := publishedManifest(time.Now().Unix())
	payload, _ := signedManifest(t, m, attacker, "rogue-2026x")
	sig := mustSign(t, payload, attacker, "rogue-2026x")
	ch := &manifestChannel{payload: payload, sig: sig}
	srv := httptest.NewServer(http.HandlerFunc(ch.handler))
	defer srv.Close()
	fb := &countingFeed{rel: Release{Tag: "v1.11.0"}}
	f := NewManifestFeed(ManifestConfig{URL: srv.URL + "/update/v1/stable.json", Trust: root, Fallback: fb, CacheDir: t.TempDir()})
	_, err := f.Latest(context.Background())
	if !errors.Is(err, ErrManifestSignature) {
		t.Fatalf("want signature error, got %v", err)
	}
	if fb.calls != 0 {
		t.Fatal("an unsigned legacy answer must not rescue a rejected signature")
	}
	st := f.(FeedStatus).Status()
	if st.Trust != TrustInvalid || st.Version != "" || st.NextRetryAt == 0 {
		t.Fatalf("status=%+v", st)
	}
}

func TestManifestFeedRejectsTamperedPayload(t *testing.T) {
	priv, root := testKey(t, "test-2026a")
	m := publishedManifest(time.Now().Unix())
	payload, sig := signedManifest(t, m, priv, "test-2026a")
	// A mirror that rewrites the recommended version while replaying the old sidecar.
	bad := strings.Replace(string(payload), `"recommended":"1.11.0"`, `"recommended":"1.10.0"`, 1)
	if bad == string(payload) {
		t.Skip("fixture shape changed")
	}
	ch := &manifestChannel{payload: []byte(bad), sig: sig}
	srv := httptest.NewServer(http.HandlerFunc(ch.handler))
	defer srv.Close()
	f := NewManifestFeed(ManifestConfig{URL: srv.URL + "/update/v1/stable.json", Trust: root, CacheDir: t.TempDir()})
	if _, err := f.Latest(context.Background()); !errors.Is(err, ErrManifestSignature) {
		t.Fatalf("want signature error, got %v", err)
	}
}

func TestManifestFeedRejectsSequenceRollback(t *testing.T) {
	priv, root := testKey(t, "test-2026a")
	fresh := publishedManifest(time.Now().Unix())
	payload, sig := signedManifest(t, fresh, priv, "test-2026a")
	ch := &manifestChannel{payload: payload, sig: sig}
	srv := httptest.NewServer(http.HandlerFunc(ch.handler))
	defer srv.Close()
	f := NewManifestFeed(ManifestConfig{URL: srv.URL + "/update/v1/stable.json", CacheDir: t.TempDir(), Trust: root,
		Fallback: &countingFeed{rel: Release{Tag: "v1.11.0"}}})
	if _, err := f.Latest(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A signed-but-older document (an attacker replaying a snapshot of yesterday) is
	// refused, and the instance keeps the newer release it already accepted.
	old := publishedManifest(time.Now().Unix())
	old.Sequence = 6
	old.Server.Recommended = "1.10.0"
	ch.payload, ch.sig = signedManifest(t, old, priv, "test-2026a")
	_, err := f.Latest(context.Background())
	if !errors.Is(err, ErrManifestRollback) {
		t.Fatalf("want rollback error, got %v", err)
	}
	st := f.(FeedStatus).Status()
	if st.Sequence != 7 || st.Version != "1.11.0" || st.Trust != TrustInvalid {
		t.Fatalf("last-good state lost: %+v", st)
	}
	if _, ok := f.(TerminalPlanner).BundleArtifact("1.11.0"); !ok {
		t.Fatal("rejected poll must not drop the usable bundle pin")
	}
}

func TestManifestFeedRejectsExpiredDocument(t *testing.T) {
	priv, root := testKey(t, "test-2026a")
	m := publishedManifest(time.Now().Unix())
	// Structurally sound (generated_at < not_after) but already outside its window,
	// so the rejection is about staleness rather than shape.
	m.GeneratedAt = time.Now().Add(-72 * time.Hour).Unix()
	m.NotAfter = time.Now().Add(-time.Hour).Unix()
	payload, sig := signedManifest(t, m, priv, "test-2026a")
	ch := &manifestChannel{payload: payload, sig: sig}
	srv := httptest.NewServer(http.HandlerFunc(ch.handler))
	defer srv.Close()
	fb := &countingFeed{rel: Release{Tag: "v1.11.0"}}
	f := NewManifestFeed(ManifestConfig{URL: srv.URL + "/update/v1/stable.json", CacheDir: t.TempDir(), Trust: root, Fallback: fb})
	if _, err := f.Latest(context.Background()); !errors.Is(err, ErrManifestExpired) {
		t.Fatalf("want expiry error, got %v", err)
	}
	if fb.calls != 0 {
		t.Fatal("an expired chain must not be rescued by the unsigned feed")
	}
	if st := f.(FeedStatus).Status(); st.Trust != TrustInvalid {
		t.Fatalf("status=%+v", st)
	}
}

func TestManifestFeedRejectsWrongChannel(t *testing.T) {
	priv, root := testKey(t, "test-2026a")
	m := publishedManifest(time.Now().Unix())
	m.Channel = "beta"
	payload, sig := signedManifest(t, m, priv, "test-2026a")
	ch := &manifestChannel{payload: payload, sig: sig}
	srv := httptest.NewServer(http.HandlerFunc(ch.handler))
	defer srv.Close()
	f := NewManifestFeed(ManifestConfig{URL: srv.URL + "/update/v1/stable.json", CacheDir: t.TempDir(), Trust: root})
	if _, err := f.Latest(context.Background()); !errors.Is(err, ErrManifestShape) {
		t.Fatalf("cross-channel document accepted: %v", err)
	}
}

/* ---------- feed: backoff and cache ---------- */

func TestManifestFeedBacksOffWhenBothSourcesFail(t *testing.T) {
	_, root := testKey(t, "test-2026a")
	ch := &manifestChannel{code: http.StatusInternalServerError}
	srv := httptest.NewServer(http.HandlerFunc(ch.handler))
	defer srv.Close()
	f := NewManifestFeed(ManifestConfig{
		URL: srv.URL + "/update/v1/stable.json", CacheDir: t.TempDir(), Trust: root,
		Fallback: &countingFeed{err: errors.New("dial tcp: no route to host")},
		MinRetry: time.Hour, MaxRetry: 30 * time.Hour,
	})
	first, _ := ch.counts()
	if _, err := f.Latest(context.Background()); err == nil {
		t.Fatal("expected a hard failure when nothing answered")
	}
	// The document GET happened once before the skip window opened.
	second, _ := ch.counts()
	if second-first != 1 {
		t.Fatalf("unexpected refetch count %d -> %d", first, second)
	}
	_, err := f.Latest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "退避") {
		t.Fatalf("want backoff message, got %v", err)
	}
	if after, _ := ch.counts(); after != second {
		t.Fatalf("backoff did not suppress the GET: %d -> %d", second, after)
	}
	if st := f.(FeedStatus).Status(); st.NextRetryAt == 0 {
		t.Fatalf("status=%+v", st)
	}
}

func TestManifestFeedTrustFailureSuspendsWholeSource(t *testing.T) {
	priv, root := testKey(t, "test-2026a")
	m := publishedManifest(time.Now().Unix())
	m.Sequence = -1 // rejected by Validate: a shape failure is a trust failure too
	payload, sig := signedManifest(t, m, priv, "test-2026a")
	ch := &manifestChannel{payload: payload, sig: sig}
	srv := httptest.NewServer(http.HandlerFunc(ch.handler))
	defer srv.Close()
	fb := &countingFeed{rel: Release{Tag: "v1.11.0"}}
	f := NewManifestFeed(ManifestConfig{URL: srv.URL + "/update/v1/stable.json", CacheDir: t.TempDir(),
		Trust: root, Fallback: fb, MinRetry: time.Hour})
	if _, err := f.Latest(context.Background()); !errors.Is(err, ErrManifestShape) {
		t.Fatalf("got %v", err)
	}
	if fb.calls != 0 {
		t.Fatal("shape failure must not be papered over")
	}
	if _, err := f.Latest(context.Background()); err == nil || !strings.Contains(err.Error(), "退避") {
		t.Fatalf("want whole-source backoff, got %v", err)
	}
}

func TestManifestFeedCacheSurvivesRestartAndRejectsForgery(t *testing.T) {
	priv, root := testKey(t, "test-2026a")
	m := publishedManifest(time.Now().Unix())
	payload, sig := signedManifest(t, m, priv, "test-2026a")
	ch := &manifestChannel{payload: payload, sig: sig}
	srv := httptest.NewServer(http.HandlerFunc(ch.handler))
	dir := t.TempDir()
	cfg := func(url string) ManifestConfig {
		return ManifestConfig{URL: url, CacheDir: dir, Trust: root, GOOS: "linux", GOARCH: "amd64", MinRetry: time.Hour}
	}
	first := NewManifestFeed(cfg(srv.URL + "/update/v1/stable.json"))
	if _, err := first.Latest(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv.Close()

	// Restart: the source is gone, but the last verified document still answers the
	// planner, and the panel says it came from the re-verified cache.
	path := filepath.Join(dir, "channel-manifest.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("cache not written: %v", err)
	}
	second := NewManifestFeed(cfg("http://127.0.0.1:1/update/v1/stable.json"))
	if _, err := second.Latest(context.Background()); err == nil {
		t.Fatal("dead source with no fallback must still report the outage")
	}
	st := second.(FeedStatus).Status()
	if st.Trust != TrustCached || st.Sequence != 7 {
		t.Fatalf("reloaded status=%+v", st)
	}
	if _, ok := second.(TerminalPlanner).BundleArtifact("1.11.0"); !ok {
		t.Fatal("reloaded cache must keep pinning bundles")
	}

	// Forgery: someone with write access to the data directory rewrites the cached
	// document. It is re-verified on load, so it must not be trusted.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cached manifestCache
	if err := json.Unmarshal(raw, &cached); err != nil {
		t.Fatal(err)
	}
	cached.Payload = []byte(strings.Replace(string(cached.Payload), `"recommended":"1.11.0"`, `"recommended":"6.6.6"`, 1))
	cached.Manifest.Server.Recommended = "6.6.6"
	forge, err := json.Marshal(cached)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, forge, 0o600); err != nil {
		t.Fatal(err)
	}
	third := NewManifestFeed(cfg("http://127.0.0.1:1/update/v1/stable.json"))
	if _, err := third.Latest(context.Background()); err == nil {
		t.Fatal("expected outage")
	}
	if st := third.(FeedStatus).Status(); st.Trust == TrustCached || st.Version == "6.6.6" {
		t.Fatalf("forged cache accepted: %+v", st)
	}
	if _, ok := third.(TerminalPlanner).BundleArtifact("6.6.6"); ok {
		t.Fatal("forged cache must not pin anything")
	}
}

func TestManifestFeedIgnoresExpiredCacheOnLoad(t *testing.T) {
	priv, root := testKey(t, "test-2026a")
	m := publishedManifest(time.Now().Unix())
	// Published days ago and already past its own validity window: a stale cache must
	// not keep driving decisions after a restart.
	m.GeneratedAt = time.Now().Add(-72 * time.Hour).Unix()
	m.NotAfter = time.Now().Add(-time.Hour).Unix()
	m.Sequence = 3
	payload, sig := signedManifest(t, m, priv, "test-2026a")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "channel-manifest.json"),
		mustJSON(t, manifestCache{URL: "u", FetchedAt: time.Now().Unix(), Payload: payload, Signature: sig, Manifest: m}), 0o600); err != nil {
		t.Fatal(err)
	}
	f := NewManifestFeed(ManifestConfig{URL: "http://127.0.0.1:1/stable.json", CacheDir: dir, Trust: root})
	if _, err := f.Latest(context.Background()); err == nil {
		t.Fatal("expected failure from the dead source")
	}
	if st := f.(FeedStatus).Status(); st.Trust == TrustCached {
		t.Fatalf("expired cache promoted: %+v", st)
	}
	if _, ok := f.(TerminalPlanner).BundleArtifact("1.10.0"); ok {
		t.Fatal("expired cache must not drive decisions")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

/* ---------- service integration ---------- */

// planFeed is a manifest-backed feed for the service layer: it carries the trust
// status and the planner surface exactly as manifestFeed does.
type planFeed struct {
	rel      Release
	status   ManifestStatus
	term     map[string]TerminalRelease
	bundle   ManifestArtifact
	minFrom  map[string]string
	android  TerminalRelease
	calls    int
	lastServ string
}

func (f *planFeed) Latest(context.Context) (Release, error) {
	f.calls++
	return f.rel, nil
}
func (f *planFeed) Status() ManifestStatus { return f.status }
func (f *planFeed) TerminalRelease(platform, arch, flavor, format, serverVersion string) (TerminalRelease, bool) {
	f.lastServ = serverVersion
	t, ok := f.term[arch+"/"+format]
	return t, ok
}
func (f *planFeed) AndroidRelease(string) (TerminalRelease, bool) {
	return f.android, f.android.Version != ""
}
func (f *planFeed) BundleArtifact(string) (ManifestArtifact, bool) {
	return f.bundle, f.bundle.URL != ""
}
func (f *planFeed) MinUpgradeFrom(version string) (string, bool) {
	v, ok := f.minFrom[version]
	return v, ok
}

func TestCheckRecordsSourceChannelAndTrust(t *testing.T) {
	fd := &planFeed{
		rel:    Release{Tag: "v1.11.0", Source: SourceManifest},
		status: ManifestStatus{Kind: "manifest", Channel: "beta", URL: "https://m/beta.json", Trust: TrustVerified, Sequence: 7},
	}
	h := newHarness(t, fd, Options{Current: "1.10.0", SelfEnabled: true, Channel: "beta", ManifestURL: "https://m/beta.json"})
	st, err := h.sv.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Channel != "beta" || st.Source != "manifest" || st.Trust != TrustVerified || !st.Available {
		t.Fatalf("state=%+v", st)
	}
	if got := h.sv.ManifestStatus(); got.URL != "https://m/beta.json" {
		t.Fatalf("manifest status=%+v", got)
	}
}

func TestCheckMarksManualUpgradePathForOldServers(t *testing.T) {
	fd := &planFeed{
		rel:     Release{Tag: "v1.11.0", Source: SourceManifest},
		status:  ManifestStatus{Kind: "manifest", Channel: "stable", Trust: TrustVerified},
		minFrom: map[string]string{"1.11.0": "1.10.0"},
		bundle:  ManifestArtifact{OS: "linux", Arch: "amd64", Format: FormatTarGz, URL: "https://m/server-1.11.0.tar.gz", SHA256: hex64('b')},
	}
	h := newHarness(t, fd, Options{Current: "1.9.0", SelfEnabled: true})
	st, err := h.sv.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.ManualFrom != "1.10.0" {
		t.Fatalf("manual floor not recorded: %+v", st)
	}
	if !strings.Contains(st.Detail, "手动升级") {
		t.Fatalf("detail=%q", st.Detail)
	}
	// A clicked apply refuses too, rather than half-upgrading an instance that is
	// missing a migration step it cannot undo.
	if _, err := h.sv.Apply(context.Background()); err == nil || !strings.Contains(err.Error(), "手动升级") {
		t.Fatalf("apply error=%v", err)
	}
}

func TestAutoApplyNeverWalksPastTheManualFloor(t *testing.T) {
	fd := &planFeed{
		rel:     Release{Tag: "v1.11.0", Source: SourceManifest},
		status:  ManifestStatus{Kind: "manifest", Channel: "stable", Trust: TrustVerified},
		minFrom: map[string]string{"1.11.0": "1.10.0"},
		bundle:  ManifestArtifact{OS: "linux", Arch: "amd64", Format: FormatTarGz, URL: "https://m/server-1.11.0.tar.gz", SHA256: hex64('b')},
	}
	h := newHarness(t, fd, Options{Current: "1.9.0", SelfEnabled: true})
	h.sv.SetAutoApply(true)
	h.sv.Tick(context.Background())
	st := h.sv.ServerStatus()
	if st.ManualFrom != "1.10.0" {
		t.Fatalf("state=%+v", st)
	}
	// Unattended polling leaves the instance untouched: no download, no restart.
	if st.State != "idle" || st.LastError != "" || st.StagedAt != 0 {
		t.Fatalf("auto-apply crossed the manual floor: %+v", st)
	}
}

func TestCheckClearsManualPathOnceAboveTheFloor(t *testing.T) {
	fd := &planFeed{
		rel:     Release{Tag: "v1.11.0", Source: SourceManifest},
		status:  ManifestStatus{Kind: "manifest", Channel: "stable", Trust: TrustVerified},
		minFrom: map[string]string{"1.11.0": "1.10.0"},
	}
	h := newHarness(t, fd, Options{Current: "1.10.0", SelfEnabled: true})
	st, err := h.sv.Check(context.Background())
	if err != nil || st.ManualFrom != "" {
		t.Fatalf("state=%+v err=%v", st, err)
	}
}

func TestNodeTargetFollowsMatrixInsteadOfServerVersion(t *testing.T) {
	fd := &planFeed{
		rel:    Release{Tag: "v1.11.0", Source: SourceManifest},
		status: ManifestStatus{Kind: "manifest", Channel: "stable", Trust: TrustVerified},
		term: map[string]TerminalRelease{
			"amd64/" + FormatDeb: {Platform: "linux", Arch: "amd64", Format: FormatDeb, Version: "1.12.0", URL: "https://m/a.deb", SHA256: hex64('d')},
		},
		android: TerminalRelease{Platform: "android", Arch: "arm64", Version: "1.11.0"},
	}
	h := newHarness(t, fd, Options{Current: "1.11.0"})
	if got := h.sv.nodeTarget(domain.Node{Arch: "amd64", UpgradeFormat: FormatDeb}); got != "1.12.0" {
		t.Fatalf("nodeTarget=%q", got)
	}
	if fd.lastServ != "1.11.0" {
		t.Fatalf("matrix must be consulted at the server's own version, got %q", fd.lastServ)
	}
	// No matrix entry: the historical behaviour (terminals follow the server) holds.
	if got := h.sv.nodeTarget(domain.Node{Arch: "armhf", UpgradeFormat: FormatDeb}); got != "1.11.0" {
		t.Fatalf("fallback nodeTarget=%q", got)
	}
	if pin := h.sv.terminalPin("1.12.0", "amd64", "", FormatDeb); pin == nil || pin.Version != "1.12.0" {
		t.Fatalf("terminalPin=%+v", pin)
	}
	if pin := h.sv.terminalPin("1.11.0", "amd64", "", FormatDeb); pin != nil {
		t.Fatalf("pin must not claim a version the matrix does not publish: %+v", pin)
	}
	if an, ok := h.sv.channelAndroid(); !ok || an.Version != "1.11.0" {
		t.Fatalf("channelAndroid=%+v ok=%v", an, ok)
	}
	// Without a planner-capable feed nothing changes for the legacy source.
	legacy := newHarness(t, stubFeed{rel: Release{Tag: "v1.11.0"}}, Options{Current: "1.11.0"})
	if got := legacy.sv.nodeTarget(domain.Node{Arch: "amd64", UpgradeFormat: FormatDeb}); got != "1.11.0" {
		t.Fatalf("legacy nodeTarget=%q", got)
	}
	if st := legacy.sv.ManifestStatus(); st.Kind != SourceGitHub || st.Trust != TrustNone {
		t.Fatalf("legacy manifest status=%+v", st)
	}
}

func TestAssetAnchorPrefersManifestURL(t *testing.T) {
	h := newHarness(t, stubFeed{}, Options{Current: "1.11.0", FeedURL: "https://api.github.com/repos/x/y/releases/latest"})
	if h.sv.assetAnchor() != h.sv.opt.FeedURL {
		t.Fatalf("anchor=%q", h.sv.assetAnchor())
	}
	h2 := newHarness(t, stubFeed{}, Options{Current: "1.11.0", FeedURL: "https://api.github.com/x", ManifestURL: "https://mirror.internal/update/v1/stable.json"})
	if got := h2.sv.assetAnchor(); got != "https://mirror.internal/update/v1/stable.json" {
		t.Fatalf("manifest anchor=%q", got)
	}
}

func TestDefaultManifestURLAndChannelDerivation(t *testing.T) {
	if got := DefaultManifestURL(""); !strings.HasSuffix(got, "stable.json") || !strings.HasPrefix(got, "https://") {
		t.Fatalf("default url=%q", got)
	}
	if got := DefaultManifestURL("beta"); !strings.HasSuffix(got, "beta.json") {
		t.Fatalf("channel url=%q", got)
	}
	// A directory-style mirror keeps the configured channel.
	priv, root := testKey(t, "test-2026a")
	m := publishedManifest(time.Now().Unix())
	payload, sig := signedManifest(t, m, priv, "test-2026a")
	ch := &manifestChannel{payload: payload, sig: sig}
	srv := httptest.NewServer(http.HandlerFunc(ch.handler))
	defer srv.Close()
	f := NewManifestFeed(ManifestConfig{URL: srv.URL + "/update/v1/", Channel: "stable", Trust: root, CacheDir: t.TempDir()})
	if _, err := f.Latest(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := f.(FeedStatus).Status(); st.Channel != "stable" || !strings.HasSuffix(st.URL, "/update/v1/stable.json") {
		t.Fatalf("status=%+v", st)
	}
	// Only a URL: the channel is read back off it, so the panel never lies.
	f2 := NewManifestFeed(ManifestConfig{URL: srv.URL + "/update/v1/canary.json", Trust: root, CacheDir: t.TempDir()})
	if st := f2.(FeedStatus).Status(); st.Channel != "canary" {
		t.Fatalf("derived channel=%+v", st)
	}
}

func TestEmbeddedReleaseKeyIsUsable(t *testing.T) {
	// The compiled-in root must decode: a typo in the table would silently disable
	// every unattended upgrade for every installation built from this tree.
	root, err := EmbeddedTrustRoot()
	if err != nil {
		t.Fatal(err)
	}
	if root.Empty() || len(root.IDs()) == 0 {
		t.Fatal("no embedded release key")
	}
	for _, id := range root.IDs() {
		if len(root.keys[id]) != ed25519.PublicKeySize {
			t.Fatalf("key %s has wrong length", id)
		}
	}
	if _, err := NewTrustRoot(map[string]string{"bad": "not base64!"}); err == nil {
		t.Fatal("invalid public key accepted")
	}
}

/* ---------- fixture ---------- */

// publishedManifest is the shape the release pipeline publishes: two server
// versions, a compatibility-windowed agent set and an Android entry.
func publishedManifest(now int64) Manifest {
	return Manifest{
		Schema:      ManifestSchema,
		Channel:     ChannelStable,
		Sequence:    7,
		GeneratedAt: now,
		NotAfter:    now + 24*3600,
		KeyID:       "test-2026a",
		Server: ServerChannel{
			Recommended:  "1.11.0",
			MinSupported: "1.10.0",
			Versions: []ServerRelease{
				{Version: "1.10.0", Artifacts: []ManifestArtifact{
					{OS: "linux", Arch: "amd64", Format: FormatTarGz, URL: "https://m/Zephyr-HiFi-Kit-server-1.10.0.tar.gz", SHA256: hex64('a')},
				}},
				{Version: "1.11.0", MinFrom: "1.10.0", NotesURL: "https://m/notes/1.11.0", Artifacts: []ManifestArtifact{
					{OS: "linux", Arch: "amd64", Format: FormatTarGz, URL: "https://m/Zephyr-HiFi-Kit-server-1.11.0.tar.gz", Mirrors: []string{"https://cn-mirror.example/Zephyr-HiFi-Kit-server-1.11.0.tar.gz"}, Size: 4242, SHA256: hex64('b')},
					{OS: "linux", Arch: "arm64", Format: FormatTarGz, URL: "https://m/Zephyr-HiFi-Kit-server-1.11.0-arm64.tar.gz", SHA256: hex64('c')},
				}},
			},
		},
		Terminals: []TerminalRelease{
			{Platform: "linux", Arch: "amd64", Format: FormatDeb, Version: "1.11.0", MinServer: "1.10.0", MaxServer: "1.11.0",
				Name: "hifihub-agent_1.11.0_amd64.deb", URL: "https://m/hifihub-agent_1.11.0_amd64.deb", SHA256: hex64('d')},
			{Platform: "linux", Arch: "amd64", Format: FormatDeb, Version: "1.10.0", MinServer: "1.9.0", MaxServer: "1.9.9",
				URL: "https://m/hifihub-agent_1.10.0_amd64.deb", SHA256: hex64('e')},
			{Platform: "android", Arch: "arm64", Version: "1.11.0", MinServer: "1.10.0", VersionCode: 11100,
				SigningCertSHA256: hex64('f'), ABIs: []string{"arm64-v8a"},
				URL: "https://m/hifihub-1.11.0.apk", SHA256: hex64('1')},
		},
		Services: []ServiceLink{
			{Name: "mirror", Role: "manifest", URL: "https://cn-mirror.example/update/v1/stable.json"},
			{Name: "docs", Role: "docs", URL: "https://eyebright.github.io/Zephyr-HiFi-Kit/"},
		},
	}
}

// countingFeed records whether the legacy chain was consulted, which is the
// difference between "graceful degradation" and "signature bypass".
type countingFeed struct {
	rel   Release
	err   error
	calls int
}

func (f *countingFeed) Latest(context.Context) (Release, error) {
	f.calls++
	return f.rel, f.err
}

/* ---------- download: mirrors, declared size, host allowlist ---------- */

func TestFetchAssetUsesMirrorsAndEnforcesDeclaredSize(t *testing.T) {
	payload := []byte("mirror-fallback-bytes")
	mux := http.NewServeMux()
	mux.HandleFunc("/broken/", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "gone", http.StatusGone)
	})
	mux.HandleFunc("/good/", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(payload) })
	mux.HandleFunc("/short/", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(payload[:5]) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	anchor := srv.URL + "/feed.json"
	dest := filepath.Join(t.TempDir(), "bundle.tgz")
	digest := "sha256:" + sha(payload)

	a := Asset{Name: "bundle.tgz", URL: srv.URL + "/broken/bundle.tgz",
		Mirrors: []string{srv.URL + "/good/bundle.tgz"}, Digest: digest, Size: int64(len(payload))}
	if got, err := fetchAsset(context.Background(), anchor, a, dest); err != nil || got != sha(payload) {
		t.Fatalf("mirror fallback failed: %v got=%s", err, got)
	}
	// A declared size is checked, not decorative: a truncated mirror answer is an
	// error even before the digest gets a chance.
	short := Asset{Name: "bundle.tgz", URL: srv.URL + "/short/bundle.tgz", Digest: digest, Size: int64(len(payload))}
	if _, err := fetchAsset(context.Background(), anchor, short, dest); err == nil || !strings.Contains(err.Error(), "大小不符") {
		t.Fatalf("size mismatch accepted: %v", err)
	}
	// When every source fails, the operator sees which ones were tried.
	all := Asset{Name: "bundle.tgz", URL: srv.URL + "/broken/bundle.tgz",
		Mirrors: []string{srv.URL + "/broken/again.tgz"}, Digest: digest}
	if _, err := fetchAsset(context.Background(), anchor, all, dest); err == nil ||
		!strings.Contains(err.Error(), "/broken/bundle.tgz") || !strings.Contains(err.Error(), "/broken/again.tgz") {
		t.Fatalf("per-source errors not reported: %v", err)
	}
}

func TestArtifactHostAllowlistStaysPublic(t *testing.T) {
	feed := "https://eyebright.github.io/Zephyr-HiFi-Kit/update/v1/stable.json"
	// The pipeline hosts manifests on Pages and bytes on the releases CDN, so those
	// names must be reachable from a signed document without any configuration.
	for _, host := range []string{
		"github.com", "api.github.com", "codeload.github.com", "raw.githubusercontent.com",
		"objects.githubusercontent.com", "release-assets.githubusercontent.com",
		"eyebright.github.io", "charts.githubusercontent.com",
	} {
		if !publicAssetHost(host) {
			t.Fatalf("%s must be an allowed artifact host", host)
		}
		if err := validateAssetURL(feed, "https://"+host+"/x/y.tgz"); err != nil {
			t.Fatalf("%s rejected: %v", host, err)
		}
	}
	// Everything that could reach a LAN, a router or a metadata endpoint stays out.
	for _, host := range []string{
		"127.0.0.1", "::1", "10.0.0.5", "192.168.1.1", "169.254.169.254", "172.16.5.9",
		"localhost", "nas.local", "srv.internal", "metadata.google.internal",
		"evil.example", "github.com.evil.example", "*.github.io", "https://raw.githubusercontent.com",
		"raw.githubusercontent.com:443", "raw.githubusercontent.com/../../etc",
	} {
		if publicAssetHost(host) {
			t.Fatalf("%s must not be an allowed artifact host", host)
		}
		if err := validateAssetURL(feed, "http://"+host+"/x"); err == nil {
			t.Fatalf("validateAssetURL accepted %s", host)
		}
	}
	// An operator mirror joins only as a plain public hostname; the rest is rejected
	// and reported rather than silently ignored.
	rejected := AddPublicAssetHost("mirror.example.cn, 127.0.0.1, http://bad.example.cn/, intranet.local")
	if !publicAssetHost("mirror.example.cn") {
		t.Fatal("operator mirror not trusted after being configured")
	}
	joined := strings.Join(rejected, ",")
	for _, want := range []string{"127.0.0.1", "http://bad.example.cn/", "intranet.local"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("rejected list %q missing %s", joined, want)
		}
	}
	if publicAssetHost("http") || publicAssetHost("intranet.local") {
		t.Fatal("an unsafe name entered the allowlist")
	}
}
