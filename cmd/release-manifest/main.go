// Command release-manifest turns a directory of built release assets into the
// signed channel documents the server polls: <channel>.json plus its .sig
// sidecar, and the index.json that lists the published channels.
//
// It is the publisher's half of the trust chain. The server only ever verifies,
// so this is the one place private material is used, and it is meant to run
// inside the release job (secret HIFIHUB_RELEASE_ED25519_PRIVATE) or on the
// maintainer's machine — never on an instance.
//
//	go run ./cmd/release-manifest -version 1.21.22 -release-dir release -out docs/update/v1 \
//	    -key /secure/path/zephyr-update-2026a.key -min-supported 1.10
//
// Digests and sizes are computed from the files themselves, so a manifest can
// never claim a checksum the published artifact does not have. Re-running the
// tool over an existing output directory increments the sequence, which is what
// makes a replayed old document detectable as a downgrade.
package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"hifihub/server/internal/update"
)

const (
	defaultRepo = "Eyebright/Zephyr-HiFi-Kit"
	defaultKeyID = "zephyr-update-2026a"
	// The website is GitHub Pages over the repository's docs/ tree, so publishing
	// a channel means committing docs/update/v1/ — no separate pages branch and no
	// Pages source change that would take the site down.
	defaultPagesBase = "https://zephyr.hk"
	defaultOut       = "docs/update/v1"
	defaultNative    = "amd64"
)

type options struct {
	version      string
	channel      string
	releaseDir   string
	out          string
	repo         string
	downloadBase string
	mirrors      []string
	pagesBase    string
	keyPath      string
	keyID        string
	native       string
	days         int
	minSupported string
	minFrom      string
	notesURL     string
	androidJSON  string
	androidURL   string
	sequence     int64
	now          time.Time
	stdout       bool
}

