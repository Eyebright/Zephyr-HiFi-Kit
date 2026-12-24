package library

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"hifihub/server/internal/media"
	"hifihub/server/internal/mount"
)

// localDirectory validates, but never creates, a server-side directory.
// When the service has allowedRoots configured, the resolved path must fall
// within one of them; symlinks that escape every allowed root are refused.
func (s *Service) localDirectory(p string) (string, error) {
	resolved, err := resolveLocalDir(p)
	if err != nil {
		return "", err
	}
	s.sourceMu.Lock()
	roots := append([]string(nil), s.allowedRoots...)
	s.sourceMu.Unlock()
	if len(roots) > 0 {
		ok := false
		for _, r := range roots {
			if withinRoot(r, resolved) {
				ok = true
				break
			}
		}
		if !ok {
			return "", fmt.Errorf("路径不在允许的根目录下")
		}
	}
	return resolved, nil
}

// localDirectoryNoLock is the same check but assumes the caller already holds
// sourceMu (e.g. AddMount, configuredMount). This avoids a self-deadlock.
func (s *Service) localDirectoryNoLock(p string) (string, error) {
	resolved, err := resolveLocalDir(p)
	if err != nil {
		return "", err
	}
	if len(s.allowedRoots) > 0 {
		ok := false
		for _, r := range s.allowedRoots {
			if withinRoot(r, resolved) {
				ok = true
				break
			}
		}
		if !ok {
			return "", fmt.Errorf("路径不在允许的根目录下")
		}
	}
	return resolved, nil
}

// resolveLocalDir is the pure filesystem validation shared by both lock modes.
func resolveLocalDir(p string) (string, error) {
	if !filepath.IsAbs(p) || strings.ContainsAny(p, "\x00\r\n") {
		return "", fmt.Errorf("本地目录必须是服务端绝对路径")
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(p))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("路径不是目录")
	}
	return real, nil
}

func withinRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func sameSource(a, b Mount) bool {
	if a.Kind != b.Kind {
		return false
	}
	if a.Kind == "local" {
		if filepath.Clean(a.Target) == filepath.Clean(b.Target) {
			return true
		}
		left, leftErr := os.Stat(a.Target)
		right, rightErr := os.Stat(b.Target)
		return leftErr == nil && rightErr == nil && os.SameFile(left, right)
	}
	if a.Kind == kindWebDAV {
		// The pair that identifies a remote folder is (server, folder). Comparison is
		// exact on the path — a cloud drive is case-sensitive in its own way and we will
		// not guess — and host-name-insensitive, because the same NAS answers both
		// "Zephyr.local" and "zephyr.local" and re-adding it must not duplicate a library.
		return strings.EqualFold(a.BaseURL, b.BaseURL) && a.RemotePath == b.RemotePath
	}
	if a.Kind == kindBaidu {
		// A Baidu source is identified by the account (host field stores the Baidu UID
		// or username) and the mounted folder path.
		return strings.EqualFold(a.Host, b.Host) && a.RemotePath == b.RemotePath
	}
	return strings.EqualFold(strings.TrimSpace(a.Host), strings.TrimSpace(b.Host)) && a.Share == b.Share
}

