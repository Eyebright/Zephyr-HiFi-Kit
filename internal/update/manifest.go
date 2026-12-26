package update

import (
	"fmt"
	"regexp"
	"strings"
)

// ManifestSchema is the document shape this server understands. A feed that
// announces anything else is refused rather than guessed at, so a future
// incompatible revision cannot be half-parsed into a wrong upgrade decision.
const ManifestSchema = "update/v1"

// ChannelStable is the zero-configuration default: an untouched installation
// follows the stable channel of the official signed feed.
const ChannelStable = "stable"

// OfficialManifestBase is where the project publishes its signed channel
// manifests: the update/v1/ directory of the website, which is GitHub Pages
// serving the repository's docs/ tree under its own domain (docs/CNAME). The
// domain is deliberately the product's own rather than *.github.io — the same
// address is already how install.sh reaches operators, and it stays correct if
// the site moves off Pages. Instances on isolated LANs or in regions where
// GitHub is unreliable point HIFIHUB_UPDATE_MANIFEST (or HIFIHUB_UPDATE_FEED at
// a .json URL) at an internal copy of the same tree.
const OfficialManifestBase = "https://zephyr.hk/update/v1/"

// MaxManifestBytes bounds the manifest document. It is generous for a channel
// that lists a few dozen releases and small enough that a hostile or mis-
// configured mirror cannot make the poller buffer an unbounded body.
const MaxManifestBytes = 1 << 20

var channelRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// ManifestArtifact is one downloadable file: a server bundle, a terminal
// package or an APK. SHA256 is mandatory — the manifest is a pin-by-digest
// document, and an entry without one would be an invitation to install whatever
// the URL happens to serve. Size is optional (0 means "not published") and is
// checked during the download when present.
type ManifestArtifact struct {
	Name    string   `json:"name,omitempty"`
	OS      string   `json:"os,omitempty"`
	Arch    string   `json:"arch,omitempty"`
	Format  string   `json:"format,omitempty"`
	URL     string   `json:"url"`
	Mirrors []string `json:"mirrors,omitempty"`
	Size    int64    `json:"size,omitempty"`
	SHA256  string   `json:"sha256"`
}

// ServerRelease is one published server version with the bundles that carry it.
// MinFrom is the oldest server version allowed to upgrade straight to this one:
// a release that needs a migration or a protocol change states it here, which
// is what keeps a very old installation on the manual path instead of letting an
// unattended apply skip a step it cannot recover from.
type ServerRelease struct {
	Version   string             `json:"version"`
	MinFrom   string             `json:"min_from,omitempty"`
	NotesURL  string             `json:"notes_url,omitempty"`
	Artifacts []ManifestArtifact `json:"artifacts"`
}

// ServerChannel is the server half of the feed: what to run, what is still
// supported, and the ordered list of versions available to upgrade between.
type ServerChannel struct {
	Recommended  string          `json:"recommended"`
	MinSupported string          `json:"min_supported,omitempty"`
	Versions     []ServerRelease `json:"versions"`
}

// TerminalRelease is one installable terminal package plus the server window it
// is compatible with. The compatibility range is the reason the manifest exists
// for terminals: a terminal must converge to the newest agent its server can
// drive, not blindly to whatever version the server itself runs.
//
// Android entries keep the field names the endpoint android-endpoint-update.json
// manifest uses, so the same object can be published for the APK endpoint unchanged.
type TerminalRelease struct {
	Platform  string `json:"platform"`
	Arch      string `json:"arch"`
	Flavor    string `json:"flavor,omitempty"`
	Format    string `json:"format,omitempty"`
	Version   string `json:"version"`
	MinServer string `json:"min_server,omitempty"`
	MaxServer string `json:"max_server,omitempty"`

	Name    string   `json:"name,omitempty"`
	URL     string   `json:"url"`
	Mirrors []string `json:"mirrors,omitempty"`
	Size    int64    `json:"size,omitempty"`
	SHA256  string   `json:"sha256"`

	// Android-only, mirroring android-endpoint-update.json.
	VersionCode       int64    `json:"version_code,omitempty"`
	SigningCertSHA256 string   `json:"signing_cert_sha256,omitempty"`
	ABIs              []string `json:"abis,omitempty"`
}

// ServiceLink is a published address with a role, so the console and the
// terminal installers can find mirrors and documentation from the same trusted
// document instead of hardcoding a second set of URLs.
type ServiceLink struct {
	Name string `json:"name,omitempty"`
	Role string `json:"role"`
	URL  string `json:"url"`
}

// Manifest is a signed channel document. Sequence is the anti-rollback counter:
// the publisher increments it on every rewrite, and a manifest that carries a
// lower sequence than the last accepted one is treated as a downgrade attempt.
type Manifest struct {
	Schema      string            `json:"schema"`
	Channel     string            `json:"channel"`
	Sequence    int64             `json:"sequence"`
	GeneratedAt int64             `json:"generated_at"`
	NotAfter    int64             `json:"not_after"`
	KeyID       string            `json:"key_id"`
	Server      ServerChannel     `json:"server"`
	Terminals   []TerminalRelease `json:"terminals,omitempty"`
	Services    []ServiceLink     `json:"services,omitempty"`
}