func main() {
	var o options
	flag.StringVar(&o.version, "version", "", "server version being published (required)")
	flag.StringVar(&o.channel, "channel", update.ChannelStable, "channel name to write")
	flag.StringVar(&o.releaseDir, "release-dir", "release", "directory holding the built assets")
	flag.StringVar(&o.out, "out", defaultOut, "directory that maps to update/v1/ on the published site")
	flag.StringVar(&o.repo, "repo", defaultRepo, "owner/name of the GitHub project holding the releases")
	flag.StringVar(&o.downloadBase, "download-base", "", "override the release download base URL")
	mirrorList := flag.String("mirror", "", "comma-separated mirror base URLs; each yields <base>/<file>")
	flag.StringVar(&o.pagesBase, "pages-base", defaultPagesBase, "public base of the site hosting the manifests")
	flag.StringVar(&o.keyPath, "key", "", "file holding the hex Ed25519 seed (or set HIFIHUB_RELEASE_ED25519_PRIVATE)")
	flag.StringVar(&o.keyID, "key-id", defaultKeyID, "key id recorded in the manifest and sidecar")
	flag.StringVar(&o.native, "native", defaultNative, "arch assumed for an asset filename without one")
	flag.IntVar(&o.days, "days", 45, "how long the document stays valid")
	flag.StringVar(&o.minSupported, "min-supported", "", "oldest server version still offered updates")
	flag.StringVar(&o.minFrom, "min-from", "", "oldest version allowed to upgrade straight to this one")
	flag.StringVar(&o.notesURL, "notes-url", "", "release notes URL")
	flag.StringVar(&o.androidJSON, "android", "", "optional release/android-endpoint-update.json to fold into terminals")
	flag.StringVar(&o.androidURL, "android-url", "", "optional APK download URL (defaults to the release asset)")
	flag.Int64Var(&o.sequence, "sequence", 0, "explicit sequence; must exceed the published one")
	stdout := flag.Bool("stdout", false, "print the documents instead of writing them")
	verify := flag.Bool("verify", false, "check the published documents against the compiled-in trust root and exit")
	pubkey := flag.String("pubkey", "", "print the public key for this key file and exit")
	flag.Parse()

	o.mirrors = splitList(*mirrorList)
	o.stdout = *stdout
	o.now = time.Now()
	if *pubkey != "" {
		if err := showPublicKey(*pubkey, o.keyID); err != nil {
			fmt.Fprintln(os.Stderr, "release-manifest:", err)
			os.Exit(1)
		}
		return
	}
	if *verify {
		if err := verifyPublished(o); err != nil {
			fmt.Fprintln(os.Stderr, "release-manifest:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "release-manifest:", err)
		os.Exit(1)
	}
}

// verifyPublished is the release gate. It re-reads what the job is about to push
// and checks it the way an instance will, using only the compiled-in trust root —
// no private key, no operator key file. Signing with a key nobody shipped, or
// publishing a document whose validity window has already closed, then fails the
// pipeline here instead of showing up later as a fleet that quietly refuses the
// update.
func verifyPublished(o options) error {
	if o.now.IsZero() {
		o.now = time.Now()
	}
	root, err := update.EmbeddedTrustRoot()
	if err != nil {
		return err
	}
	doc := filepath.Join(o.out, o.channel+".json")
	raw, err := os.ReadFile(doc)
	if err != nil {
		return fmt.Errorf("读取清单失败：%w", err)
	}
	body, err := os.ReadFile(doc + ".sig")
	if err != nil {
		return fmt.Errorf("读取签名失败：%w", err)
	}
	keyID, sig, err := update.DecodeSignature(body)
	if err != nil {
		return err
	}
	if err := root.Verify(raw, sig, keyID); err != nil {
		return fmt.Errorf("验签未通过：%w", err)
	}
	var m update.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("清单解析失败：%w", err)
	}
	if m.KeyID != keyID {
		return fmt.Errorf("清单声明的 key_id %q 与 sidecar 的 %q 不符", m.KeyID, keyID)
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if m.Expired(o.now.Unix()) {
		return fmt.Errorf("清单已过期（not_after %s）", time.Unix(m.NotAfter, 0).UTC().Format(time.RFC3339))
	}
	fmt.Printf("验签通过：%s channel=%s sequence=%d recommended=%s terminals=%d 有效期至 %s\n",
		doc, m.Channel, m.Sequence, m.Server.Recommended, len(m.Terminals),
		time.Unix(m.NotAfter, 0).UTC().Format(time.RFC3339))
	return nil
}

func run(o options) error {
	if strings.TrimSpace(o.version) == "" {
		return fmt.Errorf("必须给出 -version")
	}
	if !update.ValidVersion(o.version) {
		return fmt.Errorf("版本号 %q 非法", o.version)
	}
	if o.downloadBase == "" {
		o.downloadBase = fmt.Sprintf("https://github.com/%s/releases/download/v%s", o.repo, o.version)
	}
	if o.pagesBase == "" {
		o.pagesBase = strings.TrimSuffix(update.OfficialManifestBase, "update/v1/")
	}
	priv, err := loadPrivateKey(o.keyPath)
	if err != nil {
		return err
	}
	entries, err := discover(o)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return fmt.Errorf("%s 里没有找到 %s 的可用制品", o.releaseDir, o.version)
	}
	prev, err := readExisting(o.out, o.channel)
	if err != nil {
		return err
	}
	if prev != nil && o.sequence > 0 && o.sequence <= prev.Sequence {
		return fmt.Errorf("显式 sequence %d 不高于已发布的 %d，拒绝回退防回滚计数器", o.sequence, prev.Sequence)
	}
	m := build(o, entries, prev, o.now)
	if err := m.Validate(); err != nil {
		return fmt.Errorf("清单校验未通过：%w", err)
	}
	payload, sig, err := render(m, priv, o.keyID)
	if err != nil {
		return err
	}
	if o.stdout {
		fmt.Printf("%s--- %s.sig ---\n%s\n", payload, o.channel, sig)
		return nil
	}
	if err := write(o, payload, sig); err != nil {
		return err
	}
	summary := make([]string, 0, len(entries))
	for _, e := range entries {
		summary = append(summary, fmt.Sprintf("%s (%s/%s/%s)", e.art.Name, e.art.OS, e.art.Arch, e.art.Format))
	}
	fmt.Printf("已写出 %s/%s.json + .sig：channel=%s sequence=%d 制品 %d 个\n",
		o.out, o.channel, m.Channel, m.Sequence, len(entries))
	fmt.Println("  " + strings.Join(summary, "\n  "))
	fmt.Printf("签名公钥（须与 internal/update/trust.go 内置值一致）：%s %s\n",
		o.keyID, update.PublicKeyBase64(priv.Public().(ed25519.PublicKey)))
	return nil
}

// entryPair is one discovered asset with its digest, size and download
// addresses, before it is placed under a server release or a terminal entry.
// Terminal rows that carry their own version and signing data — the Android APK —
// arrive fully formed in term.
type entryPair struct {
	art    update.ManifestArtifact
	term   *update.TerminalRelease
	kind   string // "server" or "terminal"
	flavor string
}

func discover(o options) ([]entryPair, error) {
	entries, err := scanRelease(o)
	if err != nil {
		return nil, err
	}
	if o.androidJSON != "" {
		e, err := androidEntry(o)
		if err != nil {
			return nil, err
		}
		if e != nil {
			entries = append(entries, *e)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i].art, entries[j].art
		if a.OS != b.OS {
			return a.OS < b.OS
		}
		if a.Arch != b.Arch {
			return a.Arch < b.Arch
		}
		return a.Name < b.Name
	})
	return entries, nil
}

