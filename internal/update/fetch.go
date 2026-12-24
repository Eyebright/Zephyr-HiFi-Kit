package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// fetchAsset downloads one release asset to dest. Integrity is enforced in three
// steps: the URL is checked against the feed's own origin or the public hosting
// allowlist (so a compromised or hostile feed cannot point the updater at an
// internal host), the bytes are hashed while they stream to disk, and the
// feed-published digest — a GitHub asset digest or a signed-manifest pin — must
// match. Mirrors named by the feed are tried in order, each under the same URL
// policy and the same digest, so a regional copy cannot substitute other bytes.
// Returns the computed sha256 hex.
func fetchAsset(ctx context.Context, feedURL string, a Asset, dest string) (string, error) {
	var errs []string
	for _, raw := range append([]string{a.URL}, a.Mirrors...) {
		got, err := fetchOne(ctx, feedURL, a, raw, dest)
		if err == nil {
			return got, nil
		}
		errs = append(errs, fmt.Sprintf("%s: %v", raw, err))
	}
	if len(errs) == 1 {
		return "", errors.New(errs[0])
	}
	return "", fmt.Errorf("资产 %s 下载失败：%s", a.Name, strings.Join(errs, "；"))
}

func fetchOne(ctx context.Context, feedURL string, a Asset, rawURL, dest string) (string, error) {
	if err := validateAssetURL(feedURL, rawURL); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{
		Timeout: 10 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			return validateAssetURL(feedURL, req.URL.String())
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if a.Size > 0 {
		// A published size turns a truncated transfer into an error before the hash
		// is even consulted, and stops a hostile host from streaming forever.
		if cl := resp.ContentLength; cl > 0 && cl != a.Size {
			return "", fmt.Errorf("大小不符：声明 %d，实际 %d", a.Size, cl)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", err
	}
	f, err := os.Create(dest)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	var limit int64 = -1
	if a.Size > 0 {
		limit = a.Size
	}
	written, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxReader(limit)))
	if err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if a.Digest != "" {
		want := strings.TrimPrefix(a.Digest, "sha256:")
		if !strings.EqualFold(sum, want) {
			return "", fmt.Errorf("digest 不符：得到 %s 期望 %s", sum, want)
		}
	}
	if a.Size > 0 && written != a.Size {
		return "", fmt.Errorf("大小不符：声明 %d，实际 %d", a.Size, written)
	}
	return sum, nil
}

func maxReader(n int64) int64 {
	if n <= 0 {
		return 1 << 40
	}
	return n
}

// validateAssetURL keeps downloads on the feed's own host, or on one of the
// public artifact hosts a signed manifest or the official GitHub feed can name,
// and blocks cloud metadata endpoints. Loopback/link-local are only reachable
// when the operator deliberately configured a feed there (internal mirror / local
// bring-up). An internal mirror that is not on the allowlist stays strictly
// same-origin, so publishing a manifest never widens what a hostile feed may point
// at.
func validateAssetURL(feedURL, assetURL string) error {
	fu, err := url.Parse(feedURL)
	if err != nil {
		return fmt.Errorf("bad feed url: %w", err)
	}
	au, err := url.Parse(assetURL)
	if err != nil {
		return fmt.Errorf("bad asset url: %w", err)
	}
	if au.Scheme != "https" && au.Scheme != "http" {
		return fmt.Errorf("asset scheme %q not allowed", au.Scheme)
	}
	if au.Scheme != fu.Scheme {
		return fmt.Errorf("asset scheme %q differs from feed scheme %q", au.Scheme, fu.Scheme)
	}
	if !sameAssetOrigin(fu.Hostname(), au.Hostname()) {
		return fmt.Errorf("asset host %q is not the feed host %q", au.Hostname(), fu.Hostname())
	}
	if au.Hostname() == "169.254.169.254" || au.Hostname() == "metadata.google.internal" {
		return fmt.Errorf("asset host %q is a metadata endpoint", au.Hostname())
	}
	if au.Scheme == "https" {
		return nil
	}
	// Plain http is only acceptable against an operator-chosen internal feed;
	// never let it reach loopback/link-local unless the feed itself is there.
	ip := net.ParseIP(au.Hostname())
	if ip != nil && (ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
		fip := net.ParseIP(fu.Hostname())
		if fip == nil || !(fip.IsLoopback() || fip.IsLinkLocalUnicast()) {
			return fmt.Errorf("plain-http asset %q not allowed from remote feed", au.Hostname())
		}
	}
	return nil
}

// sameAssetOrigin reports whether a download address is reachable under the feed.
// Two ways in: the host is the feed's own (an internal mirror stays strictly
// same-origin), or it is one of the public artifact hosts the release pipeline is
// allowed to name. The second half is what lets a signed manifest on GitHub Pages
// hand out bytes from GitHub Releases, raw, the CDN behind release assets, or a
// project mirror — without letting it name an arbitrary host.
func sameAssetOrigin(feedHost, assetHost string) bool {
	fh, ah := strings.ToLower(feedHost), strings.ToLower(assetHost)
	if fh == ah {
		return true
	}
	return publicAssetHost(ah)
}

