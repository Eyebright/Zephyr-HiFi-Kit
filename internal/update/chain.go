package update

// A release reaches a terminal through three places, and an operator has to be
// able to ask which one of them lied: 上游 (the release feed this server reads),
// 内网缓存 (this server's /dl/ directory, which is what the install script and
// the fleet actually download from), and 终端分布 (the terminals that are
// supposed to converge on the server's own version). Each link can be valid while
// the next one is not: a signed upstream release can sit in a cache whose manifest
// was rewritten by hand, and a perfect cache cannot converge a terminal whose
// architecture it has no package for.
//
// The signature rule lives here rather than at each call site so the paths cannot
// drift apart: the release manifest is the thing every other checksum is measured
// against, so under enforce mode an unsigned manifest is not a weaker answer, it
// is no answer. Dev mode keeps its documented relaxation, and a manifest that is
// signed but fails verification is refused in both modes — bytes that contradict
// the imported trust root were never "relaxed" into being acceptable.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"hifihub/server/internal/domain"
)

const (
	// ManifestName is the release-level checksum manifest that covers every
	// published asset by bare filename.
	ManifestName = "SHA256SUMS"
	// ManifestSigName is the armored detached signature published beside it.
	ManifestSigName = "SHA256SUMS.asc"
)

// Stage statuses are the vocabulary the console colours badges with; unknown is
// deliberately separate from warn because "nothing has been read yet" has a
// different fix from "this link is broken".
const (
	StatusOK      = "ok"
	StatusWarn    = "warn"
	StatusErr     = "err"
	StatusUnknown = "unknown"
)

// strictSignatures reports whether unsigned upstream material has to be refused.
// The verifier, not the caller's guess at a config value, decides: it is built
// from HIFIHUB_SIGNATURE_MODE at startup.
func (s *Service) strictSignatures() bool {
	return s.ver != nil && s.ver.Mode() == "enforce"
}

// upstreamManifest downloads the release-level manifest into dest and returns
// whether the release was thereby pinned to the trust root.
//
// required is the difference between the two consumers: a terminal package is
// measured against nothing else, so for that path a feed without any manifest is
// fatal in every mode. Self-update can fall back to the feed-published digest,
// which is what dev mode has always meant.
func (s *Service) upstreamManifest(ctx context.Context, rel Release, dest string, required bool) (bool, error) {
	asset, found := rel.Asset(ManifestName)
	if !found {
		if required {
			return false, fmt.Errorf("更新源缺少 %s，无法校验终端包", ManifestName)
		}
		if s.strictSignatures() {
			return false, fmt.Errorf("更新源缺少 %s：enforce 模式下服务端不按未校验的清单自升级", ManifestName)
		}
		return false, nil
	}
	if _, err := fetchAsset(ctx, s.opt.FeedURL, asset, dest); err != nil {
		return false, err
	}
	sig, signed := rel.Asset(ManifestSigName)
	if !signed {
		if s.strictSignatures() {
			return false, fmt.Errorf("更新源的 %s 没有 %s：enforce 模式下拒绝把未签名的校验清单当作事实来源。请在发布流程对 %s 签名并导入对应信任根，或由管理员确认风险后改用 dev 模式",
				ManifestName, ManifestSigName, ManifestName)
		}
		return true, nil
	}
	sigPath := dest + ".asc"
	if _, err := fetchAsset(ctx, s.opt.FeedURL, sig, sigPath); err != nil {
		return false, err
	}
	if s.ver == nil {
		return false, fmt.Errorf("更新源提供了 %s 签名，但本实例未配置验签器，无法确认它属于哪个信任根", ManifestSigName)
	}
	if err := s.ver.Verify(dest, sigPath); err != nil {
		return false, fmt.Errorf("更新源校验清单验签失败：%w", err)
	}
	return true, nil
}

// signDistManifest signs the distribution manifest the cache just served so the
// copy on disk still covers the bytes it lists.
//
// A signature that no longer matches is worse than none: it reads as tampering.
// So when signing is unavailable or fails, the stale .asc is removed instead of
// left beside the rewritten manifest, and the caller reports that as the state of
// the cache rather than as a succeeded step.
func (s *Service) signDistManifest(dir string) error {
	path := filepath.Join(dir, ManifestName)
	asc := path + ".asc"
	if s.signer == nil {
		return removeStaleSignature(asc, "本实例未配置签发密钥")
	}
	armor, err := s.signer.Sign(path)
	if err != nil {
		return removeStaleSignature(asc, fmt.Sprintf("签名失败（%v）", err))
	}
	tmp := asc + ".tmp"
	if err := os.WriteFile(tmp, armor, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, asc)
}

func removeStaleSignature(asc, why string) error {
	if err := os.Remove(asc); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s，且过期的 %s 无法删除：%w", why, ManifestSigName, err)
	}
	return fmt.Errorf("%s，已移除过期的 %s", why, ManifestSigName)
}

