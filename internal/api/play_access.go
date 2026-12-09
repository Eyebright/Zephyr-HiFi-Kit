package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"hifihub/server/internal/config"
)

const (
	playCookie     = "zephyr_play_session"
	pairCookie     = "zephyr_play_pair"
	playGrantsFile = "play-grants.json"

	playGrantTTL   = 180 * 24 * time.Hour
	playPairTTL    = 10 * time.Minute
	maxPlayGrants  = 32
	maxPlayPairs   = 16
	maxPlayFileLen = 128 << 10
	playTouchSlack = time.Hour
)

// A play grant is a long-lived, playback-only credential. Only its SHA-256
// digest is persisted; the pairing state that mints it is memory-only so no
// usable token ever reaches disk in cleartext.
type playGrant struct {
	ID        string `json:"id"`
	TokenHash []byte `json:"token_hash"`
	Label     string `json:"label"`
	IP        string `json:"ip"`
	Agent     string `json:"agent"`
	CreatedAt int64  `json:"created_at"`
	LastUsed  int64  `json:"last_used_at"`
}

type playPairing struct {
	id        string
	code      string
	secret    string
	token     string
	ip        string
	agent     string
	label     string
	createdAt time.Time
	expiresAt time.Time
	approved  bool
	delivered bool
}

type playVault struct {
	mu      sync.Mutex
	dataDir string
	now     func() time.Time

	grants    []playGrant
	pairings  []*playPairing
	corrupt   bool
	lastSweep time.Time
	onChange  func()
}

func newPlayVault(cfg config.Config) *playVault {
	v := &playVault{dataDir: cfg.DataDir, now: time.Now}
	if strings.TrimSpace(cfg.DataDir) == "" {
		return v
	}
	path := filepath.Join(cfg.DataDir, playGrantsFile)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return v
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPlayFileLen ||
		(runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		v.corrupt = true
		return v
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		v.corrupt = true
		return v
	}
	var doc struct {
		Version int         `json:"version"`
		Grants  []playGrant `json:"grants"`
	}
	if err = json.Unmarshal(raw, &doc); err != nil || doc.Version != 1 {
		v.corrupt = true
		return v
	}
	for _, g := range doc.Grants {
		if len(g.TokenHash) != sha256.Size || strings.TrimSpace(g.ID) == "" {
			v.corrupt = true
			v.grants = nil
			return v
		}
	}
	v.grants = doc.Grants
	return v
}

func (v *playVault) available() bool {
	return v != nil && strings.TrimSpace(v.dataDir) != "" && !v.corrupt
}

// save persists grants; the caller holds v.mu. A corrupt file is never
// silently rewritten, or a damaged credential store would look healthy.
func (v *playVault) save() error {
	if v.corrupt {
		return errors.New("play grant store is unavailable")
	}
	doc := struct {
		Version int         `json:"version"`
		Grants  []playGrant `json:"grants"`
	}{Version: 1, Grants: v.grants}
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(v.dataDir, 0700); err != nil {
		return err
	}
	path := filepath.Join(v.dataDir, playGrantsFile)
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		_ = os.Remove(tmp)
		return errors.Join(err, closeErr)
	}
	return os.Rename(tmp, path)
}

func randomPlaySecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func playTokenDigest(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// sweep drops pairings that expired or were already consumed. Grants are
// expired lazily on use, so a device that has not been seen for a long while
// still shows up in the administrator's list until it is revoked by hand.
func (v *playVault) sweep(now time.Time) {
	if now.Sub(v.lastSweep) < time.Minute {
		return
	}
	v.lastSweep = now
	kept := v.pairings[:0]
	changed := false
	for _, p := range v.pairings {
		if now.After(p.expiresAt) || (p.approved && p.delivered) {
			changed = changed || !p.approved
			continue
		}
		kept = append(kept, p)
	}
	v.pairings = kept
	if changed {
		v.changed()
	}
}

func (v *playVault) changed() {
	if v.onChange != nil {
		v.onChange()
	}
}

func playLabel(agent string) string {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return ""
	}
	if len(agent) > 120 {
		agent = agent[:120]
	}
	var b strings.Builder
	for _, r := range agent {
		if r < 0x20 || r == 0x7f {
			b.WriteRune(' ')
			continue
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func (v *playVault) newPairing(ip, agent string) (*playPairing, error) {
	secret, err := randomPlaySecret()
	if err != nil {
		return nil, err
	}
	token, err := randomPlaySecret()
	if err != nil {
		return nil, err
	}
	codeBytes := make([]byte, 3)
	if _, err = rand.Read(codeBytes); err != nil {
		return nil, err
	}
	codeDigits := fmt.Sprintf("%06d", (int(codeBytes[0])<<16|int(codeBytes[1])<<8|int(codeBytes[2]))%1000000)
	now := v.now()
	return &playPairing{
		id:        fmt.Sprintf("pair-%d-%s", now.Unix(), codeDigits),
		code:      codeDigits,
		secret:    secret,
		token:     token,
		ip:        ip,
		agent:     agent,
		label:     playLabel(agent),
		createdAt: now,
		expiresAt: now.Add(playPairTTL),
	}, nil
}

func (v *playVault) pairingBySecret(secret string) *playPairing {
	digest := playTokenDigest(secret)
	for _, p := range v.pairings {
		if subtle.ConstantTimeCompare(playTokenDigest(p.secret), digest) == 1 {
			return p
		}
	}
	return nil
}

// approveByCode consumes the pending request whose code matches and returns the
// grant plus the one-time play secret for the requesting device.
func (v *playVault) approveByCode(code string) (playGrant, string, error) {
	if !v.available() {
		return playGrant{}, "", errors.New("play authorization store unavailable")
	}
	code = strings.TrimSpace(code)
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	v.sweep(now)
	var match *playPairing
	for _, p := range v.pairings {
		if p.approved || v.now().After(p.expiresAt) {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(p.code), []byte(code)) == 1 {
			match = p
			break
		}
	}
	if match == nil {
		return playGrant{}, "", errors.New("no pending pairing matches that code")
	}
	digest := playTokenDigest(match.token)
	for _, g := range v.grants {
		if subtle.ConstantTimeCompare(g.TokenHash, digest) == 1 {
			return playGrant{}, "", errors.New("play grant already exists")
		}
	}
	grant := playGrant{
		ID:        fmt.Sprintf("play-%d", now.UnixNano()),
		TokenHash: digest,
		Label:     match.label,
		IP:        match.ip,
		Agent:     match.agent,
		CreatedAt: now.Unix(),
		LastUsed:  now.Unix(),
	}
	v.grants = append(v.grants, grant)
	if len(v.grants) > maxPlayGrants {
		v.grants = v.grants[len(v.grants)-maxPlayGrants:]
	}
	match.approved = true
	if err := v.save(); err != nil {
		match.approved = false
		v.grants = v.grants[:len(v.grants)-1]
		return playGrant{}, "", err
	}
	v.changed()
	return grant, match.token, nil
}

func (v *playVault) denyPairing(id string) bool {
	if !v.available() {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for i, p := range v.pairings {
		if p.id == id && !p.approved {
			v.pairings = append(v.pairings[:i], v.pairings[i+1:]...)
			v.changed()
			return true
		}
	}
	return false
}

func (v *playVault) revokeGrant(id string) bool {
	if !v.available() {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for i, g := range v.grants {
		if g.ID == id {
			v.grants = append(v.grants[:i], v.grants[i+1:]...)
			v.changed()
			if os.Getenv("HIFIHUB_DEBUG_SESSION") != "" {
				log.Printf("[DEBUG] play grant revoked: id=%s remaining_grants=%d", id, len(v.grants))
			}
			return v.save() == nil
		}
	}
	if os.Getenv("HIFIHUB_DEBUG_SESSION") != "" {
		log.Printf("[DEBUG] play grant revoke FAILED: id=%s not_found grants_total=%d", id, len(v.grants))
	}
	return false
}

func (v *playVault) renameGrant(id, label string) bool {
	if !v.available() {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for i, g := range v.grants {
		if g.ID == id {
			label = playLabel(label)
			if g.Label == label {
				return true
			}
			v.grants[i].Label = label
			v.changed()
			return v.save() == nil
		}
	}
	return false
}

// match resolves a play cookie to a live grant and records the touch. Writes are
// throttled so the one-second player bar poll cannot hammer the disk.
func (v *playVault) match(secret string) bool {
	if !v.available() || secret == "" {
		return false
	}
	digest := playTokenDigest(secret)
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	for i, g := range v.grants {
		if subtle.ConstantTimeCompare(g.TokenHash, digest) != 1 {
			continue
		}
		if g.CreatedAt == 0 || now.Unix()-g.CreatedAt > int64(playGrantTTL.Seconds()) {
			v.grants = append(v.grants[:i], v.grants[i+1:]...)
			v.changed()
			_ = v.save()
			return false
		}
		if now.Unix()-g.LastUsed > int64(playTouchSlack.Seconds()) {
			v.grants[i].LastUsed = now.Unix()
			_ = v.save()
		}
		if os.Getenv("HIFIHUB_DEBUG_SESSION") != "" {
			log.Printf("[DEBUG] play grant matched: id=%s grants_total=%d", g.ID, len(v.grants))
		}
		return true
	}
	if os.Getenv("HIFIHUB_DEBUG_SESSION") != "" {
		log.Printf("[DEBUG] play grant NOT matched: secret_len=%d grants_total=%d", len(secret), len(v.grants))
	}
	return false
}

type playGrantView struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	IP        string `json:"ip"`
	CreatedAt int64  `json:"created_at"`
	LastUsed  int64  `json:"last_used_at"`
}

type playPairingView struct {
	ID        string `json:"id"`
	IP        string `json:"ip"`
	Label     string `json:"label"`
	CreatedAt int64  `json:"created_at"`
	ExpiresAt int64  `json:"expires_at"`
}

func (v *playVault) views() ([]playGrantView, []playPairingView) {
	var grants []playGrantView
	var pairs []playPairingView
	if v == nil {
		return grants, pairs
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	v.sweep(now)
	for _, g := range v.grants {
		grants = append(grants, playGrantView{ID: g.ID, Label: g.Label, IP: g.IP, CreatedAt: g.CreatedAt, LastUsed: g.LastUsed})
	}
	for _, p := range v.pairings {
		if p.approved || now.After(p.expiresAt) {
			continue
		}
		pairs = append(pairs, playPairingView{ID: p.id, IP: p.ip, Label: p.label, CreatedAt: p.createdAt.Unix(), ExpiresAt: p.expiresAt.Unix()})
	}
	return grants, pairs
}

func (v *playVault) pendingCount(ip string) int {
	n := 0
	for _, p := range v.pairings {
		if p.ip == ip && !p.approved && v.now().Before(p.expiresAt) {
			n++
		}
	}
	return n
}

// --- request tiers ---

const (
	scopeNone = iota
	scopePlay
	scopeAdmin
)

// sameOriginRequest checks the transport-independent part of both tiers: the
// Host authority, Sec-Fetch-Site and any Origin header. Only the transport
// requirement differs between them: administrators must be on HTTPS or loopback,
// while a play session is by design usable from a LAN phone over cleartext HTTP.
// Each tier states its own body-type rule afterwards, because the administrator
// surface has one multipart exception (artifact upload) the play tier inherits.
// singleHeaderValue returns the one value a well-formed request may carry for a
// security-relevant header. Repeats only come from a hand-built request, and
// Header.Get would validate the first of them and ignore the rest.
func singleHeaderValue(r *http.Request, key string) (string, bool) {
	v := r.Header.Values(key)
	if len(v) > 1 {
		return "", false
	}
	if len(v) == 0 {
		return "", true
	}
	return v[0], true
}

func sameOriginRequest(w http.ResponseWriter, r *http.Request, mutation bool) bool {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host, ok := settingsAuthority(r.Host, scheme)
	origin, uniqueOrigin := singleHeaderValue(r, "Origin")
	site, uniqueSite := singleHeaderValue(r, "Sec-Fetch-Site")
	if !uniqueOrigin {
		writeErrorCode(w, http.StatusForbidden, "settings_cross_origin_denied", "不允许跨源请求")
		return false
	}
	if !uniqueSite || (site != "" && site != "same-origin" && site != "none") {
		writeErrorCode(w, http.StatusForbidden, "settings_cross_site_denied", "不允许跨站请求")
		return false
	}
	if !ok || (mutation && origin == "") {
		writeErrorCode(w, http.StatusForbidden, "settings_same_origin_required", "需要同源请求")
		return false
	}
	if origin != "" {
		u, err := parseOrigin(origin)
		if err != nil || u.Scheme != scheme || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			writeErrorCode(w, http.StatusForbidden, "settings_cross_origin_denied", "不允许跨源请求")
			return false
		}
		o, valid := settingsAuthority(u.Host, u.Scheme)
		if !valid || o != host {
			writeErrorCode(w, http.StatusForbidden, "settings_cross_origin_denied", "不允许跨源请求")
			return false
		}
	}
	return true
}

func (a *API) requestScope(r *http.Request) int {
	if a.administrator(r) {
		return scopeAdmin
	}
	if a.play != nil && a.play.match(pairOrPlayCookie(r)) {
		return scopePlay
	}
	// The server host is the operator's own machine, so playback starts working
	// before any cookie exists: a cold console and the local MCP plugin both read
	// play endpoints before the session call that issues the loopback session.
	if settingsLocalRequest(r) {
		return scopePlay
	}
	// Pairing is a live switch: the environment seeds it and the console can move it
	// without a restart. With the gate off, a request that already cleared the play
	// tier's origin checks may act on playback from any local address, which is the
	// home-LAN behaviour expected out of the box. With it on, only an approved
	// pairing or play cookie reaches this tier from another machine.
	if !a.pairingRequired() && settingsLANRequest(r) {
		return scopePlay
	}
	return scopeNone
}

// validPlayCookie distinguishes the grant cookie from the pairing cookie: only
// the former authorizes playback endpoints.
func pairOrPlayCookie(r *http.Request) string {
	if c, err := r.Cookie(playCookie); err == nil {
		return c.Value
	}
	return ""
}

func (a *API) requirePlayScope(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		mutation := r.Method != http.MethodGet && r.Method != http.MethodHead
		if !playRequestAllowed(w, r, mutation) {
			return
		}
		switch a.requestScope(r) {
		case scopeAdmin, scopePlay:
			next(w, r)
		default:
			writeErrorCode(w, http.StatusUnauthorized, "play_pairing_required", "需要播放授权：请在手机或平板上申请配对，并由已登录的管理员批准一次")
		}
	}
}

// playRequestAllowed is the play tier's gate: same origin, and every mutation a
// JSON document. Unlike the admin tier it has no multipart exception, and unlike
// it a cleartext LAN request is allowed by design.
func playRequestAllowed(w http.ResponseWriter, r *http.Request, mutation bool) bool {
	w.Header().Set("Cache-Control", "no-store")
	if !sameOriginRequest(w, r, mutation) {
		return false
	}
	if mutation {
		if mediaType, _, err := parseContentType(r); err != nil || mediaType != "application/json" {
			writeErrorCode(w, http.StatusUnsupportedMediaType, "settings_json_required", "需要 application/json")
			return false
		}
	}
	return true
}

func playSetCookie(w http.ResponseWriter, r *http.Request, name, token string, ttl time.Duration) {
	c := &http.Cookie{Name: name, Value: token, Path: "/api/v1", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, Expires: time.Now().Add(ttl), MaxAge: int(ttl.Seconds())}
	if token == "" {
		c.MaxAge = -1
		c.Expires = time.Unix(1, 0)
	}
	http.SetCookie(w, c)
}

// --- handlers ---

// requestPlayPairing is reachable from any LAN client: it only records a
// pending request and hands the caller a short-lived pairing cookie. Minting an
// actual grant requires an authenticated administrator session, from whichever
// device the operator happens to have the console open on.
func (a *API) requestPlayPairing(w http.ResponseWriter, r *http.Request) {
	if !playRequestAllowed(w, r, true) {
		return
	}
	if !a.play.available() {
		writeErrorCode(w, http.StatusServiceUnavailable, "play_pairing_unavailable", "播放授权不可用，请先完成服务端初始设置")
		return
	}
	v := a.play
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	v.sweep(now)
	ip := clientIP(r)
	if net.ParseIP(ip) == nil || !v.available() {
		writeErrorCode(w, http.StatusServiceUnavailable, "play_pairing_unavailable", "播放授权不可用，请先完成服务端初始设置")
		return
	}
	if v.pendingCount(ip) >= 2 {
		w.Header().Set("Retry-After", "600")
		writeErrorCode(w, http.StatusTooManyRequests, "play_pair_rate_limited", "待批准的配对请求过多，请稍后再试")
		return
	}
	p, err := v.newPairing(ip, r.UserAgent())
	if err != nil {
		writeErrorCode(w, http.StatusInternalServerError, "play_pair_failed", "无法创建配对请求")
		return
	}
	v.pairings = append(v.pairings, p)
	v.changed()
	playSetCookie(w, r, pairCookie, p.secret, playPairTTL)
	writeJSON(w, http.StatusCreated, map[string]any{"code": p.code, "expires_at": p.expiresAt.Unix(), "approved": false})
}

// pollPlayPairing reports the state of this device's request and, once the
// local administrator approves, installs the durable play session cookie.
func (a *API) pollPlayPairing(w http.ResponseWriter, r *http.Request) {
	if !playRequestAllowed(w, r, false) {
		return
	}
	c, err := r.Cookie(pairCookie)
	if err != nil || !a.play.available() {
		writeJSON(w, http.StatusOK, map[string]any{"state": "none"})
		return
	}
	v := a.play
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	v.sweep(now)
	p := v.pairingBySecret(c.Value)
	switch {
	case p == nil:
		playSetCookie(w, r, pairCookie, "", 0)
		writeJSON(w, http.StatusOK, map[string]any{"state": "expired"})
	case now.After(p.expiresAt):
		playSetCookie(w, r, pairCookie, "", 0)
		writeJSON(w, http.StatusOK, map[string]any{"state": "expired"})
	case !p.approved:
		writeJSON(w, http.StatusOK, map[string]any{"state": "pending", "expires_at": p.expiresAt.Unix()})
	case !p.delivered:
		p.delivered = true
		playSetCookie(w, r, pairCookie, "", 0)
		playSetCookie(w, r, playCookie, p.token, playGrantTTL)
		writeJSON(w, http.StatusOK, map[string]any{"state": "granted"})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"state": "granted"})
	}
}

func (a *API) cancelPlayPairing(w http.ResponseWriter, r *http.Request) {
	if !playRequestAllowed(w, r, true) {
		return
	}
	if c, err := r.Cookie(pairCookie); err == nil && a.play != nil {
		a.play.mu.Lock()
		if p := a.play.pairingBySecret(c.Value); p != nil && !p.approved {
			a.play.mu.Unlock()
			a.play.denyPairing(p.id)
		} else {
			a.play.mu.Unlock()
		}
	}
	playSetCookie(w, r, pairCookie, "", 0)
	writeJSON(w, http.StatusOK, map[string]any{"state": "none"})
}

func (a *API) listPlayGrants(w http.ResponseWriter, r *http.Request) {
	if a.play.corrupt {
		writeErrorCode(w, http.StatusServiceUnavailable, "play_grants_unavailable", "播放授权存储不可用")
		return
	}
	grants, pending := a.play.views()
	writeJSON(w, http.StatusOK, map[string]any{
		"available": a.play.available(),
		"grants":    grants,
		"pending":   pending,
		"ttl_days":  int(playGrantTTL.Hours() / 24),
	})
}

func (a *API) approvePlayGrant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 8192), &req); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "play_code_invalid", "配对码须为 6 位数字")
		return
	}
	code := strings.TrimSpace(req.Code)
	if len(code) != 6 || !allDigits(code) {
		writeErrorCode(w, http.StatusBadRequest, "play_code_invalid", "配对码须为 6 位数字")
		return
	}
	grant, _, err := a.play.approveByCode(code)
	if err != nil {
		writeErrorCode(w, http.StatusNotFound, "play_pair_not_found", "没有等待批准的配对请求与该配对码匹配")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": grant.ID, "label": grant.Label, "created_at": grant.CreatedAt})
}

