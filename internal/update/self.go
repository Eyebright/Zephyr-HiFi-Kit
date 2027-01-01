package update

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hifihub/server/internal/domain"
)

// Apply downloads the newest release bundle, verifies it end to end (feed
// digest, optional detached GPG signature against the imported trust root, and
// the bundle's own SHA256SUMS over every extracted file), refreshes the agent
// distribution set so terminals can converge to the same version, atomically
// replaces the running server binary and restarts the unit. It refuses to run
// while any terminal is playing under play protection or a job is in flight.
func (s *Service) Apply(ctx context.Context) (domain.ServerUpdateState, error) {
	st, err := s.Check(ctx)
	if err != nil {
		return st, err
	}
	if !st.Available {
		return st, fmt.Errorf("当前已是最新版本 %s", s.opt.Current)
	}
	ver, rel, cur, err := s.enterApplying()
	if err != nil {
		return cur, err
	}
	return s.applyBundle(ctx, ver, rel)
}

// StartApply runs Apply's synchronous gates, then performs the download,
// verification, swap and restart on a context detached from the caller's.
// It answers immediately with the "applying" state; progress is read back
// through ServerStatus. This exists because a synchronous Apply tied to the
// console's request could be killed by a browser tab aborting at its own
// timeout (the v1.17 "context canceled" failure): the download died mid-flight
// even though every gate had passed and the operator only wanted to upgrade.
func (s *Service) StartApply(ctx context.Context) (domain.ServerUpdateState, error) {
	st, err := s.Check(ctx)
	if err != nil {
		return st, err
	}
	if !st.Available {
		return st, fmt.Errorf("当前已是最新版本 %s", s.opt.Current)
	}
	ver, rel, cur, err := s.enterApplying()
	if err != nil {
		return cur, err
	}
	go func() {
		_, _ = s.applyBundle(context.WithoutCancel(ctx), ver, rel)
	}()
	return cur, nil
}

// enterApplying claims the single in-flight upgrade slot: it refuses re-entry
// while a run is applying or restarting, parks on waiting_idle while the play
// gate holds, and otherwise records the applying state and hands back the
// target version with the release snapshot taken under the same lock.
func (s *Service) enterApplying() (string, Release, domain.ServerUpdateState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.State == "applying" || s.state.State == "restarting" {
		return "", s.rel, s.state, ErrApplyInFlight
	}
	if busy, why := s.busy(); busy {
		s.state.State = "waiting_idle"
		s.state.Detail = why + "；空闲后自动继续"
		s.persistState()
		return "", s.rel, s.state, ErrBusy
	}
	s.state.State = "applying"
	s.state.Detail = "下载并校验 " + s.state.Latest
	s.persistState()
	return s.state.Latest, s.rel, s.state, nil
}