// ChainStage is the part every link of the chain has in common.
type ChainStage struct {
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// UpstreamStage is what the release feed currently says about itself.
type UpstreamStage struct {
	ChainStage
	FeedURL   string `json:"feed_url"`
	CheckedAt int64  `json:"checked_at"`
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	Available bool   `json:"available"`
	// ManifestSigned is nil until the feed has actually been read: "not looked"
	// and "looked, unsigned" need different buttons.
	ManifestSigned *bool `json:"manifest_signed"`
}

// CacheStage is this server's /dl/ directory: what terminals are handed.
type CacheStage struct {
	ChainStage
	Version        string `json:"version"`
	Packages       int    `json:"packages"`
	ManifestSigned bool   `json:"manifest_signed"`
	// Verified is true only when a signature was present and the trust root
	// accepted it — never when verification was skipped.
	Verified bool `json:"verified"`
}

// FleetStage is the distribution end: the terminals this cache can and cannot
// bring to the server's own version.
type FleetStage struct {
	ChainStage
	Target string `json:"target"`
	Total  int    `json:"total"`
	// Unavailable counts terminals convergence cannot reach at all: unauthorised,
	// an architecture with no build, or Android, which upgrades by user confirmation.
	Unavailable int `json:"unavailable"`
	Converged   int `json:"converged"`
	Outdated    int `json:"outdated"`
	// Unserved counts outdated terminals the cache holds no package for, which is
	// the difference between "convergence is slow" and "convergence cannot happen".
	Unserved int `json:"unserved"`
	Offline  int `json:"offline"`
}

// ChainReport is one read of the whole chain, assembled without touching the
// network: the console polls it beside the catalog so a stalled cache is visible
// even when the feed is unreachable.
type ChainReport struct {
	Mode      string        `json:"mode"`
	Strict    bool          `json:"strict"`
	TrustRoot string        `json:"trust_root,omitempty"`
	Upstream  UpstreamStage `json:"upstream"`
	Cache     CacheStage    `json:"cache"`
	Fleet     FleetStage    `json:"fleet"`
}

// ChainStatus reads the three links from the state this process already holds.
// The trust-root fingerprint is left empty for the API layer to fill from the
// keyring service, which is the only thing that knows about gpg keys.
func (s *Service) ChainStatus() ChainReport {
	s.mu.Lock()
	state := s.state
	rel := s.rel
	target := s.opt.Current
	feedURL := s.opt.FeedURL
	distDir := s.opt.DistDir
	s.mu.Unlock()

	rep := ChainReport{
		Mode:     s.mode(),
		Strict:   s.strictSignatures(),
		Upstream: s.upstreamStage(state, rel, feedURL),
		Cache:    s.cacheStage(distDir, target),
		Fleet:    s.fleetStage(target, distDir),
	}
	return rep
}

func (s *Service) mode() string {
	if s.ver == nil {
		return "none"
	}
	return s.ver.Mode()
}

func (s *Service) upstreamStage(state domain.ServerUpdateState, rel Release, feedURL string) UpstreamStage {
	up := UpstreamStage{
		ChainStage: ChainStage{Status: StatusOK, Detail: "已是最新版本"},
		FeedURL:    feedURL,
		CheckedAt:  state.CheckedAt,
		Current:    state.Current,
		Latest:     state.Latest,
		Available:  state.Available,
	}
	switch {
	case state.CheckedAt == 0:
		up.Status, up.Detail = StatusUnknown, "尚未读取更新源，检查更新后这里会显示清单签名状态"
		return up
	case state.State == "offline":
		up.Status, up.Detail = StatusErr, "更新源不可达："+firstError(state)
		return up
	case state.State == "failed":
		up.Status, up.Detail = StatusErr, "更新源返回异常："+firstError(state)
		return up
	case state.Available:
		up.Detail = fmt.Sprintf("发现新版本 %s（当前 %s）", state.Latest, state.Current)
	}
	names := map[string]bool{}
	for _, a := range rel.Assets {
		names[a.Name] = true
	}
	if len(names) == 0 {
		// The feed was read but its asset list is not held in memory anymore
		// (a restart between the check and now), so the signature is unknown.
		up.Status = StatusUnknown
		up.Detail = "已读取过更新源，但资产列表不在内存中，重新检查更新可确认清单签名"
		return up
	}
	signed := names[ManifestSigName]
	up.ManifestSigned = &signed
	switch {
	case signed:
		up.Detail += "；" + ManifestName + " 已随发布签名"
	case s.strictSignatures():
		up.Status = StatusErr
		up.Detail = "上游 " + ManifestName + " 未签名，enforce 模式下服务端据此拒绝更新"
	default:
		up.Status = StatusWarn
		up.Detail = "上游 " + ManifestName + " 未签名（dev 模式仍按发布摘要校验）"
	}
	return up
}

func firstError(state domain.ServerUpdateState) string {
	if state.LastError != "" {
		return state.LastError
	}
	if state.Detail != "" {
		return state.Detail
	}
	return "无详情"
}

func (s *Service) cacheStage(dir, version string) CacheStage {
	cache := CacheStage{Version: version}
	if dir == "" {
		cache.Status, cache.Detail = StatusWarn, "未配置终端分发目录，终端无法从本机取包"
		return cache
	}
	sums := readDistSums(dir)
	for name := range sums {
		if strings.HasSuffix(name, ".deb") || strings.HasSuffix(name, ".tar.gz") {
			cache.Packages++
		}
	}
	if cache.Packages == 0 {
		cache.Status, cache.Detail = StatusWarn, "终端分发目录里没有可下发的软件包，"+ManifestName+" 为空或缺失"
		return cache
	}
	raw, err := os.ReadFile(filepath.Join(dir, ManifestSigName))
	cache.ManifestSigned = err == nil && len(raw) > 0
	if !cache.ManifestSigned {
		why := "缺失"
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			why = "读不到（" + err.Error() + "）"
		}
		if s.strictSignatures() {
			cache.Status, cache.Detail = StatusWarn,
				fmt.Sprintf("缓存的 %s 签名%s，终端仍能取包，但本机无法确认它未被改写", ManifestSigName, why)
			return cache
		}
		cache.Status, cache.Detail = StatusWarn,
			fmt.Sprintf("缓存的 %s 签名%s（dev 模式不核验）", ManifestSigName, why)
		return cache
	}
	if s.ver == nil {
		cache.Status, cache.Detail = StatusErr, "缓存带有签名，但本实例未配置验签器，无法确认它属于哪个信任根"
		return cache
	}
	if !s.strictSignatures() {
		// The dev verifier is a deliberate no-op, so a signature it "accepts" has
		// proven nothing. Saying so keeps the card from reporting green for a check
		// that was never run.
		cache.Status = StatusWarn
		cache.Detail = fmt.Sprintf("缓存带有 %s 签名，但校验模式为 dev，未对信任根核验", ManifestSigName)
		return cache
	}
	if err := s.ver.Verify(filepath.Join(dir, ManifestName), filepath.Join(dir, ManifestSigName)); err != nil {
		cache.Status, cache.Detail = StatusErr, "缓存校验清单验签失败（可能被手工改写）："+err.Error()
		return cache
	}
	cache.Verified = true
	cache.Status = StatusOK
	cache.Detail = fmt.Sprintf("%d 个终端软件包，校验清单签名与 %d 条目一致", cache.Packages, len(sums))
	return cache
}

