// Package node implements terminal registration, heartbeat and snapshots (FR-4).
package node

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/secretbox"
	"hifihub/server/internal/store"
)

// Service manages nodes and registration tokens.
type Service struct {
	enrollmentMu sync.Mutex
	changesMu    sync.Mutex
	revision     uint64
	changes      chan struct{}
	db           *sql.DB
	// rdb is the store's read-only pool (WAL, several connections). Hot read
	// paths that pages poll — List above all — answer through it so they never
	// queue behind the single writer connection while, say, a scan commit
	// transaction is open. Write paths and read-your-own-writes stay on db.
	// When no read-only handle could be opened, rdb falls back to db.
	rdb          *sql.DB
	offlineAfter time.Duration
	// secretsDir and the box built from it serve the AirPlay pairing credential and passcode,
	// the two values a device row has to give back in full. The key is the same master.key the
	// library seals a WebDAV password with, so an instance keeps one secret file to back up and
	// a restored database either opens both kinds of credential or neither.
	boxMu      sync.Mutex
	credBox    *secretbox.Box
	secretsDir string
	// presenceMu guards the reachability verdicts last published for registered AirPlay
	// speakers, which is the only state SweepAirPlayPresence keeps. It exists because the
	// online verdict is read-time arithmetic on last_seen: when the window lapses nothing is
	// written, and without this memo the expiry would pass without an inventory event.
	presenceMu     sync.Mutex
	presenceOnline map[string]bool
}

// NotifyChanges invalidates every current inventory subscription.
func (s *Service) NotifyChanges() {
	s.changesMu.Lock()
	defer s.changesMu.Unlock()
	s.revision++
	if s.changes != nil {
		close(s.changes)
	}
	s.changes = make(chan struct{})
}

// Changes atomically snapshots the revision and the next change notification.
func (s *Service) Changes() (uint64, <-chan struct{}) {
	s.changesMu.Lock()
	defer s.changesMu.Unlock()
	if s.changes == nil {
		s.changes = make(chan struct{})
	}
	return s.revision, s.changes
}

func sameNodeState(a, b domain.Node) bool {
	a.LastSeen, b.LastSeen = 0, 0
	a.CPU, b.CPU = 0, 0
	a.MemMB, b.MemMB = 0, 0
	a.TempC, b.TempC = 0, 0
	a.AgentCPU, b.AgentCPU = 0, 0
	a.AgentMemMB, b.AgentMemMB = 0, 0
	a.Secret, b.Secret = "", ""
	return reflect.DeepEqual(a, b)
}

// Compare committed state; SQLite counts matched rows even when their values are unchanged.
func (s *Service) updateNode(nodeID string, allowInsert bool, update func(*sql.Tx, domain.Node) (bool, error)) (domain.Node, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return domain.Node{}, err
	}
	defer tx.Rollback()
	before, err := scanNode(tx.QueryRow(`SELECT `+nodeCols+` FROM nodes WHERE node_id=?`, nodeID))
	if errors.Is(err, sql.ErrNoRows) {
		if !allowInsert {
			return domain.Node{}, catalog.ErrNotFound
		}
	} else if err != nil {
		return domain.Node{}, err
	}
	changed, err := update(tx, before)
	if err != nil {
		return domain.Node{}, err
	}
	after, err := scanNode(tx.QueryRow(`SELECT `+nodeCols+` FROM nodes WHERE node_id=?`, nodeID))
	if err != nil {
		return domain.Node{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Node{}, err
	}
	if changed || !sameNodeState(before, after) {
		s.NotifyChanges()
	}
	return after, nil
}

func (s *Service) notifyAffected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err == nil && count > 0 {
		s.NotifyChanges()
	}
	return err
}

// New creates a node service.
func New(s *store.Store, offlineAfter time.Duration) *Service {
	rdb := s.RDB
	if rdb == nil {
		rdb = s.DB
	}
	return &Service{db: s.DB, rdb: rdb, offlineAfter: offlineAfter}
}

// reader answers with the handle hot read-only queries should use: the store's
// read-only pool, or the single writer when no pool was opened. Never read
// through it where uncommitted state of an open db transaction must be
// visible.
func (s *Service) reader() *sql.DB {
	if s.rdb != nil {
		return s.rdb
	}
	return s.db
}

// ErrPlaying is returned when a destructive operation is blocked because the
// terminal is currently playing (FR-3.10). The message is user-facing Chinese.
var ErrPlaying = errors.New("FR-3.10：终端正在播放，请先停止播放再注销")

// DefaultOSWindow is the default unattended OS-update window.
const DefaultOSWindow = "23:00–07:00"

const (
	LocalNodeID   = "local"
	LocalDeviceHW = "default"
)

// LocalNodeAlias names the host row until the operator renames it, the same way
// a terminal is labelled until someone gives it a room name. Pages show the host
// through their own wording table, so this default only has to read well as data.
const LocalNodeAlias = "本机音频"