// render produces the exact bytes that get published and the signature over
// them. Both come from one function because the server verifies the file as
// stored: if the writer ever added or dropped a trailing newline after signing,
// every instance would reject the document, so the newline belongs to the
// signed payload, not to the writer.
func render(m *update.Manifest, priv ed25519.PrivateKey, keyID string) (payload, sig []byte, err error) {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	payload = withNewline(raw)
	sig, err = update.SignManifest(payload, priv, keyID)
	if err != nil {
		return nil, nil, err
	}
	return payload, withNewline(sig), nil
}

func withNewline(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == '\n' {
		return b
	}
	return append(b, '\n')
}

func write(o options, payload, sig []byte) error {
	if err := os.MkdirAll(o.out, 0o755); err != nil {
		return err
	}
	base := filepath.Join(o.out, o.channel+".json")
	if err := os.WriteFile(base, payload, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(base+".sig", sig, 0o644); err != nil {
		return err
	}
	idx, err := buildIndex(o.out, o.pagesBase, o.now)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(o.out, "index.json"), withNewline(raw), 0o644)
}

// readExisting loads the currently published channel document, if any. It is the
// history the new document extends: previous server versions and terminal
// entries stay listed so an instance can still pin an older release, and the
// sequence is the counter to increment. A corrupt file is not silently ignored —
// overwriting it would rewind the anti-rollback counter.
func readExisting(dir, channel string) (*update.Manifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, channel+".json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m update.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("现有 %s/%s.json 无法解析，先人工处理再发布：%w", dir, channel, err)
	}
	return &m, nil
}

func build(o options, entries []entryPair, prev *update.Manifest, now time.Time) *update.Manifest {
	m := &update.Manifest{
		Schema:      update.ManifestSchema,
		Channel:     o.channel,
		GeneratedAt: now.Unix(),
		NotAfter:    now.Add(time.Duration(o.days) * 24 * time.Hour).Unix(),
		KeyID:       o.keyID,
	}
	if prev != nil {
		m.Server = prev.Server
		m.Terminals = append([]update.TerminalRelease(nil), prev.Terminals...)
	}

	rel := update.ServerRelease{Version: o.version, MinFrom: o.minFrom, NotesURL: o.notesURL}
	var terms []update.TerminalRelease
	for _, e := range entries {
		if e.kind == "server" {
			rel.Artifacts = append(rel.Artifacts, e.art)
			continue
		}
		if e.term != nil {
			terms = append(terms, *e.term)
			continue
		}
		terms = append(terms, update.TerminalRelease{
			Platform: e.art.OS, Arch: e.art.Arch, Flavor: firstNonEmpty(e.flavor, update.FlavorManagement),
			Format: e.art.Format, Version: o.version, MinServer: terminalMin(o), MaxServer: o.version,
			Name: e.art.Name, URL: e.art.URL, Mirrors: e.art.Mirrors,
			Size: e.art.Size, SHA256: e.art.SHA256,
		})
	}

	// A re-publish of the same version replaces its own entries instead of
	// duplicating them; older versions are kept untouched.
	m.Server.Versions = append(dropServer(prev, o.version), rel)
	m.Terminals = append(dropTerminal(prev, terms), terms...)
	sort.SliceStable(m.Server.Versions, func(i, j int) bool {
		return update.Compare(m.Server.Versions[i].Version, m.Server.Versions[j].Version) > 0
	})
	sort.SliceStable(m.Terminals, func(i, j int) bool {
		a, b := m.Terminals[i], m.Terminals[j]
		if a.Platform != b.Platform {
			return a.Platform < b.Platform
		}
		return update.Compare(a.Version, b.Version) > 0
	})
	m.Server.Recommended = o.version
	if o.minSupported != "" {
		m.Server.MinSupported = o.minSupported
	}
	if m.Server.MinSupported == "" {
		m.Server.MinSupported = o.version
	}
	if n := nextSequence(o, prev, now); n > 0 {
		m.Sequence = n
	}
	m.Services = services(o, m)
	return m
}