func (s *Service) fleetStage(target, distDir string) FleetStage {
	fleet := FleetStage{Target: target}
	ns, err := s.nodes.List()
	if err != nil {
		fleet.Status, fleet.Detail = StatusErr, "读取终端列表失败："+err.Error()
		return fleet
	}
	sums := readDistSums(distDir)
	archs := map[string]bool{}
	for _, n := range ns {
		// The host row is this process; its self-update lives in the upstream link.
		if n.Local {
			continue
		}
		fleet.Total++
		switch {
		case n.Status != domain.NodeOnline:
			fleet.Offline++
		case n.AgentVersion == target:
			fleet.Converged++
		case !n.Authorized, n.Arch == "android", !fleetArchs[n.Arch]:
			// Android upgrades through a user-confirmed APK and an unknown
			// architecture has no build at all, so neither is a cache gap.
			fleet.Unavailable++
		default:
			fleet.Outdated++
			archs[n.Arch] = true
			if sums[agentPackageName(target, n.Arch, n.BuildFlavor, n.UpgradeFormat)] == "" {
				fleet.Unserved++
			}
		}
	}
	switch {
	case fleet.Total == 0:
		fleet.Status, fleet.Detail = StatusUnknown, "还没有授权终端，软件包与源暂时无处下发"
	case fleet.Unserved > 0:
		fleet.Status = StatusWarn
		fleet.Detail = fmt.Sprintf("%d 台待升级，其中 %d 台缺少对应架构的分发包", fleet.Outdated, fleet.Unserved)
	case fleet.Outdated > 0:
		fleet.Status = StatusOK
		fleet.Detail = fmt.Sprintf("%d 台待升级，分发包齐备（架构 %s）", fleet.Outdated, joinArchs(archs))
	case fleet.Offline == fleet.Total:
		fleet.Status = StatusWarn
		fleet.Detail = "全部终端离线，回连后自动继续"
	default:
		fleet.Status = StatusOK
		fleet.Detail = fmt.Sprintf("%d 台终端均在本机版本 %s", fleet.Converged, target)
	}
	return fleet
}

func joinArchs(archs map[string]bool) string {
	out := make([]string, 0, len(archs))
	for a := range archs {
		out = append(out, a)
	}
	sort.Strings(out)
	return strings.Join(out, " / ")
}