func (s *Service) configuredMount(id string, req AddMountRequest) (Mount, error) {
	kind := req.Kind
	if kind == "" {
		kind = "smb"
	}
	encoding, ok := media.NormalizeTextEncoding(req.TextEncoding)
	if !ok {
		return Mount{}, fmt.Errorf("不支持的标签/文件名编码：%s", req.TextEncoding)
	}
	m := Mount{ID: id, Kind: kind, Host: req.Host, Share: req.Share, Username: req.Username,
		Password: req.Password, Domain: req.Domain, Version: req.Version, TextEncoding: encoding,
		Writable: req.Writable, AutoScan: AutoScanOn, ScanIntervalMin: AutoScanFollowInterval}
	if req.AutoScan != nil {
		if err := validateAutoScanFlag(*req.AutoScan); err != nil {
			return Mount{}, err
		}
		m.AutoScan = *req.AutoScan
	}
	if req.ScanIntervalMin != nil {
		if err := validateAutoScanStoredInterval(*req.ScanIntervalMin); err != nil {
			return Mount{}, err
		}
		m.ScanIntervalMin = *req.ScanIntervalMin
	}
	if req.IgnoreDirs != nil {
		// Normalising here rather than at use keeps one canonical column: the scan walks
		// parse what the settings page wrote, and what they parse is what the page reads
		// back after a save.
		list, err := NormalizeIgnoreDirs(*req.IgnoreDirs)
		if err != nil {
			return Mount{}, err
		}
		m.IgnoreDirs = list
	}
	switch kind {
	case "local":
		p, err := s.localDirectoryNoLock(req.Path)
		if err != nil {
			return Mount{}, err
		}
		label := strings.TrimSpace(req.Share)
		if label == "" {
			label = filepath.Base(p)
			if label == string(filepath.Separator) || strings.ContainsAny(label, "/\\:") {
				label = "本地音乐"
			}
		}
		if strings.ContainsAny(label, "/\\\x00\r\n\t") {
			return Mount{}, fmt.Errorf("本地源名称包含非法字符")
		}
		m.Host, m.Share, m.Target = "localhost", label, p
		m.Username, m.Password, m.Domain, m.Version = "", "", "", ""
	case kindWebDAV:
		base, folder, mode, pin, err := normalizeRemote(req.BaseURL, req.RemotePath, req.TLSMode, req.CertPin)
		if err != nil {
			return Mount{}, err
		}
		remote := remoteMount(id, s.remoteDir(id), base, folder, mode, pin)
		// The scan fields were validated above and carry over unchanged: a remote source
		// is scheduled exactly like a share, which is the whole point of reusing mounts.
		remote.AutoScan, remote.ScanIntervalMin, remote.TextEncoding = m.AutoScan, m.ScanIntervalMin, encoding
		remote.IgnoreDirs = m.IgnoreDirs
		remote.Username = strings.TrimSpace(req.Username)
		sealed, cipher, err := s.sealCredential(id, req.Password)
		if err != nil {
			return Mount{}, err
		}
		remote.Password, remote.CredCipher = sealed, cipher
		m = remote
	case kindBaidu:
		// A Baidu source is configured via OAuth: the credential is the token JSON,
		// the host is the Baidu account name, and the remote path is the music folder.
		folder, ok := cleanRemotePath(req.RemotePath)
		if !ok {
			return Mount{}, configErrorf("音乐文件夹路径不合法")
		}
		bm := baiduMount(id, s.remoteDir(id), req.Host, folder)
		bm.AutoScan, bm.ScanIntervalMin, bm.TextEncoding = m.AutoScan, m.ScanIntervalMin, encoding
		bm.IgnoreDirs = m.IgnoreDirs
		sealed, cipher, err := s.sealCredential(id, req.Password)
		if err != nil {
			return Mount{}, err
		}
		bm.Password, bm.CredCipher = sealed, cipher
		m = bm
	case "smb":
		m.Host = strings.ToLower(strings.TrimSpace(m.Host))
		if p := strings.TrimSpace(req.Path); p != "" {
			// An explicitly named mount point means the share is mounted by the
			// system (fstab/automount) and the source only adopts it. Validated
			// against the live mount table; see sources_smb.go.
			if onWindows {
				return Mount{}, fmt.Errorf("Windows 上的 SMB 源直接访问 UNC 共享，不支持填写挂载点")
			}
			resolved, err := resolveSystemShare(p, m.Host, m.Share)
			if err != nil {
				return Mount{}, err
			}
			m.Target = resolved
		} else {
			m.Target = path.Join(s.mountRoot, id)
			if onWindows {
				m.Target = "//" + m.Host + "/" + m.Share
			}
		}
		if m.Version == "" {
			m.Version = mount.DefaultVersion
		}
		if err := m.spec().Validate(); err != nil {
			return Mount{}, err
		}
	default:
		return Mount{}, fmt.Errorf("不支持的源类型：%s", kind)
	}
	return m, nil
}

