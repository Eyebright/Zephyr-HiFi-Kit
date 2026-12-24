package update

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// ensureDistPackage fills a missing /dl/ terminal package by downloading the
// matching release asset from the feed. Integrity chain: a release-level SHA256SUMS
// that is itself pinned to the trust root (mandatory under enforce mode, see
// upstreamManifest), the feed-published digest (when present), that manifest over
// the downloaded asset, and — for terminal bundles — the bundle's own SHA256SUMS
// over the extracted agent tree. The selected deb or tar.gz is then registered in
// the distribution SHA256SUMS so fleet convergence and the /dl/ handler see the
// same bytes, and the rewritten manifest is re-signed so the cache keeps a
// signature that actually covers what it lists.
func (s *Service) ensureDistPackage(ctx context.Context, version, arch, flavor, format string) (string, error) {
	if s.opt.DistDir == "" {
		return "", fmt.Errorf("未配置终端分发目录")
	}
	s.distMu.Lock()
	defer s.distMu.Unlock()
	pkg := agentPackageName(version, arch, flavor, format)
	if sum := readDistSums(s.opt.DistDir)[pkg]; sum != "" {
		return sum, nil
	}
	// A signed channel names each installable file directly, with its digest. That is
	// the shortest honest chain: manifest signature -> published sha256 -> the bytes
	// this server writes into /dl/.
	if pin := s.terminalPin(version, arch, flavor, format); pin != nil {
		return s.stageTerminalArtifact(ctx, *pin, pkg)
	}
	rel, err := s.feed.Latest(ctx)
	if err != nil {
		return "", fmt.Errorf("无法访问更新源：%w", err)
	}
	if rel.Version() != version {
		return "", fmt.Errorf("更新源最新版本 %s 与目标版本 %s 不一致，请先升级服务端", rel.Version(), version)
	}
	assetName := fmt.Sprintf("Zephyr-HiFi-Kit-terminal-%s-linux-%s.deb", version, arch)
	rootName := ""
	switch {
	case format == FormatTarGz && flavor == FlavorAudio:
		assetName = fmt.Sprintf("Zephyr-HiFi-Kit-terminal-%s-audio-%s.tar.gz", version, arch)
		rootName = strings.TrimSuffix(assetName, ".tar.gz")
	case format == FormatTarGz:
		assetName = fmt.Sprintf("Zephyr-HiFi-Kit-terminal-%s-linux.tar.gz", version)
		rootName = strings.TrimSuffix(assetName, ".tar.gz")
	case flavor == FlavorAudio:
		assetName = fmt.Sprintf("Zephyr-HiFi-Kit-terminal-%s-audio-%s.tar.gz", version, arch)
		rootName = strings.TrimSuffix(assetName, ".tar.gz")
	}
	asset, ok := rel.Asset(assetName)
	if !ok {
		return "", fmt.Errorf("更新源缺少资产 %s", assetName)
	}
	stage := s.opt.StageDir
	if stage == "" {
		stage = filepath.Join(os.TempDir(), "hifihub-update")
	}
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return "", err
	}
	// The manifest is pinned before any asset is downloaded: under enforce mode an
	// unsigned manifest refuses the whole read, and a 40 MB download would only be
	// a slower way of saying so.
	sumsPath := filepath.Join(stage, ManifestName+"-"+version)
	if _, err := s.upstreamManifest(ctx, rel, sumsPath, true); err != nil {
		return "", err
	}
	assetPath := filepath.Join(stage, assetName)
	got, err := fetchAsset(ctx, s.assetAnchor(), asset, assetPath)
	if err != nil {
		return "", err
	}
	if err := verifyReleaseSum(sumsPath, assetName, got); err != nil {
		return "", err
	}
	src := assetPath
	if rootName != "" {
		extractDir := filepath.Join(stage, fmt.Sprintf("terminal-%s-%s-%s", version, flavor, arch))
		if err := os.RemoveAll(extractDir); err != nil {
			return "", err
		}
		if err := extractTarGz(assetPath, extractDir); err != nil {
			return "", err
		}
		agentDir := filepath.Join(extractDir, rootName, "agent")
		if err := verifySums(agentDir, filepath.Join(agentDir, "SHA256SUMS")); err != nil {
			return "", err
		}
		// Audio bundles carry the plain internal deb name; the _audio suffix is
		// applied only to the /dl/ copy, matching import-audio-dist.sh. The audio
		// tar.gz already uses its suffixed name inside the bundle.
		srcName := pkg
		if format != FormatTarGz && flavor == FlavorAudio {
			srcName = debName(version, arch, FlavorManagement)
		}
		src = filepath.Join(agentDir, srcName)
	}
	pkgSum, err := fileSHA256(src)
	if err != nil {
		return "", err
	}
	if err := copyFile(src, filepath.Join(s.opt.DistDir, pkg), 0o644); err != nil {
		return "", err
	}
	if err := upsertDistSum(s.opt.DistDir, pkg, pkgSum); err != nil {
		return "", err
	}
	// The package itself is verified and in place at this point, so a signing
	// problem must not undo the download; it is logged and left to the chain card,
	// which reports an unsigned cache instead of pretending otherwise.
	if err := s.signDistManifest(s.opt.DistDir); err != nil {
		slog.Warn("distribution manifest not signed", "dir", s.opt.DistDir, "err", err)
	}
	return pkgSum, nil
}

