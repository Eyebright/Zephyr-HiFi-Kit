package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ensureDistPackage fills a missing /dl/ terminal package by downloading the
// matching release asset from the feed. Integrity chain: the feed-published
// digest (when present), the release-level SHA256SUMS over the downloaded
// asset, and — for terminal bundles — the bundle's own SHA256SUMS over the
// extracted agent tree. The selected deb or tar.gz is then registered in the
// distribution SHA256SUMS so fleet convergence and the /dl/ handler see the same bytes.
func (s *Service) ensureDistPackage(ctx context.Context, version, arch, flavor, format string) (string, error) {
	if s.opt.DistDir == "" {
		return "", fmt.Errorf("未配置终端分发目录")
	}
	s.distMu.Lock()
	defer s.distMu.Unlock()
	pkg := agentPackageName(version, arch, flavor, format)
	if sum := readDistSums(s.opt.DistDir)[pkg]; sum != "" {
		// An older build staged the pinned outer bundle under the inner package
		// name; the terminal verifies the digest happily and then finds no
		// hifihub-agent inside. A tar.gz entry that lacks the root agent binary is
		// not the payload, so drop it and re-stage below.
		if !strings.HasSuffix(pkg, ".tar.gz") || distPackageSane(filepath.Join(s.opt.DistDir, pkg)) {
			return sum, nil
		}
		_ = os.Remove(filepath.Join(s.opt.DistDir, pkg))
		dropDistSum(s.opt.DistDir, pkg)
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
	sumsAsset, ok := rel.Asset("SHA256SUMS")
	if !ok {
		return "", fmt.Errorf("更新源缺少 SHA256SUMS，无法校验终端包")
	}
	stage := s.opt.StageDir
	if stage == "" {
		stage = filepath.Join(os.TempDir(), "hifihub-update")
	}
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return "", err
	}
	assetPath := filepath.Join(stage, assetName)
	got, err := fetchAsset(ctx, s.assetAnchor(), asset, assetPath)
	if err != nil {
		return "", err
	}
	sumsPath := filepath.Join(stage, "SHA256SUMS-"+version)
	if _, err := fetchAsset(ctx, s.assetAnchor(), sumsAsset, sumsPath); err != nil {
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
	src := dest
	// The channel pins the tar.gz lines to the published terminal bundle, because
	// the release carries no standalone inner agent archive. The terminal installs
	// the inner file, so unwrap the bundle exactly like the feed import path —
	// verified by the bundle's own SHA256SUMS — and stage its content instead.
	if strings.HasSuffix(pkg, ".tar.gz") && filepath.Base(pin.URL) != pkg {
		rootName := strings.TrimSuffix(filepath.Base(pin.URL), ".tar.gz")
		extractDir := filepath.Join(stage, "pin-"+strings.TrimSuffix(pkg, ".tar.gz"))
		if err := os.RemoveAll(extractDir); err != nil {
			return "", err
		}
		if err := extractTarGz(dest, extractDir); err != nil {
			return "", err
		}
		agentDir := filepath.Join(extractDir, rootName, "agent")
		if err := verifySums(agentDir, filepath.Join(agentDir, "SHA256SUMS")); err != nil {
			return "", err
		}
		src = filepath.Join(agentDir, pkg)
		if fi, err := os.Stat(src); err != nil || fi.IsDir() {
			return "", fmt.Errorf("终端包 %s 内缺少 %s", filepath.Base(pin.URL), pkg)
		}
		if got, err = fileSHA256(src); err != nil {
			return "", err
		}
	}
	if err := copyFile(src, filepath.Join(s.opt.DistDir, pkg), 0o644); err != nil {
		return "", err
	}
	if err := upsertDistSum(s.opt.DistDir, pkg, got); err != nil {
		return "", err
	}
	return got, nil
}

// distPackageSane reports whether a staged agent tar.gz really is the agent
// payload — a root hifihub-agent entry — rather than an outer terminal bundle
// staged under the inner name by an older build. Debs are installed by dpkg
// directly and are not checked.
func distPackageSane(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return false
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		if err != nil {
			return false
		}
		if hdr.Name == "hifihub-agent" && hdr.Typeflag != tar.TypeDir {
			return true
		}
	}
}

// dropDistSum removes one filename's line from the distribution SHA256SUMS,
// used when a staged file turns out to be the wrong artifact.
func dropDistSum(dir, name string) {
	path := filepath.Join(dir, "SHA256SUMS")
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var out strings.Builder
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		parts := strings.Fields(trimmed)
		if len(parts) >= 2 && strings.TrimPrefix(parts[1], "*") == name {
			continue
		}
		out.WriteString(trimmed + "\n")
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(out.String()), 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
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