// Expired reports whether the document outlived its own validity window. A
// manifest is re-signed on publication, so one that stops being refreshed has
// silently gone stale; refusing to act on a stale document is what turns a
// forgotten pipeline into an alert instead of an endless downgrade freeze.
func (m *Manifest) Expired(now int64) bool {
	return m != nil && m.NotAfter > 0 && now > m.NotAfter
}

// Service returns the first link with the given role, or false.
func (m *Manifest) Service(role string) (ServiceLink, bool) {
	for _, s := range m.Services {
		if s.Role == role {
			return s, true
		}
	}
	return ServiceLink{}, false
}

// ServerRelease returns the named server version, or false.
func (m *Manifest) ServerRelease(version string) (ServerRelease, bool) {
	for _, r := range m.Server.Versions {
		if r.Version == version {
			return r, true
		}
	}
	return ServerRelease{}, false
}

// ServerBundle picks the artifact that upgrades this host. The name is filled in
// with the published release filename when the manifest omits it, because the
// apply pipeline looks assets up by name and the historical name is also what a
// manual GitHub Releases download uses.
func (m *Manifest) ServerBundle(version, goos, goarch string) (ManifestArtifact, bool) {
	rel, ok := m.ServerRelease(version)
	if !ok {
		return ManifestArtifact{}, false
	}
	want := fmt.Sprintf("%s/%s/%s", normalizeOS(goos), normalizeArch(goarch), FormatTarGz)
	var fallback *ManifestArtifact
	for i := range rel.Artifacts {
		a := rel.Artifacts[i]
		key := fmt.Sprintf("%s/%s/%s", normalizeOS(a.OS), normalizeArch(a.Arch), a.Format)
		if key == want {
			out := a
			if out.Name == "" {
				out.Name = serverBundleName(version)
			}
			return out, true
		}
		if fallback == nil && normalizeOS(a.OS) == normalizeOS(goos) && a.Format == FormatTarGz {
			fallback = &rel.Artifacts[i]
		}
	}
	if fallback != nil {
		out := *fallback
		if out.Name == "" {
			out.Name = serverBundleName(version)
		}
		return out, true
	}
	return ManifestArtifact{}, false
}

func normalizeOS(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "linux"
	}
	return s
}

func normalizeArch(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "armv7hf", "armv7", "arm":
		return "armhf"
	case "x86_64":
		return "amd64"
	case "aarch64":
		return "arm64"
	}
	return s
}

// terminalPlatform maps a node's reported architecture onto the manifest's
// platform vocabulary. Only Android is special: every other arch is a Linux
// agent, which is what the published terminal packages cover.
func terminalPlatform(arch string) string {
	if strings.EqualFold(strings.TrimSpace(arch), "android") {
		return "android"
	}
	return "linux"
}

// TerminalFor picks the agent package for one terminal capability set under the
// compatibility matrix: entries must match platform, arch and — when the entry
// declares them — flavor and format, and their [min_server, max_server] window
// must contain the version this server runs. The newest such version wins, so a
// terminal never waits for the server to move first and never receives an agent
// its server cannot drive.
func (m *Manifest) TerminalFor(platform, arch, flavor, format, serverVersion string) (TerminalRelease, bool) {
	platform = strings.ToLower(strings.TrimSpace(platform))
	arch = normalizeArch(arch)
	flavor = strings.ToLower(strings.TrimSpace(flavor))
	format = strings.ToLower(strings.TrimSpace(format))
	var best *TerminalRelease
	for i := range m.Terminals {
		t := m.Terminals[i]
		if strings.ToLower(strings.TrimSpace(t.Platform)) != platform {
			continue
		}
		// An empty requested arch asks only "what is publishable for this platform",
		// which is how the Android channel is read: one APK carries several ABIs, so
		// the channel lookup cannot name one.
		if a := normalizeArch(t.Arch); a != "" && arch != "" && a != arch {
			continue
		}
		if f := strings.ToLower(strings.TrimSpace(t.Flavor)); f != "" && flavor != "" && f != flavor {
			continue
		}
		if f := strings.ToLower(strings.TrimSpace(t.Format)); f != "" && format != "" && f != format {
			continue
		}
		if t.MinServer != "" && serverVersion != "" && Compare(serverVersion, t.MinServer) < 0 {
			continue
		}
		if t.MaxServer != "" && serverVersion != "" && Compare(serverVersion, t.MaxServer) > 0 {
			continue
		}
		if !ValidVersion(t.Version) {
			continue
		}
		if best == nil || Compare(t.Version, best.Version) > 0 {
			best = &m.Terminals[i]
		}
	}
	if best == nil {
		return TerminalRelease{}, false
	}
	return *best, true
}