var ErrLocalNode = errors.New("服务端本机节点不支持远程终端管理")

// localDeviceStateKey held the server machine's own output choice before the
// host had a nodes row. EnsureLocalHost carries that value into dac_device once;
// nothing writes or reads it afterwards, so the legacy spelling stays as is.
const localDeviceStateKey = "local_dac_device"

// LocalHostInfo describes the machine running the server. Fields a host cannot
// report are left empty, which is how the console shows it as this machine
// instead of an address it would then try to dial.
type LocalHostInfo struct {
	Alias  string
	Arch   string
	Distro string
	Kernel string
	// ServerVersion is the build the host is running. A terminal reports its own
	// agent version; the host row carries the server's, so the fleet table can
	// show one version column for both.
	ServerVersion string
}

// EnsureLocalHost writes the row for the server's own machine, the way an
// agent's registration writes its terminal's row. It runs at startup on a host
// that has an audio output to play through, and is idempotent: a rename, a group,
// a note and the chosen output survive a restart, while the fields that describe
// the hardware are refreshed.
func (s *Service) EnsureLocalHost(info LocalHostInfo) (domain.Node, error) {
	if info.Alias == "" {
		info.Alias = LocalNodeAlias
	}
	if info.Arch == "" {
		info.Arch = runtime.GOARCH
	}
	now := time.Now().Unix()
	device := s.migratedLocalDevice()
	return s.updateNode(LocalNodeID, true, func(tx *sql.Tx, _ domain.Node) (bool, error) {
		_, err := tx.Exec(`INSERT INTO nodes
		(node_id,alias,node_group,tags,arch,distro,kernel,status,last_seen,agent_version,build_flavor,
		 playing,active_proto,registered_at,authorized,play_protect,auto_os_update,os_window,offline_after,
		 dac_device,kind)
		VALUES(?,?,'','[]',?,?,?,?,?,?,'',0,'',?,1,0,0,?,?,?,'local')
		ON CONFLICT(node_id) DO UPDATE SET
		 alias=CASE WHEN alias<>'' THEN alias ELSE excluded.alias END,
		 arch=excluded.arch,
		 distro=CASE WHEN excluded.distro<>'' THEN excluded.distro ELSE distro END,
		 kernel=CASE WHEN excluded.kernel<>'' THEN excluded.kernel ELSE kernel END,
		 agent_version=excluded.agent_version,
		 status=excluded.status,
		 registered_at=CASE WHEN registered_at=0 THEN excluded.registered_at ELSE registered_at END,
		 os_window=CASE WHEN os_window='' THEN excluded.os_window ELSE os_window END,
		 offline_after=CASE WHEN offline_after=0 THEN excluded.offline_after ELSE offline_after END,
		 dac_device=CASE WHEN dac_device='' THEN excluded.dac_device ELSE dac_device END,
		 kind=excluded.kind`,
			LocalNodeID, info.Alias, info.Arch, info.Distro, info.Kernel, domain.NodeOnline, now,
			info.ServerVersion, now, DefaultOSWindow, 90, device,
		)
		return false, err
	})
}

// migratedLocalDevice reads the output choice from before the host had a row.
// An unreadable value is not a reason to refuse the row: playback then starts on
// the machine default and the operator picks again.
func (s *Service) migratedLocalDevice() string {
	var hw string
	_ = s.db.QueryRow(`SELECT value FROM server_state WHERE key=?`, localDeviceStateKey).Scan(&hw)
	return hw
}

// IsLocal reports whether nodeID names the server's own machine. It reads the row
// rather than comparing identifiers, because from here on the host is an ordinary
// node and only its kind separates it from a terminal.
func (s *Service) IsLocal(nodeID string) bool {
	n, err := s.Get(nodeID)
	return err == nil && n.Kind == domain.NodeKindLocal
}

// Host returns the server machine's own node.
func (s *Service) Host() (domain.Node, error) {
	return s.Get(LocalNodeID)
}

// RegisterRequest is sent by a fresh agent with its one-time token.
type RegisterRequest struct {
	Token     string `json:"token"`
	Alias     string `json:"alias"`
	Arch      string `json:"arch"`
	Distro    string `json:"distro"`
	Kernel    string `json:"kernel"`
	MachineID string `json:"machine_id"`
	MAC       string `json:"mac"`
}

// Heartbeat is the periodic liveness/state report (doc 4.2).
type Heartbeat struct {
	AgentVersion     string  `json:"agent_version"`
	BuildFlavor      string  `json:"build_flavor"`
	UpgradeFormat    string  `json:"upgrade_format"`
	BomID            string  `json:"bom_id"`
	BomVersion       int     `json:"bom_version"`
	Playing          bool    `json:"playing"`
	ActiveProto      string  `json:"active_proto"`
	DacHolderPID     int     `json:"dac_holder_pid"`
	DacHolderProcess string  `json:"dac_holder_process"`
	CPU              float64 `json:"cpu"`
	MemMB            float64 `json:"mem_mb"`
	TempC            float64 `json:"temp_c"`
	AgentCPU         float64 `json:"agent_cpu"`
	AgentMemMB       float64 `json:"agent_mem_mb"`
}