// applyBundle carries out the staged upgrade for a version already claimed by
// enterApplying; ctx must not be a request context that a browser can cancel.
func (s *Service) applyBundle(ctx context.Context, ver string, rel Release) (domain.ServerUpdateState, error) {
	fail := func(e error) (domain.ServerUpdateState, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.state.State = "failed"
		s.state.LastError = e.Error()
		s.state.Detail = "自升级失败：" + e.Error()
		s.persistState()
		return s.state, e
	}

	tarName := serverBundleName(ver)
	asset, ok := rel.Asset(tarName)
	if !ok {
		// A signed manifest lists artifacts by os/arch instead of by the historical
		// release filename, so the bundle pin comes from the artifact table.
		if pin, has := s.bundlePin(ver); has {
			asset = Asset{
				Name:    tarName,
				URL:     pin.URL,
				Mirrors: pin.Mirrors,
				Digest:  "sha256:" + strings.ToLower(strings.TrimSpace(pin.SHA256)),
				Size:    pin.Size,
			}
			ok = true
		}
	}
	if !ok {
		return fail(fmt.Errorf("更新源缺少资产 %s", tarName))
	}
	// The published floor version is a hard stop even for a hand-clicked apply: a
	// release that needs a migration first cannot be jumped to from below it.
	if from := s.minUpgradeFrom(ver); from != "" && Compare(s.opt.Current, from) < 0 {
		return fail(fmt.Errorf("从 %s 直接升级到 %s 不被允许，请先手动升级到 %s 及以上", s.opt.Current, ver, from))
	}
	stage := s.opt.StageDir
	if stage == "" {
		stage = filepath.Join(os.TempDir(), "hifihub-update")
	}
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return fail(err)
	}
	tarPath := filepath.Join(stage, tarName)
	if _, err := fetchAsset(ctx, s.assetAnchor(), asset, tarPath); err != nil {
		return fail(err)
	}
	// A published detached signature is mandatory to verify when present; the
	// server never applies bytes that fail the imported trust root.
	if asc, ok := rel.Asset(tarName + ".asc"); ok {
		ascPath := tarPath + ".asc"
		if _, err := fetchAsset(ctx, s.assetAnchor(), asc, ascPath); err != nil {
			return fail(err)
		}
		if s.ver != nil {
			if err := s.ver.Verify(tarPath, ascPath); err != nil {
				return fail(fmt.Errorf("GPG 验签失败：%w", err))
			}
		}
	}
	extractDir := filepath.Join(stage, "extracted-"+ver)
	if err := os.RemoveAll(extractDir); err != nil {
		return fail(err)
	}
	if err := extractTarGz(tarPath, extractDir); err != nil {
		return fail(err)
	}
	root := filepath.Join(extractDir, "Zephyr-HiFi-Kit-server-"+ver)
	if err := verifySums(root, filepath.Join(root, "SHA256SUMS")); err != nil {
		return fail(err)
	}
	binSrc := filepath.Join(root, "server", "hifihub-server-linux-"+s.opt.GOARCH)
	if _, err := os.Stat(binSrc); err != nil {
		return fail(fmt.Errorf("bundle 缺少 %s 二进制: %w", s.opt.GOARCH, err))
	}
	// Refresh /dl/ so the fleet converges to exactly this server version.
	if s.opt.DistDir != "" {
		if err := copyTree(filepath.Join(root, "server", "dist"), s.opt.DistDir); err != nil {
			return fail(fmt.Errorf("刷新终端分发目录失败：%w", err))
		}
	}
	exe := s.opt.Executable
	if exe == "" {
		if e, err := os.Executable(); err == nil {
			exe = e
		}
	}
	if exe != "" {
		// A hardened unit (ProtectSystem=strict, root-owned /usr/bin) cannot
		// write beside its own executable at all, so asking for the swap first
		// only produces a doomed EROFS. Probe instead: when the directory is
		// read-only to this account, hand the verified bundle to the root-side
		// helper and let it do the swap and the restart.
		if err := canReplace(exe); err != nil {
			return s.handoffToRoot(fail, binSrc, exe, tarPath, ver)
		}
		if err := swapBinary(binSrc, exe); err != nil {
			return fail(fmt.Errorf("置换二进制失败：%w", err))
		}
	}

	s.mu.Lock()
	s.state.StagedAt = time.Now().Unix()
	s.state.RestartReq = true
	s.state.LastError = ""
	// The release landed, so any earlier stall on it is history.
	s.state.AutoFailedVersion = ""
	if s.opt.Restart != nil {
		s.state.State = "restarting"
		s.state.Detail = "已置换二进制并刷新终端分发包，正在重启服务"
	} else {
		s.state.State = "staged"
		s.state.Detail = "已置换二进制并刷新终端分发包，等待重启服务生效"
	}
	s.persistState()
	cur := s.state
	restart := s.opt.Restart
	s.mu.Unlock()

	if restart != nil {
		if err := restart(); err != nil {
			return fail(fmt.Errorf("重启服务失败：%w", err))
		}
	}
	return cur, nil
}