var hexRE = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

func validSHA256(s string) bool { return hexRE.MatchString(strings.TrimSpace(s)) }

func validArtifact(prefix string, url, sha string, size int64) error {
	if strings.TrimSpace(url) == "" {
		return fmt.Errorf("%s 缺少 url", prefix)
	}
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return fmt.Errorf("%s url 协议非法: %s", prefix, url)
	}
	if !validSHA256(sha) {
		return fmt.Errorf("%s 缺少合法 sha256", prefix)
	}
	if size < 0 {
		return fmt.Errorf("%s size 为负", prefix)
	}
	return nil
}

// Validate checks the structural contract the consumers rely on. It runs before
// any version decision, so a malformed document is reported as a bad feed
// instead of being read as "no update available".
func (m *Manifest) Validate() error {
	if m.Schema != ManifestSchema {
		return fmt.Errorf("清单 schema %q 不受支持", m.Schema)
	}
	if !channelRE.MatchString(m.Channel) {
		return fmt.Errorf("清单 channel %q 非法", m.Channel)
	}
	if m.Sequence <= 0 {
		return fmt.Errorf("清单 sequence 必须为正整数")
	}
	if m.GeneratedAt <= 0 {
		return fmt.Errorf("清单缺少 generated_at")
	}
	if m.NotAfter <= 0 {
		return fmt.Errorf("清单缺少 not_after")
	}
	if m.NotAfter <= m.GeneratedAt {
		return fmt.Errorf("清单 not_after 早于 generated_at")
	}
	if !ValidVersion(m.Server.Recommended) {
		return fmt.Errorf("清单 server.recommended %q 非法", m.Server.Recommended)
	}
	if m.Server.MinSupported != "" && !ValidVersion(m.Server.MinSupported) {
		return fmt.Errorf("清单 server.min_supported %q 非法", m.Server.MinSupported)
	}
	if _, ok := m.ServerRelease(m.Server.Recommended); !ok {
		return fmt.Errorf("清单 server.versions 未包含 recommended %s", m.Server.Recommended)
	}
	seen := map[string]bool{}
	for _, v := range m.Server.Versions {
		if !ValidVersion(v.Version) {
			return fmt.Errorf("清单 server 版本 %q 非法", v.Version)
		}
		if seen[v.Version] {
			return fmt.Errorf("清单 server 版本 %s 重复", v.Version)
		}
		seen[v.Version] = true
		if v.MinFrom != "" && !ValidVersion(v.MinFrom) {
			return fmt.Errorf("清单 %s 的 min_from %q 非法", v.Version, v.MinFrom)
		}
		if len(v.Artifacts) == 0 {
			return fmt.Errorf("清单 server %s 没有制品", v.Version)
		}
		for _, a := range v.Artifacts {
			if err := validArtifact("清单 server "+v.Version+" 制品", a.URL, a.SHA256, a.Size); err != nil {
				return err
			}
		}
	}
	if m.Server.MinSupported != "" && Compare(m.Server.MinSupported, m.Server.Recommended) > 0 {
		return fmt.Errorf("清单 min_supported 高于 recommended")
	}
	for i, t := range m.Terminals {
		at := fmt.Sprintf("清单 terminals[%d]", i)
		if !channelRE.MatchString(strings.ToLower(strings.TrimSpace(t.Platform))) {
			return fmt.Errorf("%s platform %q 非法", at, t.Platform)
		}
		if strings.TrimSpace(t.Arch) == "" {
			return fmt.Errorf("%s 缺少 arch", at)
		}
		if !ValidVersion(t.Version) {
			return fmt.Errorf("%s 版本 %q 非法", at, t.Version)
		}
		if err := validArtifact(at, t.URL, t.SHA256, t.Size); err != nil {
			return err
		}
		if t.MinServer != "" && !ValidVersion(t.MinServer) {
			return fmt.Errorf("%s min_server %q 非法", at, t.MinServer)
		}
		if t.MaxServer != "" && !ValidVersion(t.MaxServer) {
			return fmt.Errorf("%s max_server %q 非法", at, t.MaxServer)
		}
		if t.MinServer != "" && t.MaxServer != "" && Compare(t.MinServer, t.MaxServer) > 0 {
			return fmt.Errorf("%s 的兼容区间反向", at)
		}
		if t.Platform == "android" && t.SigningCertSHA256 != "" && !validSHA256(t.SigningCertSHA256) {
			return fmt.Errorf("%s signing_cert_sha256 非法", at)
		}
	}
	for _, s := range m.Services {
		if strings.TrimSpace(s.Role) == "" {
			return fmt.Errorf("清单 services 条目缺少 role")
		}
		if !strings.HasPrefix(s.URL, "https://") && !strings.HasPrefix(s.URL, "http://") {
			return fmt.Errorf("清单 services %s 的 url 协议非法", s.Role)
		}
	}
	return nil
}