// HeartbeatResult is returned to the agent so it can apply server-side policy.
type HeartbeatResult struct {
	OK             bool   `json:"ok"`
	PlayProtect    bool   `json:"play_protect"`
	AutoOSUpdate   bool   `json:"auto_os_update"`
	OSWindow       string `json:"os_window"`
	DacArbitration string `json:"dac_arbitration"`
	DacDevice      string `json:"dac_device"`
	OfflineAfter   int    `json:"offline_after"`
}

// Snapshot is the full periodic state report including installed apps.
type Snapshot struct {
	Alias  string                `json:"alias"`
	Group  string                `json:"group"`
	Tags   []string              `json:"tags"`
	Arch   string                `json:"arch"`
	Distro string                `json:"distro"`
	Kernel string                `json:"kernel"`
	Apps   []domain.InstalledApp `json:"apps"`
}

// Patch is a partial node update; nil fields are left unchanged.
type Patch struct {
	Alias          *string `json:"alias"`
	Group          *string `json:"group"`
	Note           *string `json:"note"`
	BomID          *string `json:"bom_id"`
	BomVersion     *int    `json:"bom_version"`
	DacArbitration *string `json:"dac_arbitration"`
	DacDevice      *string `json:"dac_device"`
	PlayProtect    *bool   `json:"play_protect"`
	AutoOSUpdate   *bool   `json:"auto_os_update"`
	OSWindow       *string `json:"os_window"`
	OfflineAfter   *int    `json:"offline_after"`
}

// IssueToken creates a one-time registration token valid for ttl (FR-4.1.1).
func (s *Service) IssueToken(ttl time.Duration) (string, int64, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", 0, err
	}
	token := hex.EncodeToString(buf)
	now := time.Now().Unix()
	exp := now + int64(ttl.Seconds())
	_, err := s.db.Exec(`INSERT INTO registration_tokens(token,created_at,expires_at,used) VALUES(?,?,?,0)`,
		token, now, exp)
	return token, exp, err
}

// IssueNumericToken creates a one-time 6-8 digit registration code for Android
// installs, where a short numeric code is easier to enter than a hex token.
func (s *Service) IssueNumericToken(ttl time.Duration, digits int) (string, int64, error) {
	if digits < 6 {
		digits = 6
	}
	if digits > 8 {
		digits = 8
	}
	now := time.Now().Unix()
	exp := now + int64(ttl.Seconds())
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		buf := make([]byte, digits)
		if _, err := rand.Read(buf); err != nil {
			return "", 0, err
		}
		for i, v := range buf {
			buf[i] = '0' + v%10
		}
		token := string(buf)
		_, err := s.db.Exec(`INSERT INTO registration_tokens(token,created_at,expires_at,used) VALUES(?,?,?,0)`,
			token, now, exp)
		if err == nil {
			return token, exp, nil
		}
		lastErr = err
	}
	return "", 0, fmt.Errorf("issue numeric token: %w", lastErr)
}

// IsNumericCode reports whether s is a 6-8 digit Android registration code.
func IsNumericCode(s string) bool {
	if len(s) < 6 || len(s) > 8 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// TokenStatus reports consumption state of a registration token for wizard polling.
func (s *Service) TokenStatus(token string) (used bool, expiresAt int64, nodeID string, err error) {
	var u int
	var nid sql.NullString
	// The wizard page polls this while a scan may hold the writer; tokens are
	// always read committed (IssueToken/Register commit before anyone polls), so
	// the read-only pool is safe here.
	err = s.reader().QueryRow(`SELECT used,expires_at,node_id FROM registration_tokens WHERE token=?`, token).
		Scan(&u, &expiresAt, &nid)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 0, "", catalog.ErrNotFound
	}
	if err != nil {
		return false, 0, "", err
	}
	return u == 1, expiresAt, nid.String, nil
}

