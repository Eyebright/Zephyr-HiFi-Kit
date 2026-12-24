package commands

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	UpgradeFormatDeb   = "deb"
	UpgradeFormatTarGz = "tar.gz"

	defaultAgentBinPath  = "/usr/local/bin/hifihub-agent"
	defaultAgentUnitPath = "/etc/systemd/system/hifihub-agent.service"
	agentServiceUnit     = "hifihub-agent.service"
)

// UpgradeFormat reports the self-upgrade artifact this host can install. dpkg
// wins so Debian/Ubuntu keep the deb path; otherwise systemd hosts use tar.gz.
// An empty result means self-upgrade is unavailable on this host.
func (e *Executor) UpgradeFormat() string {
	if _, err := e.lookup("dpkg"); err == nil {
		return UpgradeFormatDeb
	}
	if _, err := e.lookup("systemctl"); err == nil {
		return UpgradeFormatTarGz
	}
	return ""
}

func (e *Executor) agentInstallPaths() (string, string) {
	bin, unit := e.agentBinPath, e.agentUnitPath
	if bin == "" {
		bin = defaultAgentBinPath
	}
	if unit == "" {
		unit = defaultAgentUnitPath
	}
	return bin, unit
}

// installTarGzAgent unpacks the verified static agent archive, atomically swaps
// the binary and optional unit file, then reloads systemd and restarts the unit
// in a detached scope. A failure at any step restores the previous files.
func (e *Executor) installTarGzAgent(ctx context.Context, archive, dataDir string, log *strings.Builder, stage *string) error {
	*stage = StageInstall
	updatesDir := filepath.Join(dataDir, "updates")
	if err := os.MkdirAll(updatesDir, 0o755); err != nil {
		return fmt.Errorf("创建升级工作目录失败: %w", err)
	}
	workDir, err := os.MkdirTemp(updatesDir, "tar-*")
	if err != nil {
		return fmt.Errorf("创建升级工作目录失败: %w", err)
	}
	defer os.RemoveAll(workDir)

	extractDir := filepath.Join(workDir, "extract")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return fmt.Errorf("创建解压目录失败: %w", err)
	}
	if err := extractAgentTarGz(archive, extractDir); err != nil {
		return fmt.Errorf("解压安装包失败: %w", err)
	}
	binSrc := filepath.Join(extractDir, "hifihub-agent")
	if !regularFile(binSrc) {
		return fmt.Errorf("安装包内缺少 hifihub-agent")
	}
	unitSrc := filepath.Join(extractDir, "hifihub-agent.service")
	hasUnit := false
	if fi, statErr := os.Lstat(unitSrc); statErr == nil {
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("安装包内 hifihub-agent.service 不是普通文件")
		}
		hasUnit = true
	} else if !os.IsNotExist(statErr) {
		return statErr
	}

	binPath, unitPath := e.agentInstallPaths()
	backupDir := filepath.Join(workDir, "backup")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return fmt.Errorf("创建备份目录失败: %w", err)
	}
	binBackup, err := backupFileIfExists(binPath, filepath.Join(backupDir, "hifihub-agent"))
	if err != nil {
		return fmt.Errorf("备份原 hifihub-agent 失败: %w", err)
	}
	var unitBackup fileBackup
	if hasUnit {
		unitBackup, err = backupFileIfExists(unitPath, filepath.Join(backupDir, "hifihub-agent.service"))
		if err != nil {
			return fmt.Errorf("备份原服务单元失败: %w", err)
		}
	}

	installed := make([]fileBackup, 0, 2)
	restore := func(cause error, reload bool) error {
		var errs []string
		for i := len(installed) - 1; i >= 0; i-- {
			if err := installed[i].restore(); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", installed[i].dest, err))
			}
		}
		if reload {
			log.WriteString("$ systemctl daemon-reload\n")
			out, rerr := e.run.Run(ctx, "systemctl", "daemon-reload")
			log.WriteString(out)
			if rerr != nil {
				errs = append(errs, "systemctl daemon-reload: "+rerr.Error())
			}
		}
		if len(errs) > 0 {
			return fmt.Errorf("%w（回滚未完全成功：%s）", cause, strings.Join(errs, "；"))
		}
		log.WriteString("安装失败，已回滚到原版本。\n")
		return fmt.Errorf("%w（已回滚到原版本）", cause)
	}

	if err := atomicInstallFile(binSrc, binPath, 0o755); err != nil {
		return fmt.Errorf("安装 hifihub-agent 失败: %w", err)
	}
	installed = append(installed, binBackup)
	if hasUnit {
		if err := atomicInstallFile(unitSrc, unitPath, 0o644); err != nil {
			return restore(fmt.Errorf("安装服务单元失败: %w", err), false)
		}
		installed = append(installed, unitBackup)
	}

	log.WriteString("$ systemctl daemon-reload\n")
	out, err := e.run.Run(ctx, "systemctl", "daemon-reload")
	log.WriteString(out)
	if err != nil {
		return restore(fmt.Errorf("systemctl daemon-reload 失败: %w", err), true)
	}

	*stage = StageRestart
	if _, lpErr := e.lookup("systemd-run"); lpErr == nil {
		log.WriteString("$ systemd-run --scope --quiet systemctl restart " + agentServiceUnit + "\n")
		out, err = e.run.Run(ctx, "systemd-run", "--scope", "--quiet", "systemctl", "restart", agentServiceUnit)
	} else {
		log.WriteString("$ systemctl restart " + agentServiceUnit + "\n")
		out, err = e.run.Run(ctx, "systemctl", "restart", agentServiceUnit)
	}
	log.WriteString(out)
	if err != nil {
		return restore(fmt.Errorf("重启服务失败: %w", err), true)
	}
	return nil
}

func extractAgentTarGz(archive, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	root := filepath.Clean(dir)
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		clean := path.Clean(hdr.Name)
		if clean == "." {
			if hdr.Typeflag == tar.TypeDir {
				continue
			}
			return fmt.Errorf("不安全的安装包条目 %q", hdr.Name)
		}
		if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("不安全的安装包条目 %q", hdr.Name)
		}
		target := filepath.Join(root, filepath.FromSlash(clean))
		rel, err := filepath.Rel(root, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
			return fmt.Errorf("安装包条目越出解压目录 %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 {
				return fmt.Errorf("非法安装包条目 %q", hdr.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("拒绝安装包条目类型 %q", hdr.Name)
		}
	}
}

type fileBackup struct {
	dest     string
	copyPath string
	existed  bool
	mode     os.FileMode
}

func backupFileIfExists(dest, copyPath string) (fileBackup, error) {
	b := fileBackup{dest: dest, copyPath: copyPath}
	fi, err := os.Lstat(dest)
	if os.IsNotExist(err) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	if !fi.Mode().IsRegular() {
		return b, fmt.Errorf("%s 不是普通文件", dest)
	}
	b.existed = true
	b.mode = fi.Mode().Perm()
	if err := copyRegularFile(dest, copyPath, b.mode); err != nil {
		return b, err
	}
	return b, nil
}

func (b fileBackup) restore() error {
	if b.existed {
		return atomicInstallFile(b.copyPath, b.dest, b.mode)
	}
	if err := os.Remove(b.dest); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func regularFile(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular()
}

func copyRegularFile(src, dest string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Chmod(mode); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func atomicInstallFile(src, dest string, mode os.FileMode) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(dest)+".new-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := io.Copy(tmp, in); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
