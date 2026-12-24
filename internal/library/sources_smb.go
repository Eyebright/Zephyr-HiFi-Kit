package library

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"hifihub/server/internal/mount"
)

// onWindows is the test seam around the OS the service runs on: an SMB source is
// reached over a UNC path on Windows and over a kernel mount point everywhere
// else. Production behaviour is runtime.GOOS itself.
var onWindows = runtime.GOOS == "windows"

// System-managed SMB mount points.
//
// An SMB source normally owns its kernel mount: the backend writes a transient
// credentials file, runs mount.cifs under mountRoot/<id> and removes the mount
// again on unmount. That needs root — an unprivileged service user may only
// mount fstab-declared entries. When the share is already mounted by the system,
// which is exactly how many long-running setups expose their NAS (an fstab entry
// or a systemd automount unit), the source can instead adopt that mount point:
// the row keeps host+share as its identity, Mount() verifies the kernel mount
// instead of creating one, and Unmount/Delete never release a system-owned
// mount. The scanner and the decoder see plain files either way, and because a
// track's identity is the mount ID plus the relative path, an existing local
// folder can be converted in place without re-ingesting the library.

// procMountsPath is the test seam for the kernel mount table, like scanProbe.
var procMountsPath = "/proc/mounts"

// normalizeUNC renders the device string the kernel records for a CIFS mount.
// Share names are case-insensitive in SMB, and /proc/mounts is compared
// lowercased, so the whole device is folded here.
func normalizeUNC(host, share string) string {
	return "//" + strings.ToLower(strings.TrimSpace(host)) + "/" + strings.ToLower(strings.Trim(strings.TrimSpace(share), `/\`))
}

// cifsMountTable maps every current cifs/smbfs mount point to its lowercase UNC
// device. On hosts without /proc/mounts the table is simply empty.
func cifsMountTable() (map[string]string, error) {
	data, err := os.ReadFile(procMountsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	out := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || (f[2] != "cifs" && f[2] != "smbfs" && f[2] != "smb3") {
			continue
		}
		mp := filepath.Clean(unescapeMountField(f[1]))
		out[mp] = strings.ToLower(unescapeMountField(f[0]))
	}
	return out, nil
}

// unescapeMountField decodes the octal escapes /proc/mounts uses for spaces and
// tabs, the same convention the USB volume cold-start reader handles.
func unescapeMountField(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, `\040`, " "), `\011`, "\t")
}

// externalMountMatches reports whether target is right now a kernel CIFS mount
// whose device is the UNC for host/share.
func externalMountMatches(target, host, share string) (bool, error) {
	table, err := cifsMountTable()
	if err != nil {
		return false, err
	}
	dev, ok := table[filepath.Clean(target)]
	return ok && dev == normalizeUNC(host, share), nil
}

// resolveSystemShare validates a system-managed mount point for an SMB source.
// It must be an existing absolute directory that is currently a CIFS mount of
// exactly this host and share, so adopting a path can never point the scanner
// at unrelated local files or some other network location.
func resolveSystemShare(p, host, share string) (string, error) {
	if !filepath.IsAbs(p) || strings.ContainsAny(p, "\x00\r\n\t") {
		return "", fmt.Errorf("SMB 挂载点必须是服务端绝对目录")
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
		return "", fmt.Errorf("SMB 挂载点不是目录")
	}
	ok, err := externalMountMatches(real, host, share)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("该目录当前不是 %s 的系统挂载点，无法作为外部管理的 SMB 源", normalizeUNC(host, share))
	}
	return real, nil
}

// usesSystemMount reports whether a stored SMB row lives on a mount point the
// service neither creates nor removes: not a Windows UNC passthrough, and
// outside the managed mountRoot where the backend's own mounts live. A wrong
// classification would only change who performs the mount — Mount() re-verifies
// the kernel entry either way — so this stays deliberately structural.
func (s *Service) usesSystemMount(m Mount) bool {
	if m.Kind != "smb" || mount.IsUNC(m.Target) {
		return false
	}
	root := filepath.Clean(s.mountRoot)
	target := filepath.Clean(m.Target)
	if root == "" || root == "." || target == root {
		return false
	}
	return !strings.HasPrefix(target, root+string(filepath.Separator))
}