// Register consumes a token and creates a node, returning the node and its
// one-time console secret. ip is captured from the request remote address.
func (s *Service) Register(req RegisterRequest, ip string) (domain.Node, string, error) {
	var n domain.Node
	if req.Arch == "android" && !IsNumericCode(req.Token) {
		return n, "", fmt.Errorf("invalid token: android requires a 6-8 digit code")
	}
	var used int
	var exp int64
	err := s.db.QueryRow(`SELECT used,expires_at FROM registration_tokens WHERE token=?`, req.Token).
		Scan(&used, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return n, "", fmt.Errorf("invalid token")
	}
	if err != nil {
		return n, "", err
	}
	if used == 1 {
		return n, "", fmt.Errorf("token already used")
	}
	if time.Now().Unix() > exp {
		return n, "", fmt.Errorf("token expired")
	}

	secret, err := newSecret()
	if err != nil {
		return n, "", err
	}
	now := time.Now().Unix()
	n = domain.Node{
		NodeID:          "n-" + uuid.NewString(),
		Alias:           req.Alias,
		Arch:            req.Arch,
		Distro:          req.Distro,
		Kernel:          req.Kernel,
		Status:          domain.NodeOnline,
		LastSeen:        now,
		RegisteredAt:    now,
		CertFingerprint: req.MachineID,
		IP:              ip,
		PlayProtect:     true,
		AutoOSUpdate:    false,
		OSWindow:        DefaultOSWindow,
		OfflineAfter:    90,
		Secret:          secret,
	}
	if n.Alias == "" {
		n.Alias = n.NodeID
	}
	tx, err := s.db.Begin()
	if err != nil {
		return n, "", err
	}
	defer tx.Rollback()
	if err := insertNode(tx, n); err != nil {
		return n, "", err
	}
	res, err := tx.Exec(`UPDATE registration_tokens SET used=1,node_id=? WHERE token=? AND used=0`, n.NodeID, req.Token)
	if err := affected(res, err); err != nil {
		return n, "", err
	}
	if err := tx.Commit(); err != nil {
		return n, "", err
	}
	s.NotifyChanges()
	return n, secret, nil
}

func newSecret() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

const insertNodeSQL = `INSERT INTO nodes
	(node_id,alias,node_group,tags,arch,distro,kernel,status,last_seen,bom_id,bom_version,
	 agent_version,build_flavor,upgrade_format,playing,active_proto,dac_holder_pid,cert_fingerprint,registered_at,
	 note,ip,authorized,authorized_at,play_protect,auto_os_update,os_window,offline_after,
	 dac_arbitration,dac_device,secret,secret_hash,zat_tls_mode,kind)
	VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'agent')`

func (s *Service) insertNode(n domain.Node) error {
	if err := insertNode(s.db, n); err != nil {
		return err
	}
	s.NotifyChanges()
	return nil
}

type sqlExecutor interface {
	Exec(string, ...any) (sql.Result, error)
}

func insertNode(db sqlExecutor, n domain.Node) error {
	if n.NodeID == LocalNodeID {
		// The host row is written by EnsureLocalHost, never by a registration, so
		// a terminal cannot take its identifier and its output list.
		return ErrLocalNode
	}
	if n.Tags == nil {
		n.Tags = []string{}
	}
	if n.OSWindow == "" {
		n.OSWindow = DefaultOSWindow
	}
	if n.OfflineAfter == 0 {
		n.OfflineAfter = 90
	}
	var secretHash string
	if n.Secret != "" {
		digest := sha256.Sum256([]byte(n.Secret))
		secretHash = hex.EncodeToString(digest[:])
	}
	_, err := db.Exec(insertNodeSQL,
		n.NodeID, n.Alias, n.Group, store.ToJSON(n.Tags), n.Arch, n.Distro, n.Kernel,
		n.Status, n.LastSeen, n.BomID, n.BomVersion, n.AgentVersion, n.BuildFlavor, n.UpgradeFormat, boolInt(n.Playing),
		n.ActiveProto, n.DacHolderPID, n.CertFingerprint, n.RegisteredAt,
		n.Note, n.IP, boolInt(n.Authorized), n.AuthorizedAt, boolInt(n.PlayProtect),
		boolInt(n.AutoOSUpdate), n.OSWindow, n.OfflineAfter, n.DacArbitration, n.DacDevice, n.Secret, secretHash, n.ZATTLSMode)
	return err
}

// Authenticate checks an inbound node secret against its persisted hash only.
func (s *Service) Authenticate(nodeID, secret string) (bool, error) {
	if nodeID == LocalNodeID || secret == "" {
		return false, nil
	}
	var secretHash string
	err := s.db.QueryRow(`SELECT secret_hash FROM nodes WHERE node_id=?`, nodeID).Scan(&secretHash)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	stored, err := hex.DecodeString(secretHash)
	if err != nil || len(stored) != sha256.Size {
		return false, nil
	}
	candidate := sha256.Sum256([]byte(secret))
	return subtle.ConstantTimeCompare(stored, candidate[:]) == 1, nil
}

// reachableAddress reports whether an observed peer address is worth storing:
// loopback means the server heard itself (a same-machine agent or a local probe),
// and the unspecified address means nothing at all.
func reachableAddress(ip string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	return err == nil && addr.IsValid() && !addr.IsLoopback() && !addr.IsUnspecified()
}