func services(o options, m *update.Manifest) []update.ServiceLink {
	out := []update.ServiceLink{
		{Name: "downloads", Role: "releases", URL: fmt.Sprintf("https://github.com/%s/releases", o.repo)},
	}
	// The self-describing manifest link is only published when the pages base is
	// known; Validate rejects a schemeless URL, so a bare tool run must not invent one.
	if o.pagesBase != "" {
		out = append([]update.ServiceLink{{
			Name: "channel", Role: "manifest",
			URL: strings.TrimRight(o.pagesBase, "/") + "/update/v1/" + m.Channel + ".json",
		}}, out...)
	}
	for i, base := range o.mirrors {
		out = append(out, update.ServiceLink{Name: fmt.Sprintf("mirror-%d", i+1), Role: "mirror", URL: base})
	}
	if o.notesURL != "" {
		out = append(out, update.ServiceLink{Role: "docs", URL: o.notesURL})
	}
	return out
}

func terminalMin(o options) string {
	if o.minSupported != "" {
		return o.minSupported
	}
	return o.version
}

// nextSequence keeps the anti-rollback counter moving forward even when the
// publisher forgets to pass -sequence: an explicit value wins, otherwise the
// published one is incremented, and a brand-new channel starts at the timestamp
// so two channels can never collide on a small integer.
func nextSequence(o options, prev *update.Manifest, now time.Time) int64 {
	if o.sequence > 0 {
		return o.sequence
	}
	if prev != nil {
		return prev.Sequence + 1
	}
	return now.Unix()
}

func dropServer(prev *update.Manifest, version string) []update.ServerRelease {
	if prev == nil {
		return nil
	}
	var out []update.ServerRelease
	for _, r := range prev.Server.Versions {
		if r.Version != version {
			out = append(out, r)
		}
	}
	return out
}

// dropTerminal removes the rows this publish supersedes, matched by capability
// rather than by version alone: re-publishing a channel twice must not leave two
// linux/amd64/deb rows for the same version, while an unrelated older agent
// version — or an Android row keyed by the APK's own version — stays listed so
// terminals pinned to it can still be verified.
func dropTerminal(prev *update.Manifest, fresh []update.TerminalRelease) []update.TerminalRelease {
	if prev == nil {
		return nil
	}
	drop := make(map[string]bool, len(fresh))
	for _, t := range fresh {
		drop[terminalKey(t)] = true
	}
	var out []update.TerminalRelease
	for _, t := range prev.Terminals {
		if !drop[terminalKey(t)] {
			out = append(out, t)
		}
	}
	return out
}

func terminalKey(t update.TerminalRelease) string {
	return strings.ToLower(strings.TrimSpace(t.Platform)) + "/" +
		strings.ToLower(strings.TrimSpace(t.Arch)) + "/" +
		strings.ToLower(strings.TrimSpace(t.Flavor)) + "/" +
		strings.ToLower(strings.TrimSpace(t.Format)) + "@" + t.Version
}

// showPublicKey prints only the public half of a key file. The release job and
// any maintainer can then answer the question that otherwise costs a wasted
// publication — "is this the key the shipped binaries trust?" — without ever
// echoing private material into a log.
func showPublicKey(path, keyID string) error {
	priv, err := loadPrivateKey(path)
	if err != nil {
		return err
	}
	pub := priv.Public().(ed25519.PublicKey)
	root, err := update.EmbeddedTrustRoot()
	if err != nil {
		return err
	}
	if root.Has(pub) {
		fmt.Printf("%s %s：内置信任根已包含该公钥，签出的清单可被默认安装验签通过\n",
			keyID, update.PublicKeyBase64(pub))
		return nil
	}
	return fmt.Errorf("公钥 %s %s 不在内置信任根内：签出的清单会被所有默认实例拒绝，先把公钥加进 internal/update/trust.go",
		keyID, update.PublicKeyBase64(pub))
}

func loadPrivateKey(path string) (ed25519.PrivateKey, error) {
	if path == "" {
		path = os.Getenv("HIFIHUB_RELEASE_ED25519_PRIVATE_FILE")
	}
	raw := ""
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("读取签名私钥失败：%w", err)
		}
		raw = string(b)
	} else {
		raw = os.Getenv("HIFIHUB_RELEASE_ED25519_PRIVATE")
	}
	seed, err := hex.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("私钥须为 release-keygen 输出的 64 位十六进制种子")
	}
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("私钥种子长度 %d，应为 %d", len(seed), ed25519.SeedSize)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(strings.TrimRight(p, "/")); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
