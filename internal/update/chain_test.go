package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/bom"
	"hifihub/server/internal/catalog"
	"hifihub/server/internal/commands"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/license"
	"hifihub/server/internal/node"
	"hifihub/server/internal/signature"
	"hifihub/server/internal/store"
	"hifihub/server/internal/task"
)

// chainVerifier stands in for the gpg-backed verifier so the rules about *when* a
// signature is required can be tested without a keyring (and on hosts with no gpg
// at all, which is where this suite has to pass).
type chainVerifier struct {
	mode string
	err  error
	seen []string
}

func (v *chainVerifier) Mode() string { return v.mode }

func (v *chainVerifier) Verify(artifactPath, sigPath string) error {
	v.seen = append(v.seen, filepath.Base(artifactPath)+" "+filepath.Base(sigPath))
	return v.err
}

// chainSigner produces a recognisable armored block, which is all the cache needs
// to prove it re-signed the manifest it rewrote.
type chainSigner struct {
	armor string
	err   error
}

func (s *chainSigner) Sign(path string) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	return []byte(s.armor + " " + filepath.Base(path) + "\n"), nil
}

func newChainHarness(t *testing.T, feed Feed, opt Options, ver signature.Verifier, sg signature.Signer) *harness {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	nodes := node.New(st, 90*time.Second)
	cat := catalog.New(st)
	lic := license.New(st, ver)
	cmds := commands.New(st)
	tasks := task.New(st, nodes, bom.New(st, cat), cat, false, time.Minute)
	sv := New(st, nodes, cmds, tasks, lic, ver, feed, opt, WithSigner(sg))
	return &harness{sv: sv, st: st, nodes: nodes, cmds: cmds}
}

// chainFeed serves a release whose asset list and manifest are given verbatim, so
// a test decides exactly whether SHA256SUMS.asc exists and what it covers.
type chainFeed struct {
	tag    string
	assets map[string]string
	// sig selects whether the manifest's detached signature is offered.
	sig bool
}

func (f chainFeed) Latest(context.Context) (Release, error) {
	names := make([]string, 0, len(f.assets))
	for n := range f.assets {
		names = append(names, n)
	}
	sort.Strings(names)
	rel := Release{Tag: f.tag}
	for _, n := range names {
		if n == ManifestSigName {
			continue
		}
		rel.Assets = append(rel.Assets, Asset{Name: n, URL: f.url(n), Digest: "sha256:" + sha([]byte(f.assets[n]))})
	}
	// The signature carries no feed digest on purpose: it is the thing that vouches
	// for the others, so a test decides its fate by f.sig alone.
	if f.sig {
		rel.Assets = append(rel.Assets, Asset{Name: ManifestSigName, URL: f.url(ManifestSigName)})
	}
	return rel, nil
}

func (f chainFeed) url(name string) string { return f.base() + "/asset/" + name }

func (f chainFeed) base() string { return "http://127.0.0.1:1" }