// loopbackAddress returns the peer address when it is only reachable from this
// machine, which is worth recording on a node that has no address at all.
func loopbackAddress(ip string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || !addr.IsLoopback() {
		return ""
	}
	return strings.TrimSpace(ip)
}

// Heartbeat updates liveness and playback state, returning the policy the agent
// should apply (play protection, OS-update window, DAC arbitration, etc.).
// peerIP is the address the request actually arrived on, so a terminal that took a
// new DHCP lease is repointed by its own traffic instead of keeping the address
// captured when it registered. Only that node row's ip changes: node_id, secret and
// the queue bindings keyed by them are untouched by definition.
func (s *Service) Heartbeat(nodeID string, hb Heartbeat, peerIP string) (HeartbeatResult, error) {
	var res HeartbeatResult
	// An unusable peer address must not overwrite one the server can dial back, and an
	// absent or unparseable one must not clear the record.
	peerIP = strings.TrimSpace(peerIP)
	stored, fallback := "", loopbackAddress(peerIP)
	if reachableAddress(peerIP) {
		stored = peerIP
	}
	// Older agents omit build_flavor/upgrade_format; keep the last reported value
	// instead of clearing it on every heartbeat.
	now := time.Now().Unix()
	n, err := s.updateNode(nodeID, false, func(tx *sql.Tx, _ domain.Node) (bool, error) {
		_, err := tx.Exec(`UPDATE nodes SET status=?,last_seen=?,agent_version=?,
		build_flavor=CASE WHEN ? <> '' THEN ? ELSE build_flavor END,
		upgrade_format=CASE WHEN ? <> '' THEN ? ELSE upgrade_format END,
		ip=CASE WHEN ? <> '' THEN ? WHEN COALESCE(ip,'')='' THEN ? ELSE ip END,
		bom_id=?,bom_version=?,playing=?,active_proto=?,dac_holder_pid=?,dac_holder_process=?,
		cpu=?,mem_mb=?,temp_c=?,agent_cpu=?,agent_mem_mb=? WHERE node_id=?`,
			domain.NodeOnline, now, hb.AgentVersion, hb.BuildFlavor, hb.BuildFlavor,
			hb.UpgradeFormat, hb.UpgradeFormat,
			stored, stored, fallback,
			hb.BomID, hb.BomVersion,
			boolInt(hb.Playing), hb.ActiveProto, hb.DacHolderPID, hb.DacHolderProcess,
			hb.CPU, hb.MemMB, hb.TempC, hb.AgentCPU, hb.AgentMemMB, nodeID)
		if err != nil {
			return false, err
		}
		return false, s.sampleMetrics(tx, nodeID, hb, now)
	})
	if err != nil {
		return res, err
	}
	res = HeartbeatResult{
		OK:             true,
		PlayProtect:    n.PlayProtect,
		AutoOSUpdate:   n.AutoOSUpdate,
		OSWindow:       n.OSWindow,
		DacArbitration: n.DacArbitration,
		DacDevice:      n.DacDevice,
		OfflineAfter:   n.OfflineAfter,
	}
	return res, nil
}

// Snapshot updates system info and replaces the installed-app inventory.
func (s *Service) Snapshot(nodeID string, snap Snapshot) error {
	_, err := s.updateNode(nodeID, false, func(tx *sql.Tx, n domain.Node) (bool, error) {
		before, err := installedApps(tx, nodeID)
		if err != nil {
			return false, err
		}
		// Agents keep reporting the name stored at first registration forever, so a
		// plain write would revert admin renames on every snapshot. Only a node that
		// still has no real name (empty, or the node_id placeholder) adopts the report.
		alias := snap.Alias
		if n.Alias != "" && n.Alias != n.NodeID {
			alias = n.Alias
		}
		_, err = tx.Exec(`UPDATE nodes SET alias=?,node_group=?,tags=?,arch=?,distro=?,kernel=?,last_seen=CASE WHEN last_seen=0 THEN 0 ELSE ? END,status=CASE WHEN last_seen=0 THEN status ELSE ? END
		WHERE node_id=?`,
			alias, snap.Group, store.ToJSON(snap.Tags), snap.Arch, snap.Distro, snap.Kernel,
			time.Now().Unix(), domain.NodeOnline, nodeID)
		if err != nil {
			return false, err
		}
		if _, err := tx.Exec(`DELETE FROM installed_apps WHERE node_id=?`, nodeID); err != nil {
			return false, err
		}
		for _, a := range snap.Apps {
			_, err := tx.Exec(`INSERT INTO installed_apps
			(node_id,app_id,version,package,unit,enabled,config_hash,build_flags,source)
			VALUES(?,?,?,?,?,?,?,?,?)`,
				nodeID, a.AppID, a.Version, a.Package, a.Unit, boolInt(a.Enabled), a.ConfigHash,
				store.ToJSON(a.BuildFlags), a.Source)
			if err != nil {
				return false, err
			}
		}
		after, err := installedApps(tx, nodeID)
		return !reflect.DeepEqual(before, after), err
	})
	return err
}