func (a *API) denyPlayPairing(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 8192), &req); err != nil || strings.TrimSpace(req.ID) == "" {
		writeErrorCode(w, http.StatusBadRequest, "play_pair_id_required", "需要配对请求编号")
		return
	}
	if !a.play.denyPairing(strings.TrimSpace(req.ID)) {
		writeErrorCode(w, http.StatusNotFound, "play_pair_not_found", "该配对请求已失效")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"denied": true})
}

func (a *API) renamePlayGrant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label string `json:"label"`
	}
	if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 8192), &req); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "play_grant_label_invalid", "名称须为 1 至 120 个可见字符")
		return
	}
	label := playLabel(req.Label)
	if label == "" {
		writeErrorCode(w, http.StatusBadRequest, "play_grant_label_invalid", "名称须为 1 至 120 个可见字符")
		return
	}
	if !a.play.renameGrant(r.PathValue("id"), label) {
		writeErrorCode(w, http.StatusNotFound, "play_grant_not_found", "播放授权不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": r.PathValue("id"), "label": label})
}

func (a *API) revokePlayGrant(w http.ResponseWriter, r *http.Request) {
	if !a.play.revokeGrant(r.PathValue("id")) {
		writeErrorCode(w, http.StatusNotFound, "play_grant_not_found", "播放授权不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}