// chainServer is the reachable form of chainFeed: the same asset set over HTTP.
func chainServer(t *testing.T, f chainFeed) (Feed, string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/feed", func(w http.ResponseWriter, r *http.Request) {
		list := []map[string]any{}
		for _, a := range f.release(t) {
			list = append(list, map[string]any{
				"name": a.Name, "browser_download_url": "http://" + r.Host + "/asset/" + a.Name,
				"digest": a.Digest,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": f.tag, "assets": list})
	})
	mux.HandleFunc("/asset/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/asset/")
		body, ok := f.assets[name]
		if name == ManifestSigName {
			body = f.manifestSig()
			ok = f.sig
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return NewFeed(srv.URL + "/feed"), srv.URL + "/feed"
}

func (f chainFeed) release(t *testing.T) []Asset {
	t.Helper()
	rel, err := f.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Rewrite the unreachable placeholder URLs against nothing in particular; the
	// server handler ignores them beyond the trailing name.
	return rel.Assets
}

func (f chainFeed) manifestSig() string {
	return "-----BEGIN PGP SIGNATURE-----\nfake\n-----END PGP SIGNATURE-----\n"
}

// manifestFor is the SHA256SUMS body covering the given assets.
func manifestFor(assets map[string]string) string {
	names := make([]string, 0, len(assets))
	for n := range assets {
		names = append(names, n)
	}
	sort.Strings(names)
	var out strings.Builder
	for _, n := range names {
		fmt.Fprintf(&out, "%s  %s\n", sha([]byte(assets[n])), n)
	}
	return out.String()
}

func terminalBundle(t *testing.T, ver, arch string) (string, []byte, string) {
	t.Helper()
	name := fmt.Sprintf("Zephyr-HiFi-Kit-terminal-%s-linux-%s.deb", ver, arch)
	return name, []byte("DEB-" + ver + "-" + arch), sha([]byte("DEB-" + ver + "-" + arch))
}

// The unsigned-manifest refusal is the whole point of enforce mode: without a
// signature over SHA256SUMS, nothing measured against it is the vendor's word.
func TestEnforceRefusesAnUnsignedUpstreamManifest(t *testing.T) {
	ver := &chainVerifier{mode: "enforce"}
	dir := t.TempDir()
	// Only the armhf package is cached, so the arm64 terminal has to take the
	// on-demand download path where the manifest rule applies.
	writeDistSums(t, dir, "0.58", []string{"armhf"})
	tarName, tarBytes, _ := terminalBundle(t, "0.58", "arm64")
	f := chainFeed{tag: "v0.58", assets: map[string]string{
		tarName: string(tarBytes), ManifestName: manifestFor(map[string]string{tarName: string(tarBytes)}),
	}}
	feed, feedURL := chainServer(t, f)
	h := newChainHarness(t, feed, Options{
		Current: "0.58", FeedURL: feedURL, DistDir: dir,
		StageDir: filepath.Join(t.TempDir(), "stage"), FleetEnabled: true,
	}, ver, nil)
	h.insertNode(t, "n1", "arm64", domain.NodeOnline, "0.4.3", true, false, true)

	_, err := h.sv.UpgradeNode(context.Background(), "n1")
	if !errors.Is(err, ErrNodePackageMissing) {
		t.Fatalf("err=%v, want %v", err, ErrNodePackageMissing)
	}
	if !strings.Contains(err.Error(), "enforce") || !strings.Contains(err.Error(), ManifestSigName) {
		t.Fatalf("refusal must name the missing signature and the mode: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, tarName)); len(b) != 0 {
		t.Fatal("an untrusted manifest must not put the package into /dl/")
	}
}

// With a signature the chain completes all the way down: the release manifest is
// accepted, the package lands, and the rewritten cache manifest is re-signed so
// /dl/SHA256SUMS.asc covers the bytes /dl/ now serves.
func TestSignedManifestFillsTheCacheAndResignsIt(t *testing.T) {
	ver := &chainVerifier{mode: "enforce"}
	signer := &chainSigner{armor: "ARMOR"}
	dir := t.TempDir()
	writeDistSums(t, dir, "0.58", []string{"armhf"})
	tarName, tarBytes, wantSHA := terminalBundle(t, "0.58", "arm64")
	assets := map[string]string{
		tarName:         string(tarBytes),
		ManifestName:    manifestFor(map[string]string{tarName: string(tarBytes)}),
		ManifestSigName: "ignored",
	}
	f := chainFeed{tag: "v0.58", assets: assets, sig: true}
	feed, feedURL := chainServer(t, f)
	h := newChainHarness(t, feed, Options{
		Current: "0.58", FeedURL: feedURL, DistDir: dir,
		StageDir: filepath.Join(t.TempDir(), "stage"), FleetEnabled: true,
	}, ver, signer)
	h.insertNode(t, "n1", "arm64", domain.NodeOnline, "0.4.3", true, false, true)

	st, err := h.sv.UpgradeNode(context.Background(), "n1")
	if err != nil {
		t.Fatalf("UpgradeNode: %v (state=%+v)", err, st)
	}
	if st.State != "upgrading" {
		t.Fatalf("state=%+v", st)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ManifestSigName))
	if err != nil {
		t.Fatalf("cache manifest was not signed: %v", err)
	}
	if !strings.Contains(string(raw), ManifestName) {
		t.Fatalf("signature must cover the manifest, got %q", raw)
	}
	if len(ver.seen) == 0 {
		t.Fatal("the release manifest was never verified against the trust root")
	}
	if sums := readDistSums(dir); sums[fmt.Sprintf("hifihub-agent_0.58_arm64.deb")] != wantSHA {
		t.Fatalf("dist sums after ingest: %+v", sums)
	}
}

// A signature that contradicts the trust root is refused whatever the mode: dev
// relaxes the requirement to have one, never the meaning of a failing one.
func TestFailingSignatureRefusesEvenInDevMode(t *testing.T) {
	ver := &chainVerifier{mode: "dev", err: errors.New("bad signature")}
	dir := t.TempDir()
	writeDistSums(t, dir, "0.58", []string{"armhf"})
	tarName, tarBytes, _ := terminalBundle(t, "0.58", "arm64")
	f := chainFeed{tag: "v0.58", sig: true, assets: map[string]string{
		tarName: string(tarBytes), ManifestName: manifestFor(map[string]string{tarName: string(tarBytes)}),
	}}
	feed, feedURL := chainServer(t, f)
	h := newChainHarness(t, feed, Options{
		Current: "0.58", FeedURL: feedURL, DistDir: dir,
		StageDir: filepath.Join(t.TempDir(), "stage"), FleetEnabled: true,
	}, ver, nil)
	h.insertNode(t, "n1", "arm64", domain.NodeOnline, "0.4.3", true, false, true)

	if _, err := h.sv.UpgradeNode(context.Background(), "n1"); err == nil {
		t.Fatal("a manifest whose signature fails verification must not be trusted")
	} else if !strings.Contains(err.Error(), "验签失败") {
		t.Fatalf("err=%v, want a verification failure", err)
	}
}

// Self-update used to trust the bundle's own checksums unconditionally. Under
// enforce the manifest those checksums come from has to be the vendor's.
func TestSelfApplyRefusesUnsignedManifestUnderEnforce(t *testing.T) {
	ver := &chainVerifier{mode: "enforce"}
	arch := "amd64"
	tarBytes, _ := buildBundle(t, "0.50", arch)
	tarName := "Zephyr-HiFi-Kit-server-0.50.tar.gz"
	// This feed publishes the bundle and nothing else: no manifest, no signature.
	mux := http.NewServeMux()
	mux.HandleFunc("/feed", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v0.50",
			"assets": []map[string]any{{
				"name": tarName, "browser_download_url": "http://" + r.Host + "/asset/" + tarName,
				"digest": "sha256:" + sha(tarBytes),
			}},
		})
	})
	mux.HandleFunc("/asset/", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(tarBytes) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	tmp := t.TempDir()
	exe := filepath.Join(tmp, "hifihub-server")
	if err := os.WriteFile(exe, []byte("OLDBINARY"), 0o755); err != nil {
		t.Fatal(err)
	}
	feed := NewFeed(srv.URL + "/feed")
	h := newChainHarness(t, feed, Options{
		Current: "0.3.0", FeedURL: srv.URL + "/feed", SelfEnabled: true, GOARCH: arch,
		DistDir: filepath.Join(tmp, "dist"), StageDir: filepath.Join(tmp, "stage"),
		Executable: exe, Restart: func() error { return nil },
	}, ver, nil)

	if _, err := h.sv.Apply(context.Background()); err == nil {
		t.Fatal("enforce mode must refuse a release with nothing signed")
	}
	if b, _ := os.ReadFile(exe); string(b) != "OLDBINARY" {
		t.Fatal("binary swapped from an unverified manifest")
	}
	if st := h.sv.ServerStatus(); st.State != "failed" || !strings.Contains(st.Detail, ManifestName) {
		t.Fatalf("the failure has to say which link broke: %+v", st)
	}
}