// InstalledApps returns the reported inventory for a node.
func (s *Service) InstalledApps(nodeID string) ([]domain.InstalledApp, error) {
	return installedApps(s.db, nodeID)
}

func installedApps(db interface {
	Query(string, ...any) (*sql.Rows, error)
}, nodeID string) ([]domain.InstalledApp, error) {
	rows, err := db.Query(`SELECT node_id,app_id,COALESCE(version,''),COALESCE(package,''),
		COALESCE(unit,''),enabled,COALESCE(config_hash,''),COALESCE(build_flags,'[]'),COALESCE(source,'')
		FROM installed_apps WHERE node_id=? ORDER BY app_id`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.InstalledApp{}
	for rows.Next() {
		var a domain.InstalledApp
		var enabled int
		var flags string
		if err := rows.Scan(&a.NodeID, &a.AppID, &a.Version, &a.Package, &a.Unit, &enabled,
			&a.ConfigHash, &flags, &a.Source); err != nil {
			return nil, err
		}
		a.Enabled = enabled == 1
		store.FromJSON(flags, &a.BuildFlags)
		if a.BuildFlags == nil {
			a.BuildFlags = []string{}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

const nodeCols = `node_id,COALESCE(alias,''),COALESCE(node_group,''),COALESCE(tags,'[]'),
	COALESCE(arch,''),COALESCE(distro,''),COALESCE(kernel,''),status,COALESCE(last_seen,0),
	COALESCE(bom_id,''),COALESCE(bom_version,0),COALESCE(agent_version,''),COALESCE(build_flavor,''),
	COALESCE(upgrade_format,''),playing,
	COALESCE(active_proto,''),COALESCE(dac_holder_pid,0),COALESCE(cert_fingerprint,''),registered_at,
	COALESCE(note,''),COALESCE(ip,''),authorized,COALESCE(authorized_at,0),play_protect,
	auto_os_update,COALESCE(os_window,'23:00–07:00'),COALESCE(offline_after,90),
	COALESCE(dac_arbitration,''),COALESCE(dac_device,''),COALESCE(secret,''),
	COALESCE(cpu,0),COALESCE(mem_mb,0),COALESCE(temp_c,0),COALESCE(zat_tls_mode,''),COALESCE(kind,'agent'),
	COALESCE(agent_cpu,0),COALESCE(agent_mem_mb,0),COALESCE(dac_holder_process,'')`

func scanNode(row interface{ Scan(...any) error }) (domain.Node, error) {
	var n domain.Node
	var tags string
	var playing, authorized, playProtect, autoOS int
	err := row.Scan(&n.NodeID, &n.Alias, &n.Group, &tags, &n.Arch, &n.Distro, &n.Kernel,
		&n.Status, &n.LastSeen, &n.BomID, &n.BomVersion, &n.AgentVersion, &n.BuildFlavor, &n.UpgradeFormat, &playing,
		&n.ActiveProto, &n.DacHolderPID, &n.CertFingerprint, &n.RegisteredAt,
		&n.Note, &n.IP, &authorized, &n.AuthorizedAt, &playProtect, &autoOS,
		&n.OSWindow, &n.OfflineAfter, &n.DacArbitration, &n.DacDevice, &n.Secret,
		&n.CPU, &n.MemMB, &n.TempC, &n.ZATTLSMode, &n.Kind,
		&n.AgentCPU, &n.AgentMemMB, &n.DacHolderProcess)
	if err != nil {
		return n, err
	}
	n.Playing = playing == 1
	n.Authorized = authorized == 1
	n.PlayProtect = playProtect == 1
	n.AutoOSUpdate = autoOS == 1
	n.Local = n.Kind == domain.NodeKindLocal
	store.FromJSON(tags, &n.Tags)
	if n.Tags == nil {
		n.Tags = []string{}
	}
	return n, nil
}

// Get returns one node.
func (s *Service) Get(nodeID string) (domain.Node, error) {
	row := s.db.QueryRow(`SELECT `+nodeCols+` FROM nodes WHERE node_id=?`, nodeID)
	n, err := scanNode(row)
	if errors.Is(err, sql.ErrNoRows) {
		return n, catalog.ErrNotFound
	}
	return n, err
}

// List returns all nodes, the host first: it is the machine the operator is
// standing at, and it used to be prepended by the API for exactly that reason.
//
// Approved UPnP renderers are excluded. This list is what the update poller, the fleet
// rollouts and the console proxies iterate, and all of them talk to an agent process —
// a renderer has none, so it would only produce failures. Service.ListDLNA is the
// renderer-shaped view of the same rows.
//
// List reads through the read-only pool: /api/v1/nodes is polled by console
// pages, and on the writer handle it timed out (5s) whenever a scan commit
// transaction held the single connection over slow SMB I/O. Nothing here needs
// uncommitted state.
func (s *Service) List() ([]domain.Node, error) {
	rows, err := s.reader().Query(`SELECT `+nodeCols+` FROM nodes
		WHERE COALESCE(kind,'agent')<>?
		ORDER BY CASE WHEN kind='local' THEN 0 ELSE 1 END, alias`, domain.NodeKindDLNA)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Node{}
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Patch applies a partial update with validation (FR-4 management). BOM
// existence/publish state is validated by the API layer before calling Patch.
func (s *Service) Patch(nodeID string, p Patch) (domain.Node, error) {
	return s.updateNode(nodeID, false, func(tx *sql.Tx, _ domain.Node) (bool, error) {
		sets := []string{}
		args := []any{}
		add := func(col string, val any) {
			sets = append(sets, col+"=?")
			args = append(args, val)
		}
		if p.Alias != nil {
			alias := strings.TrimSpace(*p.Alias)
			if alias == "" {
				return false, fmt.Errorf("别名不能为空")
			}
			if len([]rune(alias)) > 40 {
				return false, fmt.Errorf("别名长度不能超过 40 个字符")
			}
			var count int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM nodes WHERE alias=? AND node_id<>?`, alias, nodeID).Scan(&count); err != nil {
				return false, err
			}
			if count > 0 {
				return false, fmt.Errorf("别名已存在：%s", alias)
			}
			add("alias", alias)
		}
		if p.Group != nil {
			if len([]rune(*p.Group)) > 24 {
				return false, fmt.Errorf("分组长度不能超过 24 个字符")
			}
			add("node_group", *p.Group)
		}
		if p.Note != nil {
			if len([]rune(*p.Note)) > 200 {
				return false, fmt.Errorf("备注长度不能超过 200 个字符")
			}
			add("note", *p.Note)
		}
		if p.BomID != nil {
			add("bom_id", *p.BomID)
		}
		if p.BomVersion != nil {
			add("bom_version", *p.BomVersion)
		}
		if p.DacArbitration != nil {
			add("dac_arbitration", *p.DacArbitration)
		}
		if p.DacDevice != nil {
			add("dac_device", *p.DacDevice)
		}
		if p.PlayProtect != nil {
			add("play_protect", boolInt(*p.PlayProtect))
		}
		if p.AutoOSUpdate != nil {
			add("auto_os_update", boolInt(*p.AutoOSUpdate))
		}
		if p.OSWindow != nil {
			add("os_window", *p.OSWindow)
		}
		if p.OfflineAfter != nil {
			v := *p.OfflineAfter
			if v < 30 {
				v = 30
			}
			if v > 3600 {
				v = 3600
			}
			add("offline_after", v)
		}
		if len(sets) > 0 {
			args = append(args, nodeID)
			if _, err := tx.Exec(`UPDATE nodes SET `+strings.Join(sets, ",")+` WHERE node_id=?`, args...); err != nil {
				return false, err
			}
		}
		return false, nil
	})
}

// Delete removes a node and its derived state. It refuses while playing
// (FR-3.10). Rollout ring membership is stripped by the caller (rollouts svc).
func (s *Service) Delete(nodeID string) (domain.Node, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return domain.Node{}, err
	}
	defer tx.Rollback()
	n, err := scanNode(tx.QueryRow(`SELECT `+nodeCols+` FROM nodes WHERE node_id=?`, nodeID))
	if errors.Is(err, sql.ErrNoRows) {
		return n, catalog.ErrNotFound
	}
	if err != nil {
		return n, err
	}
	if n.Local {
		return n, ErrLocalNode
	}
	if n.Playing {
		return n, ErrPlaying
	}
	for _, q := range []string{
		`DELETE FROM nodes WHERE node_id=?`,
		`DELETE FROM osupdates WHERE node_id=?`,
		`DELETE FROM netdiag WHERE node_id=?`,
		`DELETE FROM commands WHERE node_id=?`,
		`DELETE FROM installed_apps WHERE node_id=?`,
		`DELETE FROM drifts WHERE node_id=?`,
		`DELETE FROM sessions WHERE node_id=?`,
	} {
		if _, err := tx.Exec(q, nodeID); err != nil {
			return n, err
		}
	}
	if err := tx.Commit(); err != nil {
		return n, err
	}
	s.NotifyChanges()
	return n, nil
}

// Restore reinserts a previously deleted node (undo support).
func (s *Service) Restore(n domain.Node) (domain.Node, error) {
	if n.NodeID == LocalNodeID {
		return n, ErrLocalNode
	}
	if n.NodeID == "" {
		return n, fmt.Errorf("node_id is required")
	}
	if _, err := s.Get(n.NodeID); err == nil {
		return n, fmt.Errorf("终端已存在：%s", n.NodeID)
	} else if !errors.Is(err, catalog.ErrNotFound) {
		return n, err
	}
	if n.Secret == "" {
		sec, err := newSecret()
		if err != nil {
			return n, err
		}
		n.Secret = sec
	}
	if n.Status == "" {
		n.Status = domain.NodeOffline
	}
	if n.RegisteredAt == 0 {
		n.RegisteredAt = time.Now().Unix()
	}
	if err := s.insertNode(n); err != nil {
		return n, err
	}
	return s.Get(n.NodeID)
}

// SetAuthorized marks a node authorized (license seat consumed) or revoked.
func (s *Service) SetAuthorized(nodeID string, authorized bool) error {
	_, err := s.updateNode(nodeID, false, func(tx *sql.Tx, n domain.Node) (bool, error) {
		// The host row is authorized by definition and holds no seat.
		if n.Local {
			return false, ErrLocalNode
		}
		if n.Authorized == authorized {
			return false, nil
		}
		var at int64
		if authorized {
			at = time.Now().Unix()
		}
		_, err := tx.Exec(`UPDATE nodes SET authorized=?,authorized_at=? WHERE node_id=?`,
			boolInt(authorized), at, nodeID)
		return false, err
	})
	return err
}

// SetPlaying records live playback state for a node: the playing flag, active
// protocol, DAC-holder PID and a refreshed heartbeat. The ZAT server calls this
// when a terminal starts/stops a stream so the play gate (FR-3.10) and console
// reflect reality without waiting for the agent's next heartbeat.
func (s *Service) SetPlaying(nodeID string, playing bool, proto string, dacPID int) error {
	_, err := s.updateNode(nodeID, false, func(tx *sql.Tx, _ domain.Node) (bool, error) {
		_, err := tx.Exec(`UPDATE nodes SET playing=?,active_proto=?,dac_holder_pid=?,last_seen=CASE WHEN last_seen=0 THEN 0 ELSE ? END,status=CASE WHEN last_seen=0 THEN status ELSE ? END
			WHERE node_id=?`,
			boolInt(playing), proto, dacPID, time.Now().Unix(), domain.NodeOnline, nodeID)
		return false, err
	})
	return err
}

// SetTransport records the ZAT transport a terminal was last seen using: "tls",
// "plain" (the agent can encrypt but this session did not) or "unsupported" (an agent
// predating the transport). The ZAT server writes it at HELLO and nothing clears it on
// disconnect, because the console is describing the terminal rather than a socket that
// happens to be open. An empty mode is "nothing reported yet", so the call is skipped
// instead of wiping what a previous session learned.
func (s *Service) SetTransport(nodeID, mode string) error {
	// The host's sink is in this process: there is no transport to record, and a
	// stray report must not make the security page count the server as a TLS node.
	if mode == "" || s.IsLocal(nodeID) {
		return nil
	}
	_, err := s.updateNode(nodeID, false, func(tx *sql.Tx, _ domain.Node) (bool, error) {
		_, err := tx.Exec(`UPDATE nodes SET zat_tls_mode=? WHERE node_id=?`, mode, nodeID)
		return false, err
	})
	return err
}

// AuthorizedCount returns the number of currently authorized nodes (seats used).
// The host row is authorized without holding a seat: nobody bought a licence for
// the machine the server already runs on. Neither does an approved UPnP renderer —
// it ships no agent, so it carries none of the per-seat distribution cost, and a
// licence limit must not silently block the approval of a device on the LAN.
func (s *Service) AuthorizedCount() (int, error) {
	var c int
	// Pure statistics over committed rows (license seat accounting, alerting);
	// the read-only pool keeps it off the single writer connection.
	err := s.reader().QueryRow(`SELECT COUNT(*) FROM nodes WHERE authorized=1
		AND COALESCE(kind,'agent') NOT IN (?,?)`,
		domain.NodeKindLocal, domain.NodeKindDLNA).Scan(&c)
	return c, err
}

// SweepOffline marks nodes offline when their last heartbeat is older than the
// per-node offline_after threshold (FR-4.3). The host row is excluded: it
// describes the machine running this process, so the only honest heartbeat it
// can have is the one the server writes while it is running, and a quiet console
// must not make the server's own machine look unreachable.
func (s *Service) SweepOffline() (int64, error) {
	now := time.Now().Unix()
	res, err := s.db.Exec(`UPDATE nodes SET status=? WHERE status=? AND last_seen < (? - offline_after)
		AND COALESCE(kind,'agent')<>?`,
		domain.NodeOffline, domain.NodeOnline, now, domain.NodeKindLocal)
	if err != nil {
		return 0, err
	}
	count, err := res.RowsAffected()
	if err == nil && count > 0 {
		s.NotifyChanges()
	}
	return count, err
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return catalog.ErrNotFound
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