// UpdateMount replaces editable configuration. Empty passwords retain the old
// credential. The physical location is immutable for every source except a
// plain local folder: use a new source to move anything else, rather than
// silently reassigning existing track identities.
// A plain local folder may have its absolute directory corrected in place
// because a track's identity is the mount ID plus its path relative to that
// directory — pointing the source back at the right root (for example a
// mountpoint that moved) keeps the index, and the next scan reconciles it.
// USB-volume rows are local too, but their path is decided by the mount
// daemon, so they stay immutable. The one kind change UpdateMount accepts goes
// the same way: a local folder whose directory is a live kernel CIFS mount of
// the submitted host+share converts to an SMB source in place — same row, same
// relative paths, no re-ingest; converting to a system-managed mount point is
// validated against the mount table in sources_smb.go. A system-mounted SMB
// row may likewise have its mount point corrected in place when the submitted
// path is again the live kernel mount of that host+share.
// For local sources Share is an optional display name; an omitted Path is kept.
// The scan fields are the exception to the empty-value backfill: they are
// pointers, and omitting one leaves that source's schedule untouched. Editing
// them never needs an unmount, unlike SMB credentials.
func (s *Service) UpdateMount(id string, req AddMountRequest) (Mount, error) {
	if err := s.lockLifecycle(); err != nil {
		return Mount{}, err
	}
	defer s.sourceMu.Unlock()
	defer s.metadataMu.Unlock()
	old, err := s.GetMount(id)
	if err != nil {
		return Mount{}, err
	}
	if req.Kind == "" {
		req.Kind = old.Kind
	}
	// An empty password means "leave the credential alone" for every source type, and
	// for a remote one it must not be re-sealed either: the stored column already holds
	// ciphertext, and sealing it again would store the ciphertext of a ciphertext.
	keepCredential := req.Password == ""
	if keepCredential {
		req.Password = old.Password
	}
	if req.Kind == "local" && req.Path == "" {
		req.Path = old.Target
	}
	if req.Kind == kindWebDAV && strings.TrimSpace(req.BaseURL) == "" {
		req.BaseURL, req.RemotePath, req.TLSMode, req.CertPin = old.BaseURL, old.RemotePath, old.TLSMode, old.CertPin
	}
	if req.Kind == kindBaidu && req.Host == "" {
		req.Host, req.RemotePath = old.Host, old.RemotePath
	}
	if req.Kind == "smb" && req.Path == "" && old.Kind == "local" && !onWindows {
		// A local-to-SMB conversion keeps the row's own directory as the mount
		// point: backfilling it here lets configuredMount validate the existing
		// target against the live mount table for the claimed host+share.
		req.Path = old.Target
	}
	if req.TextEncoding == "" {
		req.TextEncoding = old.TextEncoding
	}
	// The two scan fields are optional pointers, not empty-string fields: an
	// omitted one keeps the stored setting (including an explicit "off"), and
	// only a submitted value changes it. Backfilling them here is what stops the
	// whole-object PATCH semantics from swallowing 0 as "not supplied".
	if req.AutoScan == nil {
		req.AutoScan = intRef(old.AutoScan)
	}
	if req.ScanIntervalMin == nil {
		req.ScanIntervalMin = intRef(old.ScanIntervalMin)
	}
	if req.IgnoreDirs == nil {
		req.IgnoreDirs = strRef(old.IgnoreDirs)
	}
	m, err := s.configuredMount(id, req)
	if err != nil {
		return Mount{}, err
	}
	// The one location change UpdateMount accepts: repairing the absolute
	// directory of a plain local source. configuredMount has already resolved
	// and permission-checked the new path, so this branch only decides whether
	// the row may follow it. Volume-backed rows are excluded: their target is
	// owned by the USB mount daemon and re-pointing one by hand would desync
	// it from the UUID the watcher matches on.
	localMove := old.Kind == "local" && m.Kind == "local" && old.VolumeUUID == "" && !sameSource(old, m)
	// The one kind change it accepts: the local row's own directory is (and
	// stays) a system CIFS mount of the submitted host+share, so relabeling it
	// as an SMB source describes the same storage without touching the index.
	smbConvert := old.Kind == "local" && old.VolumeUUID == "" && m.Kind == "smb" && s.usesSystemMount(m)
	// A system-mounted SMB row can also have its mount point corrected in
	// place: configuredMount resolved the submitted path through
	// resolveSystemShare, so it is the live kernel mount of the same
	// host+share and the index keeps describing the very same files.
	smbMove := old.Kind == "smb" && m.Kind == "smb" && s.usesSystemMount(old) && s.usesSystemMount(m) &&
		filepath.Clean(old.Target) != filepath.Clean(m.Target)
	if !sameSource(old, m) && !localMove && !smbConvert && !smbMove {
		return Mount{}, fmt.Errorf("修改源类型或实际位置请添加新音乐源")
	}
	// Credentials only matter for a mount this service creates; a system mount
	// is managed by fstab, so editing an external row never needs an unmount.
	if m.Kind == "smb" && !smbConvert && !s.usesSystemMount(old) && old.Status == StatusMounted &&
		(m.Username != old.Username || m.Password != old.Password || m.Domain != old.Domain || m.Version != old.Version || m.Writable != old.Writable) {
		return Mount{}, fmt.Errorf("请先卸载再修改 SMB 凭据或选项")
	}
	if m.Kind == kindWebDAV && keepCredential {
		m.Password, m.CredCipher = old.Password, old.CredCipher
	}
	if m.Kind == kindBaidu && keepCredential {
		m.Password, m.CredCipher = old.Password, old.CredCipher
	}
	// The editable columns are one UPDATE. target, root_path and kind join the
	// set list only for the two sanctioned in-place moves, so every other edit
	// keeps writing the same columns it always has; root_path is mirrored only
	// when the row carried one, matching the migration rule that an empty
	// root_path means "the library layer fills it at use".
	set := `host=?,share=?,username=?,password=?,domain=?,version=?,text_encoding=?,writable=?,auto_scan=?,scan_interval_min=?,ignore_dirs=?,base_url=?,remote_path=?,tls_mode=?,cert_pin=?,cred_cipher=?`
	args := []any{m.Host, m.Share, m.Username, m.Password, m.Domain, m.Version, m.TextEncoding, boolInt(m.Writable),
		m.AutoScan, m.ScanIntervalMin, m.IgnoreDirs, m.BaseURL, m.RemotePath, m.TLSMode, m.CertPin, m.CredCipher}
	if localMove || smbConvert || smbMove {
		set += `,target=?`
		args = append(args, m.Target)
		if old.RootPath != "" {
			set += `,root_path=?`
			args = append(args, m.Target)
		}
	}
	if smbConvert {
		set += `,kind=?`
		args = append(args, m.Kind)
	}
	args = append(args, id)
	_, err = s.db.Exec(`UPDATE mounts SET `+set+` WHERE id=?`, args...)
	if err != nil {
		return Mount{}, err
	}
	if localMove {
		// The old location's mounted/unmounted verdict says nothing about the
		// new one; start from unmounted so Mount re-validates and the next scan
		// or scheduled pass picks the source up against the repaired path.
		s.setStatus(id, StatusUnmounted, "", 0)
	}
	if smbConvert || smbMove {
		// resolveSystemShare already proved the kernel mount backs this
		// host+share at this directory, so the row carries on mounted.
		s.setStatus(id, StatusMounted, "", time.Now().Unix())
	}
	// The scheduler reads the mount rows itself, so a saved change only needs the
	// loop woken to be timed against the new interval — plus an abort when the
	// source it is walking right now was just turned off.
	if m.AutoScan != old.AutoScan || m.ScanIntervalMin != old.ScanIntervalMin {
		s.NotifyMountScanChange(id, m.AutoScan != AutoScanOff)
	}
	// The folders page renders the share name out of the mounts table, and its
	// durable snapshots key on it, so any saved edit moves the generation.
	s.BumpLibraryGeneration()
	return s.GetMount(id)
}

