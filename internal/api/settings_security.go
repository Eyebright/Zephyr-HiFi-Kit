package api

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"hifihub/server/internal/domain"
	"hifihub/server/internal/secure"
	"hifihub/server/internal/zatserver"
)

// SetConsoleTLS records the leaf the HTTPS listener is actually serving so the
// console and the CLI can show the fingerprint a user compares against the
// browser warning. Only the public half is handed over; the key stays in the
// secure package and on disk.
func (a *API) SetConsoleTLS(cert *secure.Certificate) {
	if a == nil || a.admin == nil {
		return
	}
	a.admin.mu.Lock()
	a.admin.console = cert
	a.admin.mu.Unlock()
}

// consoleCertificate returns the leaf this process is serving, or nil when HTTPS
// never came up and the administrator context is loopback-only.
func (a *API) consoleCertificate() *secure.Certificate {
	if a == nil || a.admin == nil {
		return nil
	}
	a.admin.mu.Lock()
	defer a.admin.mu.Unlock()
	return a.admin.console
}

// settingsTLS serves the certificate facts an operator needs to trust the console
// from another machine. It is deliberately metadata-only: no key material, and no
// PEM either, since the file is already readable on the host and a browser can
// download it from the TLS handshake itself.
func (a *API) settingsTLS(w http.ResponseWriter, r *http.Request) {
	cert := a.consoleCertificate()
	if cert == nil || cert.TLS.Leaf == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "settings_tls_unavailable", "本机未启用 HTTPS 控制台，请使用 localhost 或 CLI")
		return
	}
	now := time.Now()
	if a.admin != nil {
		a.admin.mu.Lock()
		now = a.admin.now()
		a.admin.mu.Unlock()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":       true,
		"source":        cert.Source,
		"self_signed":   cert.SelfSigned,
		"fingerprint":   cert.Fingerprint,
		"not_before":    cert.NotBefore.Format(time.RFC3339),
		"not_after":     cert.NotAfter.Format(time.RFC3339),
		"expiring_soon": cert.ExpiringSoon(now),
		"sans":          secure.SortedNames(cert.SANs()),
		// Live URLs are the https addresses this host answers on right now. The
		// SAN set is frozen at issuance, so after the machine's LAN address moves
		// this — not the certificate — is what tells the console where the
		// server actually is.
		"live_urls":     a.consoleLiveURLs(),
		"https_addr":    a.cfg.HTTPSAddr,
		"redirect":      a.httpsRedirectAvailable() && a.HTTPSRedirectEnabled(),
		// The two gates that decide what a cleartext LAN request may do: whether
		// playback needs an approved pairing, and whether management answers off
		// the host without TLS. Both are live switches (settings_access.go). The
		// third says whether that network doubles as the operator, password-free.
		"play_pairing": a.pairingRequired(),
		"admin_http":   a.accessSnapshot().AdminHTTP,
		"lan_admin":    a.cfg.LANAdmin,
	})
}

// consoleLiveURLs builds the https URLs for the addresses this host currently
// answers on (LANAddresses: IPv4 first, loopback and link-local excluded). It
// follows an address change without reissuing the certificate; the port comes
// from the console listen address, and an unparseable one yields nothing.
func (a *API) consoleLiveURLs() []string {
	out := []string{}
	_, port, err := net.SplitHostPort(a.cfg.HTTPSAddr)
	if err != nil {
		return out
	}
	for _, ip := range secure.LANAddresses() {
		if port == "443" {
			out = append(out, "https://"+ip.String())
			continue
		}
		out = append(out, "https://"+net.JoinHostPort(ip.String(), port))
	}
	return out
}

// settingsZAT reports how the audio transport is secured. That is a different question
// from how the console is secured: the ZAT source has its own listener, its own leaf and
// its own policy, and the answer stays useful on a server that never enabled HTTPS —
// which is exactly why this is not folded into settingsTLS and its 503.
//
// The per-node tally is the operator's real question ("did every terminal actually
// upgrade?"), and it comes from what each HELLO arrived as, not from what the terminal
// was told to do.
func (a *API) settingsZAT(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "settings_zat_unavailable", "本机未启用 ZAT 音频源")
		return
	}
	nodes := map[string]int{"tls": 0, "plain": 0, "unsupported": 0, "unknown": 0}
	total := 0
	if ns, err := a.nodes.List(); err == nil {
		for _, n := range ns {
			if n.Local {
				continue // the in-process sink has no transport to report
			}
			total++
			switch n.ZATTLSMode {
			case zatserver.TransportEncrypted:
				nodes["tls"]++
			case zatserver.TransportPlaintext:
				nodes["plain"]++
			case zatserver.TransportUnsupported:
				nodes["unsupported"]++
			default:
				nodes["unknown"]++
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"policy":       a.zat.TLSPolicy(),
		"spki":         a.zat.TLSPin(),
		"addr":         a.cfg.ZATAddr,
		"node_total":   total,
		"node_transit": nodes,
	})
}