// swapBinary writes the new binary beside the target then renames over it, so
// a crash mid-copy can never leave a half-written executable in place.
func swapBinary(src, dst string) error {
	tmp := dst + ".new"
	if err := copyFile(src, tmp, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

// copyTree copies the regular files of src into dst (flat dist set).
func copyTree(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if err := copyFile(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// canReplace reports whether a copy-then-rename swap of dst is possible for
// this process: the probe creates a sibling file, which is exactly what
// swapBinary needs to do. EROFS/EACCES under ProtectSystem=strict, and a
// root-owned /usr/bin, both show up here.
func canReplace(dst string) error {
	probe := dst + ".wtest"
	f, err := os.OpenFile(probe, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_ = f.Close()
	_ = os.Remove(probe)
	return nil
}

// Handoff markers between the sandboxed server and the root-side helper. The
// names, the field keys and the parsing below are shared verbatim with
// packaging/server/hifihub-apply-update; self_hardened_test.go pins them.
const (
	pendingMarker  = "pending.upgrade"
	appliedMarker  = "apply.result"
	rejectedMarker = "pending.upgrade.rejected"
)

// handoffToRoot records the staged bundle for the root helper, then waits a
// short while for it to answer. Success means the helper took the swap over;
// the restart is its job, not ours, so opt.Restart is deliberately not called.
func (s *Service) handoffToRoot(
	fail func(error) (domain.ServerUpdateState, error),
	binSrc, exe, tarPath, ver string,
) (domain.ServerUpdateState, error) {
	handoff := func() (domain.ServerUpdateState, error) {
		return fail(fmt.Errorf(
			"置换二进制失败：运行中的二进制 %s 所在目录对本账户只读（加固安装的 ProtectSystem=strict），"+
				"且未安装 root 置换助手 %s。请以 root 安装 packaging/server/hifihub-apply-update "+
				"（install.sh 会一并启用 hifihub-apply-update.path），或手工执行："+
				"install -m 0755 -o root -g root %s %s && systemctl restart hifihub-server.service",
			exe, s.opt.HelperUnit, binSrc, exe))
	}
	if s.opt.HelperUnit == "" {
		return handoff()
	}
	if _, err := os.Stat(s.opt.HelperUnit); err != nil {
		return handoff()
	}
	stage := s.opt.StageDir
	// PrivateTmp=true gives the service a private /tmp, so a staged bundle under
	// it is invisible to the root helper. The default HIFIHUB_UPDATE_STAGE_DIR
	// lives under the data dir for exactly this reason.
	if clean := filepath.Clean(stage); clean == "/tmp" || strings.HasPrefix(clean, "/tmp/") || strings.HasPrefix(clean, "/var/tmp/") {
		return fail(fmt.Errorf(
			"置换二进制失败：%s 所在目录对本账户只读，而暂存目录 %s 位于私有 /tmp，root 置换助手看不到它。"+
				"请把 HIFIHUB_UPDATE_STAGE_DIR 改到数据目录下（例如 <DataDir>/update）后重试", exe, stage))
	}
	pending := filepath.Join(stage, pendingMarker)
	applied := filepath.Join(stage, appliedMarker)
	rejected := filepath.Join(stage, rejectedMarker)
	for _, stale := range []string{applied, rejected, pending} {
		if err := os.Remove(stale); err != nil && !os.IsNotExist(err) {
			return fail(err)
		}
	}
	tarSum, err := fileSHA256(tarPath)
	if err != nil {
		return fail(err)
	}
	binSum, err := fileSHA256(binSrc)
	if err != nil {
		return fail(err)
	}
	buf := &strings.Builder{}
	fmt.Fprintf(buf, "version=%s\narch=%s\ntarball=%s\ntar_sha256=%s\nbinary=%s\nbin_sha256=%s\nexe=%s\n",
		ver, s.opt.GOARCH, tarPath, tarSum,
		"server/hifihub-server-linux-"+s.opt.GOARCH, binSum, exe)
	if err := os.WriteFile(pending+".writing", []byte(buf.String()), 0o644); err != nil {
		return fail(err)
	}
	// Rename publishes the request atomically: the path unit fires on creation,
	// and the helper must never read a half-written request.
	if err := os.Rename(pending+".writing", pending); err != nil {
		return fail(err)
	}

	waited := time.After(s.opt.HandoffWait)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if reason, err := os.ReadFile(rejected); err == nil {
			_ = os.Remove(rejected)
			_ = os.Remove(pending)
			return fail(fmt.Errorf("root 置换助手拒绝本次更新：%s", strings.TrimSpace(string(reason))))
		}
		if _, err := os.Stat(applied); err == nil {
			s.mu.Lock()
			s.state.StagedAt = time.Now().Unix()
			s.state.RestartReq = true
			s.state.LastError = ""
			s.state.State = "restarting"
			s.state.Detail = fmt.Sprintf("root 助手已置换 %s，正在由它重启服务", ver)
			s.persistState()
			cur := s.state
			s.mu.Unlock()
			return cur, nil
		}
		select {
		case <-waited:
			s.mu.Lock()
			s.state.StagedAt = time.Now().Unix()
			s.state.RestartReq = true
			s.state.LastError = ""
			s.state.State = "staged"
			s.state.Detail = fmt.Sprintf(
				"已暂存 %s 并写入 %s，root 助手在 %s 内未响应；请确认 hifihub-apply-update.path 已启用，"+
					"或手动执行 systemctl start hifihub-apply-update.path 立即置换",
				ver, pending, s.opt.HandoffWait)
			s.persistState()
			cur := s.state
			s.mu.Unlock()
			return cur, nil
		case <-tick.C:
		}
	}
}