// stageTerminalArtifact downloads one manifest-pinned terminal package into /dl/
// and registers it in the distribution SHA256SUMS. The manifest already signed the
// digest, so fetchAsset's size and hash checks are the download guarantee; the
// file lands under exactly the name the fleet command points terminals at.
func (s *Service) stageTerminalArtifact(ctx context.Context, pin TerminalRelease, pkg string) (string, error) {
	stage := s.opt.StageDir
	if stage == "" {
		stage = filepath.Join(os.TempDir(), "hifihub-update")
	}
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return "", err
	}
	dest := filepath.Join(stage, pkg)
	asset := Asset{
		Name:    pkg,
		URL:     pin.URL,
		Mirrors: pin.Mirrors,
		Digest:  "sha256:" + strings.ToLower(strings.TrimSpace(pin.SHA256)),
		Size:    pin.Size,
	}
	got, err := fetchAsset(ctx, s.assetAnchor(), asset, dest)
	if err != nil {
		return "", err
	}
	if err := copyFile(dest, filepath.Join(s.opt.DistDir, pkg), 0o644); err != nil {
		return "", err
	}
	if err := upsertDistSum(s.opt.DistDir, pkg, got); err != nil {
		return "", err
	}
	return got, nil
}

// verifyReleaseSum checks one downloaded asset against the release-level
// SHA256SUMS (which lists every published asset by bare filename).
func verifyReleaseSum(sumsPath, name, got string) error {
	raw, err := os.ReadFile(sumsPath)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		parts := strings.Fields(strings.TrimSpace(line))
		if len(parts) >= 2 && strings.TrimPrefix(parts[1], "*") == name {
			if !strings.EqualFold(parts[0], got) {
				return fmt.Errorf("发布校验和不匹配：%s got %s want %s", name, got, parts[0])
			}
			return nil
		}
	}
	return fmt.Errorf("发布 SHA256SUMS 未列出 %s", name)
}

// upsertDistSum adds or replaces one filename's entry in the distribution
// SHA256SUMS, preserving all other lines. The rewrite is atomic so the /dl/
// handler never reads a half-written sums file.
func upsertDistSum(dir, name, sum string) error {
	path := filepath.Join(dir, "SHA256SUMS")
	raw, _ := os.ReadFile(path)
	var out strings.Builder
	replaced := false
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		parts := strings.Fields(trimmed)
		if len(parts) >= 2 && strings.TrimPrefix(parts[1], "*") == name {
			out.WriteString(sum + "  " + name + "\n")
			replaced = true
			continue
		}
		out.WriteString(trimmed + "\n")
	}
	if !replaced {
		out.WriteString(sum + "  " + name + "\n")
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(out.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