// TestMount tests directory readability without mounting/unmounting or changing
// state. Local sources can be tested while unmounted; SMB must already be mounted
// so testing cannot disrupt a shared system session or production mount.
//
// A remote source is the third case: there is no system session to disturb, so a test
// runs against the server directly and works unmounted. That is what lets the settings
// page verify a saved source after the password on the cloud side changed.
func (s *Service) TestMount(ctx context.Context, id string) (Mount, error) {
	// The probe runs over the network; queueing behind it (or a scan commit) with
	// a blocking lock is what made mount management look frozen. Same fast-fail
	// contract as the lifecycle operations.
	if !s.sourceMu.TryLock() {
		return Mount{}, ErrLibraryBusy
	}
	defer s.sourceMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Mount{}, err
	}
	m, err := s.GetMount(id)
	if err != nil {
		return m, err
	}
	if m.Kind == kindWebDAV {
		if err := s.probeRemote(ctx, m); err != nil {
			return m, err
		}
		return m, ctx.Err()
	}
	if m.Kind == kindBaidu {
		if err := s.probeBaidu(ctx, m); err != nil {
			return m, err
		}
		return m, ctx.Err()
	}
	if m.Kind != "local" && m.Status != StatusMounted {
		return m, ErrNotMounted
	}
	p, err := s.localDirectoryNoLock(m.Target)
	if err != nil {
		return m, err
	}
	f, err := os.Open(p)
	if err != nil {
		return m, err
	}
	defer f.Close()
	_, err = f.ReadDir(1)
	if err != nil && err != io.EOF {
		return m, err
	}
	return m, ctx.Err()
}