// settingsReadPasswordChange takes the optional old password. A CLI on the control
// socket has no password to offer, which is the point of that channel; every other
// transport must prove knowledge of the current credential first.
func settingsReadPasswordChange(w http.ResponseWriter, r *http.Request) (current, next string, bypass bool, ok bool) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		Password        string `json:"password"`
	}
	if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 8192), &req); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "settings_password_invalid", "请求体须为包含 password 的 JSON")
		return "", "", false, false
	}
	if !validSettingsPassword(req.Password) {
		writeErrorCode(w, http.StatusBadRequest, "settings_password_invalid", "新密码须为至少12个字符，最多1024字节")
		return "", "", false, false
	}
	if !fromLocalChannel(r) {
		if req.CurrentPassword == "" {
			writeErrorCode(w, http.StatusBadRequest, "settings_current_password_required", "需要提供当前密码；仅本机控制套接字可以跳过")
			return "", "", false, false
		}
		return req.CurrentPassword, req.Password, false, true
	}
	return req.CurrentPassword, req.Password, req.CurrentPassword == "", true
}

// writeSettingsPassword replaces the credential file atomically. The write goes
// through a temp file with the final mode, is synced, then renamed, so a crash
// leaves either the old or the new secret and never a truncated one.
func writeSettingsPassword(dataDir string, p settingsPassword) error {
	if dataDir == "" {
		return errors.New("api: data directory required")
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	path := filepath.Join(dataDir, "settings-admin.json")
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	cleanup := func() {
		f.Close()
		_ = os.Remove(tmp)
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// Umask cannot be trusted to have produced 0600 on every filesystem, and the
	// rename must not widen access to a credential file.
	if err := os.Chmod(tmp, 0600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// Flushing the directory is the only way to know the rename itself survived a
	// crash. Windows has no directory fsync, and a failed durability flush must
	// never delete the credential that is already in place.
	if runtime.GOOS != "windows" {
		if d, err := os.Open(dataDir); err == nil {
			_ = d.Sync()
			_ = d.Close()
		}
	}
	return nil
}

// changeSettingsAdmin rotates the single administrator credential. Every other
// session is dropped: a password change is how a user reacts to a suspected
// leak, and a live token minted under the old secret must not survive it.
func (a *API) changeSettingsAdmin(w http.ResponseWriter, r *http.Request) {
	current, next, bypass, ok := settingsReadPasswordChange(w, r)
	if !ok {
		return
	}
	s := a.admin
	if s == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "settings_data_dir_required", "请先配置数据目录")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.configured || s.unavailable {
		writeErrorCode(w, http.StatusConflict, "settings_admin_unavailable", "管理员尚未初始化或不可用")
		return
	}
	if s.now().Before(s.nextAttempt) {
		w.Header().Set("Retry-After", "60")
		writeErrorCode(w, http.StatusTooManyRequests, "settings_login_rate_limited", "尝试过多，请稍后再试")
		return
	}
	if !bypass {
		derived, err := pbkdf2.Key(sha256.New, current, s.password.Salt, s.password.Iterations, 32)
		if err != nil || subtle.ConstantTimeCompare(derived, s.password.Hash) != 1 {
			s.failures++
			delay := time.Second << min(s.failures-1, 6)
			s.nextAttempt = s.now().Add(delay)
			writeErrorCode(w, http.StatusUnauthorized, "settings_password_incorrect", "当前密码不正确")
			return
		}
	}
	p, err := deriveSettingsPassword(next)
	if err != nil {
		writeErrorCode(w, http.StatusInternalServerError, "settings_password_hash_failed", "无法生成新的凭据")
		return
	}
	if err := writeSettingsPassword(s.dataDir, p); err != nil {
		writeErrorCode(w, http.StatusInternalServerError, "settings_password_save_failed", "无法保存新密码，原密码仍然有效")
		return
	}
	keep, _ := settingsSessionDigest(r)
	s.password, s.failures, s.nextAttempt = p, 0, time.Time{}
	dropped := s.dropSessionsExcept(keep)
	if bypass {
		// Skipping the old password is only reachable from the control socket, and
		// it is the one administrator action worth calling out on its own.
		a.auditLocalReset(clientIP(r))
	}
	writeJSON(w, http.StatusOK, map[string]any{"changed": true, "sessions_revoked": dropped})
}

// auditLocalReset records the bypass itself. The mutation middleware already logs
// the POST, but not the fact that the previous password was never presented.
func (a *API) auditLocalReset(ip string) {
	if a.aud == nil {
		return
	}
	if err := a.aud.Write(domain.Audit{Actor: "admin", IP: ip, Action: "reset", Target: "settings-admin",
		Detail: "password replaced over the on-host control socket without the previous password", Result: "ok"}); err != nil {
		slog.Warn("audit password reset", "err", err)
	}
}