// publicArtifactHosts are the hosts that legitimately serve published release
// bytes for this project. Membership is by exact host or by an allowlisted
// suffix, never by a resolved address, so DNS rebinding against an internal
// service cannot borrow a name here.
var publicArtifactHosts = []string{
	"github.com",
	"api.github.com",
	"codeload.github.com",
	"raw.githubusercontent.com",
	"objects.githubusercontent.com",
	"release-assets.githubusercontent.com",
}

// publicArtifactSuffixes are host suffixes whose *subdomains* are public artifact
// hosts: GitHub Pages sites live at <owner>.github.io, and *.githubusercontent.com
// is the CDN family the release assets and raw endpoints redirect through.
var publicArtifactSuffixes = []string{
	".github.io",
	".githubusercontent.com",
}

// AddPublicAssetHost extends the allowlist at boot, which is how an operator
// declares their own mainland-reachable mirror (HIFIHUB_ARTIFACT_HOSTS) without a
// rebuilt binary. Only plain hostnames are accepted; a URL, a path, a wildcard or
// a private address range never joins the list.
func AddPublicAssetHost(hosts string) []string {
	var rejected []string
	for _, h := range strings.Split(hosts, ",") {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		if !publicHostSafe(h) {
			rejected = append(rejected, h)
			continue
		}
		publicHostMu.Lock()
		if !containsFold(publicArtifactHosts, publicHosts, h) {
			publicHosts = append(publicHosts, h)
		}
		publicHostMu.Unlock()
	}
	return rejected
}

var (
	publicHostMu sync.Mutex
	publicHosts  []string
)

func publicHostSafe(h string) bool {
	if strings.ContainsAny(h, "/\\@:*? \t") {
		return false
	}
	if h != strings.ToLower(h) {
		h = strings.ToLower(h)
	}
	// Never accept an address literal or a name that could resolve inside the LAN
	// as a "public" host: a mirror is fine, a router is not.
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
	}
	if !domainLabelRE.MatchString(h) {
		return false
	}
	// Refuse the names that could reach a cloud metadata service or an internal
	// DNS suffix even when they look like domains.
	if h == "localhost" || strings.HasSuffix(h, ".localhost") ||
		strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".svc.cluster.local") || h == "metadata.google.internal" {
		return false
	}
	return true
}

var domainLabelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

func containsFold(list []string, extra []string, h string) bool {
	for _, x := range list {
		if strings.EqualFold(x, h) {
			return true
		}
	}
	for _, x := range extra {
		if strings.EqualFold(x, h) {
			return true
		}
	}
	return false
}

func publicAssetHost(h string) bool {
	if !publicHostSafe(h) {
		return false
	}
	publicHostMu.Lock()
	defer publicHostMu.Unlock()
	if containsFold(publicArtifactHosts, publicHosts, h) {
		return true
	}
	for _, s := range publicArtifactSuffixes {
		if strings.HasSuffix(h, s) {
			return true
		}
	}
	return false
}

// extractTarGz unpacks a gzipped tar into dir, rejecting absolute paths and
// any entry escaping dir (zip-slip), and returns the extracted root names.
func extractTarGz(src, dir string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		// Tar names are always slash-separated; check them with path (not
		// filepath) so an absolute "/abs" entry is rejected on every host OS.
		clean := path.Clean(hdr.Name)
		if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("unsafe tar entry %q", hdr.Name)
		}
		target := filepath.Join(dir, filepath.FromSlash(clean))
		if !strings.HasPrefix(target, filepath.Clean(dir)+string(os.PathSeparator)) && target != filepath.Clean(dir) {
			return fmt.Errorf("tar entry escapes dir: %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(hdr.Mode)&0o755)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			out.Close()
		case tar.TypeSymlink:
			return fmt.Errorf("symlink tar entry rejected: %q", hdr.Name)
		}
	}
}

// verifySums checks every file listed in a SHA256SUMS file (sha256sum output
// format, relative paths) against the extracted tree rooted at dir.
func verifySums(dir, sumsPath string) error {
	raw, err := os.ReadFile(sumsPath)
	if err != nil {
		return err
	}
	n := 0
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			return fmt.Errorf("malformed SHA256SUMS line %q", line)
		}
		want, rel := parts[0], strings.TrimPrefix(parts[1], "*")
		rel = path.Clean(rel)
		if path.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
			return fmt.Errorf("unsafe SHA256SUMS path %q", rel)
		}
		target := filepath.Join(dir, filepath.FromSlash(rel))
		if !strings.HasPrefix(target, filepath.Clean(dir)+string(os.PathSeparator)) {
			return fmt.Errorf("SHA256SUMS path escapes dir: %q", rel)
		}
		got, err := fileSHA256(target)
		if err != nil {
			return err
		}
		if !strings.EqualFold(got, want) {
			return fmt.Errorf("SHA256SUMS mismatch for %s", rel)
		}
		n++
	}
	if n == 0 {
		return fmt.Errorf("SHA256SUMS is empty")
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
