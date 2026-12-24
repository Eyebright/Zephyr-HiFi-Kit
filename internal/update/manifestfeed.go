package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Errors the poller distinguishes. A transport failure may be answered by the
// legacy GitHub Releases feed; a trust failure never may, because falling back to
// an unsigned source is exactly the downgrade a signed feed exists to prevent.
var (
	ErrManifestSignature = errors.New("清单验签失败")
	ErrManifestRollback  = errors.New("清单序列回退")
	ErrManifestExpired   = errors.New("清单已过期")
	ErrManifestShape     = errors.New("清单内容非法")
)

// Trust outcomes surfaced to the console.
const (
	TrustNone     = "none"     // never reached the source
	TrustVerified = "verified" // fresh bytes, signature checked
	TrustCached   = "cached"   // the source said "unchanged"; the last verified document answers
	TrustFallback = "fallback" // legacy release feed answered instead
	TrustInvalid  = "invalid"  // signature/sequence/expiry rejected — needs an operator
)

// Source names carried on Release so the apply path can tell which chain pinned
// its bytes.
const (
	SourceManifest = "manifest"
	SourceGitHub   = "github"
)

// ManifestStatus is the update-source view: which document is being read, whether
// it verified, and when it last did. The console renders it directly, so an
// operator on an isolated LAN sees their own mirror URL rather than a mystery.
type ManifestStatus struct {
	Kind        string   `json:"kind"` // manifest|github
	Channel     string   `json:"channel,omitempty"`
	URL         string   `json:"url,omitempty"`
	Version     string   `json:"version,omitempty"`
	Sequence    int64    `json:"sequence,omitempty"`
	Trust       string   `json:"trust"`
	KeyIDs      []string `json:"key_ids,omitempty"`
	CheckedAt   int64    `json:"checked_at,omitempty"`
	VerifiedAt  int64    `json:"verified_at,omitempty"`
	ExpiresAt   int64    `json:"expires_at,omitempty"`
	Terminals   int      `json:"terminals,omitempty"`
	NextRetryAt int64    `json:"next_retry_at,omitempty"`
	Error       string   `json:"error,omitempty"`
}

// ManifestConfig wires the signed feed client. Only URL is required; everything
// else has a production default that tests override.
type ManifestConfig struct {
	// URL is the exact manifest document (…/update/v1/stable.json). A trailing
	// "/" makes it a directory and Channel names the document inside it.
	URL     string
	Channel string
	// CacheDir holds the last verified document. It is re-verified on load, so a
	// writable cache directory cannot inject an upgrade.
	CacheDir string
	// Trust is the accepted key set; nil means the compiled-in root.
	Trust *TrustRoot
	// Fallback answers when the manifest itself is unreachable (404/DNS/timeout):
	// the pre-manifest GitHub Releases feed, which keeps working for servers that
	// predate this code and for a pipeline that has not published a manifest yet.
	Fallback Feed
	// GOOS/GOARCH select this host's bundle out of the artifact table.
	GOOS   string
	GOARCH string
	// MinRetry doubles per consecutive failure up to MaxRetry.
	MinRetry time.Duration
	MaxRetry time.Duration

	Client *http.Client
	Now    func() time.Time
}

// DefaultManifestURL maps a channel onto the official published document.
func DefaultManifestURL(channel string) string {
	if channel == "" {
		channel = ChannelStable
	}
	return OfficialManifestBase + channel + ".json"
}

// manifestCache is the on-disk last-good record. Storing the raw payload and the
// raw sidecar (rather than only a parsed object) is what makes a reload re-verify
// the bytes instead of trusting whatever the file says now.
type manifestCache struct {
	URL       string `json:"url"`
	FetchedAt int64  `json:"fetched_at"`
	ETag      string `json:"etag,omitempty"`
	SigETag   string `json:"sig_etag,omitempty"`
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
	Manifest  Manifest `json:"manifest"`

	compatible bool // verified inside this process: signature, shape, sequence, expiry
}