// The signed manifest also pins the bundle itself, so a feed that serves one
// asset and lists another is caught before extraction.
func TestSelfApplyChecksBundleAgainstSignedManifest(t *testing.T) {
	ver := &chainVerifier{mode: "enforce"}
	arch := "amd64"
	tarBytes, _ := buildBundle(t, "0.50", arch)
	tarName := "Zephyr-HiFi-Kit-server-0.50.tar.gz"
	served := "SOMETHING-ELSE"
	mux := http.NewServeMux()
	mux.HandleFunc("/feed", func(w http.ResponseWriter, r *http.Request) {
		assets := map[string]string{tarName: served}
		list := []map[string]any{
			{"name": tarName, "browser_download_url": "http://" + r.Host + "/asset/" + tarName},
			{"name": ManifestName, "browser_download_url": "http://" + r.Host + "/asset/" + ManifestName},
			{"name": ManifestSigName, "browser_download_url": "http://" + r.Host + "/asset/" + ManifestSigName},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v0.50", "assets": list, "sums": manifestFor(assets)})
	})
	mux.HandleFunc("/asset/", func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/asset/") {
		case ManifestName:
			// The manifest vouches for different bytes than the asset route serves.
			_, _ = w.Write([]byte(manifestFor(map[string]string{tarName: string(tarBytes)})))
		case ManifestSigName:
			_, _ = w.Write([]byte("fake sig"))
		default:
			_, _ = w.Write([]byte(served))
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	tmp := t.TempDir()
	exe := filepath.Join(tmp, "hifihub-server")
	if err := os.WriteFile(exe, []byte("OLDBINARY"), 0o755); err != nil {
		t.Fatal(err)
	}
	feed := NewFeed(srv.URL + "/feed")
	h := newChainHarness(t, feed, Options{
		Current: "0.3.0", FeedURL: srv.URL + "/feed", SelfEnabled: true, GOARCH: arch,
		DistDir: filepath.Join(tmp, "dist"), StageDir: filepath.Join(tmp, "stage"),
		Executable: exe, Restart: func() error { return nil },
	}, ver, nil)

	if _, err := h.sv.Apply(context.Background()); err == nil {
		t.Fatal("a bundle that contradicts the signed manifest must be refused")
	} else if !strings.Contains(err.Error(), "校验和") && !strings.Contains(err.Error(), "checksum") && !strings.Contains(err.Error(), "未列出") {
		t.Fatalf("err=%v, want the manifest mismatch", err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "OLDBINARY" {
		t.Fatal("binary swapped despite a manifest mismatch")
	}
}

// An unsigned cache is a state of the chain, not a crash: the stale signature
// beside a rewritten manifest is removed so nobody reads it as a valid one.
func TestSignDistManifestWithoutAKeyDropsTheStaleSignature(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ManifestName), []byte("x  y.deb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	asc := filepath.Join(dir, ManifestSigName)
	if err := os.WriteFile(asc, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newChainHarness(t, stubFeed{}, Options{Current: "0.1.0"}, &chainVerifier{mode: "enforce"}, nil)
	err := h.sv.signDistManifest(dir)
	if err == nil || !strings.Contains(err.Error(), "移除") {
		t.Fatalf("err=%v, want a stated removal of the stale signature", err)
	}
	if _, err := os.Stat(asc); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a signature over bytes it no longer covers must not stay in place")
	}
}

func TestSignDistManifestReportsSigningFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ManifestName), []byte("x  y.deb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newChainHarness(t, stubFeed{}, Options{Current: "0.1.0"}, &chainVerifier{mode: "enforce"},
		&chainSigner{err: errors.New("no keyring")})
	if err := h.sv.signDistManifest(dir); err == nil || !strings.Contains(err.Error(), "no keyring") {
		t.Fatalf("err=%v, want the signer's reason", err)
	}
}

// The card is only useful if each link answers separately: a signed upstream with
// an unsigned cache and a terminal that cannot be served must not read as green.
func TestChainStatusDescribesEachLinkSeparately(t *testing.T) {
	ver := &chainVerifier{mode: "enforce"}
	dir := t.TempDir()
	tarName, tarBytes, _ := terminalBundle(t, "0.58", "arm64")
	f := chainFeed{tag: "v0.58", sig: true, assets: map[string]string{
		tarName: string(tarBytes), ManifestName: manifestFor(map[string]string{tarName: string(tarBytes)}),
	}}
	feed, feedURL := chainServer(t, f)
	h := newChainHarness(t, feed, Options{Current: "0.58", FeedURL: feedURL, DistDir: dir}, ver, &chainSigner{armor: "ARMOR"})
	writeDistSums(t, dir, "0.58", []string{"arm64"})
	h.insertNode(t, "same", "arm64", domain.NodeOnline, "0.58", true, false, false)
	h.insertNode(t, "needs", "arm64", domain.NodeOnline, "0.57", true, false, false)
	h.insertNode(t, "mips", "mips", domain.NodeOnline, "0.57", true, false, false)
	h.insertNode(t, "dark", "arm64", domain.NodeOffline, "0.57", true, false, false)
	h.insertNode(t, "local", "amd64", domain.NodeOnline, "0.58", true, false, false)
	if _, err := h.st.DB.Exec(`UPDATE nodes SET kind='local' WHERE node_id='local'`); err != nil {
		t.Fatal(err)
	}

	if _, err := h.sv.Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}
	rep := h.sv.ChainStatus()
	if rep.Mode != "enforce" || !rep.Strict {
		t.Fatalf("mode=%+v", rep)
	}
	if rep.Upstream.Status != StatusOK || rep.Upstream.ManifestSigned == nil || !*rep.Upstream.ManifestSigned {
		t.Fatalf("upstream=%+v", rep.Upstream)
	}
	if !strings.Contains(rep.Upstream.Detail, "已随发布签名") {
		t.Fatalf("upstream detail=%q", rep.Upstream.Detail)
	}
	// The cache is unsigned here: only the ingest path signs, and nothing has
	// downloaded a package yet.
	if rep.Cache.ManifestSigned || rep.Cache.Verified || rep.Cache.Status != StatusWarn {
		t.Fatalf("cache=%+v", rep.Cache)
	}
	if rep.Cache.Packages != 1 {
		t.Fatalf("cache packages=%d, want the one deb in the manifest", rep.Cache.Packages)
	}
	if rep.Fleet.Total != 4 || rep.Fleet.Converged != 1 || rep.Fleet.Offline != 1 || rep.Fleet.Unavailable != 1 {
		t.Fatalf("fleet=%+v", rep.Fleet)
	}
	if rep.Fleet.Outdated != 1 || rep.Fleet.Unserved != 0 {
		t.Fatalf("fleet=%+v, want one servable terminal waiting", rep.Fleet)
	}

	// The same cache with a signature that fails reads as broken, not merely young.
	if err := h.sv.signDistManifest(dir); err != nil {
		t.Fatalf("sign: %v", err)
	}
	ver.err = errors.New("no public key")
	rep = h.sv.ChainStatus()
	if rep.Cache.Status != StatusErr || !rep.Cache.ManifestSigned || rep.Cache.Verified {
		t.Fatalf("cache=%+v, want a failed verification", rep.Cache)
	}
	if !strings.Contains(rep.Cache.Detail, "验签失败") {
		t.Fatalf("cache detail=%q", rep.Cache.Detail)
	}
}

// Before anything has been read the card must not claim the chain is intact.
func TestChainStatusBeforeTheFirstCheck(t *testing.T) {
	dir := t.TempDir()
	h := newChainHarness(t, stubFeed{}, Options{Current: "0.58", DistDir: dir}, &chainVerifier{mode: "dev"}, nil)
	rep := h.sv.ChainStatus()
	if rep.Upstream.Status != StatusUnknown || rep.Upstream.ManifestSigned != nil {
		t.Fatalf("upstream=%+v", rep.Upstream)
	}
	if rep.Cache.Status != StatusWarn {
		t.Fatalf("an empty cache is not ok: %+v", rep.Cache)
	}
	if rep.Fleet.Status != StatusUnknown {
		t.Fatalf("fleet=%+v", rep.Fleet)
	}
	// dev mode is stated, so the console can explain why nothing is refused.
	if rep.Strict {
		t.Fatal("dev mode must not report the enforce requirement")
	}
}