// feedResult is one poll outcome. Exactly one of cache/rel is meaningful: cache
// for a manifest answer, rel for the legacy fallback answer. info carries a
// non-fatal note — the manifest being unreachable while the fallback answered is
// worth showing even though the update path still works.
type feedResult struct {
	cache        *manifestCache
	rel          Release
	fromCache    bool // the source said "not modified"
	trustFailure bool // must not be papered over by an unsigned fallback
	info         string
	err          error
}

type manifestFeed struct {
	cfg    ManifestConfig
	trust  *TrustRoot
	path   string
	client *http.Client
	now    func() time.Time

	mu      sync.Mutex
	loaded  bool
	cache   *manifestCache
	status  ManifestStatus
	fails   int
	retryAt time.Time
	// skipUntil backs off the manifest GET alone. A dead mirror must not be
	// knocked on every ten minutes, but it must not stop the legacy feed from
	// answering either, so this is separate from retryAt, which suspends the whole
	// source after a trust rejection.
	skipUntil time.Time
}

// NewManifestFeed builds the signed channel manifest client.
func NewManifestFeed(cfg ManifestConfig) Feed {
	if strings.TrimSpace(cfg.URL) == "" {
		cfg.URL = DefaultManifestURL(cfg.Channel)
	}
	if strings.HasSuffix(cfg.URL, "/") {
		ch := cfg.Channel
		if ch == "" {
			ch = ChannelStable
		}
		cfg.URL += ch + ".json"
	}
	if cfg.Channel == "" {
		cfg.Channel = channelFromURL(cfg.URL)
	}
	if cfg.GOOS == "" {
		cfg.GOOS = "linux"
	}
	if cfg.MinRetry <= 0 {
		cfg.MinRetry = 2 * time.Minute
	}
	if cfg.MaxRetry <= 0 {
		cfg.MaxRetry = 30 * time.Minute
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	trust := cfg.Trust
	if trust == nil {
		t, err := EmbeddedTrustRoot()
		if err != nil {
			t, _ = NewTrustRoot(nil) // no usable root: every verification fails loudly
		}
		trust = t
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	f := &manifestFeed{
		cfg:    cfg,
		trust:  trust,
		now:    now,
		client: client,
		status: ManifestStatus{
			Kind: "manifest", Channel: cfg.Channel, URL: cfg.URL,
			Trust: TrustNone, KeyIDs: trust.IDs(),
		},
	}
	if cfg.CacheDir != "" {
		f.path = filepath.Join(cfg.CacheDir, "channel-manifest.json")
	}
	return f
}

// channelFromURL derives the display channel from …/stable.json when the operator
// configured only a URL.
func channelFromURL(u string) string {
	base := filepath.Base(strings.TrimSuffix(u, ".json"))
	if !channelRE.MatchString(base) {
		return ChannelStable
	}
	return base
}

// Latest answers the server half of the feed: a verified manifest, or the legacy
// release feed when the manifest is simply not reachable.
func (f *manifestFeed) Latest(ctx context.Context) (Release, error) {
	f.ensureLoaded()

	f.mu.Lock()
	if !f.retryAt.IsZero() && f.now().Before(f.retryAt) {
		wait := time.Until(f.retryAt).Round(time.Second)
		f.status.NextRetryAt = f.retryAt.Unix()
		problem := f.status.Error
		f.mu.Unlock()
		if problem == "" {
			problem = "上次同步未成功"
		}
		return Release{}, fmt.Errorf("更新源退避中，%s 后重试：%s", wait, problem)
	}
	f.mu.Unlock()

	res := f.refresh(ctx)

	f.mu.Lock()
	f.status.CheckedAt = f.now().Unix()
	f.status.NextRetryAt = 0
	if res.err != nil {
		f.armBackoffLocked()
		f.status.Error = res.err.Error()
		f.status.NextRetryAt = f.retryAt.Unix()
		if res.trustFailure {
			f.status.Trust = TrustInvalid
		}
		f.mu.Unlock()
		return Release{}, res.err
	}
	f.fails = 0
	f.retryAt = time.Time{}
	if res.cache != nil {
		f.cache = res.cache
		f.applyCacheStatusLocked(res.cache, res.fromCache)
		f.mu.Unlock()
		return releaseFromManifest(res.cache.Manifest, f.cfg), nil
	}
	// The manifest was unreachable and the legacy release feed answered: the update
	// path keeps working exactly as it did before this code existed, while the panel
	// says which chain produced the answer.
	f.status.Kind = "github"
	f.status.Trust = TrustFallback
	f.status.Version = res.rel.Version()
	f.status.Error = res.info
	f.mu.Unlock()
	return res.rel, nil
}

func (f *manifestFeed) armBackoffLocked() {
	f.fails++
	span := f.cfg.MinRetry * time.Duration(1<<(f.fails-1))
	if span > f.cfg.MaxRetry || span <= 0 {
		span = f.cfg.MaxRetry
	}
	f.retryAt = f.now().Add(span)
}

// refresh fetches the document and its sidecar and validates what comes back.
func (f *manifestFeed) refresh(ctx context.Context) feedResult {
	f.mu.Lock()
	prev, manifestURL, etag, skip := f.cache, f.cfg.URL, "", f.skipUntil
	if prev != nil {
		etag = prev.ETag
	}
	f.mu.Unlock()
	if !skip.IsZero() && f.now().Before(skip) {
		return f.fallback(prev, fmt.Errorf("清单源退避中，%s 后重试", time.Until(skip).Round(time.Minute)))
	}

	body, tag, code, err := f.get(ctx, manifestURL, etag)
	if err != nil {
		return f.fallback(prev, err)
	}
	if code == http.StatusNotModified {
		if prev == nil || !prev.compatible {
			return f.fallback(prev, errors.New("更新源说清单未变化，但本进程没有已验签的上次有效清单"))
		}
		if prev.Manifest.Expired(f.now().Unix()) {
			return f.fallback(prev, fmt.Errorf("%w：%s 之后不再有效", ErrManifestExpired, fmtUnix(prev.Manifest.NotAfter)))
		}
		stamped := *prev
		stamped.FetchedAt = f.now().Unix()
		stamped.ETag = tag
		return feedResult{cache: &stamped, fromCache: true}
	}
	if code != http.StatusOK {
		return f.fallback(prev, fmt.Errorf("清单 %s: HTTP %d", manifestURL, code))
	}
	sig, sigTag, sigCode, err := f.get(ctx, manifestURL+".sig", "")
	if err != nil {
		return f.fallback(prev, fmt.Errorf("读取清单签名失败：%w", err))
	}
	if sigCode != http.StatusOK {
		return f.fallback(prev, fmt.Errorf("清单签名 %s.sig: HTTP %d", manifestURL, sigCode))
	}
	c := &manifestCache{URL: manifestURL, FetchedAt: f.now().Unix(), ETag: tag, SigETag: sigTag, Payload: body, Signature: sig}
	if err := f.verifyDocument(c, prev); err != nil {
		return feedResult{trustFailure: true, err: err}
	}
	f.writeCache(c)
	return feedResult{cache: c}
}

// fallback answers a transport failure from the legacy release feed. The verified
// manifest cache is deliberately not promoted to a success here: the caller's
// Check must see the outage, while the panel keeps the last verified document
// visible for the operator to read.
func (f *manifestFeed) fallback(prev *manifestCache, cause error) feedResult {
	if f.cfg.Fallback != nil {
		rel, err := f.cfg.Fallback.Latest(context.Background())
		if err == nil {
			if rel.Source == "" {
				rel.Source = SourceGitHub
			}
			return feedResult{
				rel:  rel,
				info: fmt.Sprintf("签名清单不可达（%s），已回退到 GitHub Releases 发布源", cause),
			}
		}
		cause = fmt.Errorf("%w；回退发布源同样失败：%v", cause, err)
	}
	// Both halves failed, or there is no fallback configured: stop hammering the
	// manifest for a while. This backoff only suppresses the manifest GET, so a
	// mirror that comes back mid-window still cannot delay an answer that the
	// legacy feed can give.
	f.mu.Lock()
	f.skipUntil = f.now().Add(f.cfg.MinRetry)
	f.mu.Unlock()
	return feedResult{err: cause}
}

// releaseFromManifest maps a verified document onto the Release shape the apply
// and distribution paths already speak: the recommended version with every
// published artifact of it as a digest-pinned, mirror-aware asset.
func releaseFromManifest(m Manifest, cfg ManifestConfig) Release {
	rel := Release{Tag: "v" + m.Server.Recommended, Source: SourceManifest}
	sr, ok := m.ServerRelease(m.Server.Recommended)
	if !ok {
		return rel
	}
	ver := m.Server.Recommended
	for _, a := range sr.Artifacts {
		name := a.Name
		if name == "" && normalizeOS(a.OS) == normalizeOS(cfg.GOOS) &&
			normalizeArch(a.Arch) == normalizeArch(cfg.GOARCH) && a.Format == FormatTarGz {
			name = serverBundleName(ver)
		}
		if name == "" {
			continue
		}
		rel.Assets = append(rel.Assets, Asset{
			Name:    name,
			URL:     a.URL,
			Mirrors: append([]string(nil), a.Mirrors...),
			Digest:  "sha256:" + strings.ToLower(strings.TrimSpace(a.SHA256)),
			Size:    a.Size,
		})
	}
	return rel
}

func (f *manifestFeed) applyCacheStatusLocked(c *manifestCache, fromCache bool) {
	m := c.Manifest
	f.status.KeyIDs = f.trust.IDs()
	f.status.Kind = "manifest"
	f.status.Version = m.Server.Recommended
	f.status.Sequence = m.Sequence
	f.status.ExpiresAt = m.NotAfter
	f.status.VerifiedAt = c.FetchedAt
	f.status.Terminals = len(m.Terminals)
	f.status.Error = ""
	f.status.Trust = TrustVerified
	if fromCache {
		f.status.Trust = TrustCached
	}
}

// verifyDocument checks the sidecar over the exact payload bytes, parses and
// validates the document, then applies the anti-rollback and expiry rules. A
// cache reload runs the same function, so a tampered cache file cannot survive it.
func (f *manifestFeed) verifyDocument(c *manifestCache, prev *manifestCache) error {
	keyID, sig, err := DecodeSignature(c.Signature)
	if err != nil {
		return fmt.Errorf("%w：%s", ErrManifestSignature, err)
	}
	if err := f.trust.Verify(c.Payload, sig, keyID); err != nil {
		return fmt.Errorf("%w：%s", ErrManifestSignature, err)
	}
	var m Manifest
	if err := json.Unmarshal(c.Payload, &m); err != nil {
		return fmt.Errorf("%w：JSON 解析失败 (%s)", ErrManifestShape, err)
	}
	if err := m.Validate(); err != nil {
		return fmt.Errorf("%w：%s", ErrManifestShape, err)
	}
	if keyID != "" && m.KeyID != "" && keyID != m.KeyID {
		return fmt.Errorf("%w：签名密钥 %s 与清单声明的 %s 不一致", ErrManifestSignature, keyID, m.KeyID)
	}
	if f.cfg.Channel != "" && m.Channel != f.cfg.Channel {
		return fmt.Errorf("%w：清单声明频道 %q，当前配置为 %q", ErrManifestShape, m.Channel, f.cfg.Channel)
	}
	if prev != nil && prev.compatible && m.Sequence < prev.Manifest.Sequence {
		return fmt.Errorf("%w：%d 低于上次有效的 %d", ErrManifestRollback, m.Sequence, prev.Manifest.Sequence)
	}
	if m.Expired(f.now().Unix()) {
		return fmt.Errorf("%w：清单在 %s 之后不再有效", ErrManifestExpired, fmtUnix(m.NotAfter))
	}
	c.Manifest = m
	c.compatible = true
	return nil
}

func (f *manifestFeed) get(ctx context.Context, raw, etag string) (body []byte, newTag string, code int, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, "", 0, fmt.Errorf("清单地址非法: %w", err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, "", 0, fmt.Errorf("清单协议 %q 不受支持", u.Scheme)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("Accept", "application/json")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return nil, strings.TrimSpace(resp.Header.Get("ETag")), resp.StatusCode, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", resp.StatusCode, fmt.Errorf("清单 %s: HTTP %d", raw, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxManifestBytes+1))
	if err != nil {
		return nil, "", 0, err
	}
	if len(b) > MaxManifestBytes {
		return nil, "", 0, fmt.Errorf("清单 %s 超过 %d 字节上限", raw, MaxManifestBytes)
	}
	return b, strings.TrimSpace(resp.Header.Get("ETag")), resp.StatusCode, nil
}

// ensureLoaded restores the last verified document once per process, re-running
// the full verification so neither a forged cache file nor a rolled-back one can
// become the floor it is supposed to enforce.
func (f *manifestFeed) ensureLoaded() {
	f.mu.Lock()
	if f.loaded {
		f.mu.Unlock()
		return
	}
	f.loaded = true
	path := f.path
	f.mu.Unlock()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var c manifestCache
	if err := json.Unmarshal(raw, &c); err != nil {
		return
	}
	if len(c.Payload) == 0 || len(c.Signature) == 0 {
		return
	}
	if err := f.verifyDocument(&c, nil); err != nil {
		return
	}
	if c.Manifest.Expired(f.now().Unix()) {
		return
	}
	f.mu.Lock()
	f.cache = &c
	f.status.Version = c.Manifest.Server.Recommended
	f.status.Sequence = c.Manifest.Sequence
	f.status.ExpiresAt = c.Manifest.NotAfter
	f.status.VerifiedAt = c.FetchedAt
	f.status.Terminals = len(c.Manifest.Terminals)
	f.status.Trust = TrustCached
	f.mu.Unlock()
}

// writeCache stores the last verified document atomically. A failure is not fatal:
// the in-memory cache still enforces the sequence floor for this process, and the
// next successful poll retries.
func (f *manifestFeed) writeCache(c *manifestCache) {
	if f.path == "" {
		return
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
		return
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, f.path)
}

// Status implements FeedStatus: the console shows the source, the channel, the
// last sync and the verification outcome.
func (f *manifestFeed) Status() ManifestStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.status
	out.KeyIDs = f.trust.IDs()
	if !f.retryAt.IsZero() && f.now().Before(f.retryAt) {
		out.NextRetryAt = f.retryAt.Unix()
	}
	return out
}

// TerminalRelease implements TerminalPlanner: the compatibility matrix answers
// between polls too, from the last verified document.
func (f *manifestFeed) TerminalRelease(platform, arch, flavor, format, serverVersion string) (TerminalRelease, bool) {
	f.mu.Lock()
	c := f.cache
	f.mu.Unlock()
	if c == nil || !c.compatible {
		return TerminalRelease{}, false
	}
	return c.Manifest.TerminalFor(platform, arch, flavor, format, serverVersion)
}

// AndroidRelease reports the channel's published APK, so the fleet panel can say
// what the feed offers even before the file was copied into /dl/.
func (f *manifestFeed) AndroidRelease(serverVersion string) (TerminalRelease, bool) {
	f.mu.Lock()
	c := f.cache
	f.mu.Unlock()
	if c == nil || !c.compatible {
		return TerminalRelease{}, false
	}
	return c.Manifest.TerminalFor("android", "", "", "", serverVersion)
}

// BundleArtifact pins this host's server bundle for the given version.
func (f *manifestFeed) BundleArtifact(version string) (ManifestArtifact, bool) {
	f.mu.Lock()
	c := f.cache
	f.mu.Unlock()
	if c == nil || !c.compatible {
		return ManifestArtifact{}, false
	}
	return c.Manifest.ServerBundle(version, f.cfg.GOOS, f.cfg.GOARCH)
}

// MinUpgradeFrom reports the oldest version that may jump straight to the given
// release. It is the manual-upgrade guard: a publication that needs a schema
// migration or a protocol change says so here, and a server older than that is
// told to upgrade by hand instead of being walked past a step it cannot undo.
func (f *manifestFeed) MinUpgradeFrom(version string) (string, bool) {
	f.mu.Lock()
	c := f.cache
	f.mu.Unlock()
	if c == nil || !c.compatible {
		return "", false
	}
	sr, ok := c.Manifest.ServerRelease(version)
	if !ok {
		return "", false
	}
	return sr.MinFrom, sr.MinFrom != ""
}

func fmtUnix(sec int64) string {
	if sec <= 0 {
		return "未设定"
	}
	return time.Unix(sec, 0).Format("2006-01-02 15:04")
}
