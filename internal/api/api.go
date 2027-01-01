// Package api exposes the REST surface (FR-9.2). Realtime WS and mTLS are
// layered on in a later increment; this file wires the JSON HTTP handlers.
package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/google/uuid"

	"hifihub/server/internal/agenttokens"
	"hifihub/server/internal/alerts"
	"hifihub/server/internal/aptsrc"
	"hifihub/server/internal/audit"
	"hifihub/server/internal/bom"
	"hifihub/server/internal/catalog"
	"hifihub/server/internal/commands"
	"hifihub/server/internal/config"
	"hifihub/server/internal/discovery"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/keys"
	"hifihub/server/internal/library"
	"hifihub/server/internal/license"
	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/metrics"
	"hifihub/server/internal/node"
	"hifihub/server/internal/oauthcallback"
	"hifihub/server/internal/repo"
	"hifihub/server/internal/rollouts"
	"hifihub/server/internal/task"
	"hifihub/server/internal/update"
	"hifihub/server/internal/zatserver"
)

// Deps aggregates the services backing the API.
type Deps struct {
	Cat       *catalog.Service
	Repo      *repo.Service
	Boms      *bom.Service
	Nodes     *node.Service
	Tasks     *task.Service
	License   *license.Service
	Keys      *keys.Service
	Audit     *audit.Service
	Alerts    *alerts.Service
	Commands  *commands.Service
	AptSrc    *aptsrc.Service
	Rollouts  *rollouts.Service
	Metrics   *metrics.Collector
	Library   *library.Service
	ZAT       *zatserver.Server
	Update    *update.Service
	Discovery *discovery.Service
	Agents    *agenttokens.Service
}

// API aggregates the services and the router.
type API struct {
	seatMu       sync.Mutex
	cfg          config.Config
	cat          *catalog.Service
	repo         *repo.Service
	boms         *bom.Service
	nodes        *node.Service
	tasks        *task.Service
	lic          *license.Service
	keys         *keys.Service
	aud          *audit.Service
	alerts       *alerts.Service
	cmds         *commands.Service
	apt          *aptsrc.Service
	rolls        *rollouts.Service
	met          *metrics.Collector
	lib          *library.Service
	zat          *zatserver.Server
	upd          *update.Service
	discovery    *discovery.Service
	connectAgent agentDialer
	admin        *settingsAdmin
	play         *playVault
	mux          *http.ServeMux
	deviceEpoch  string
	// agents stores the revocable MCP bearer tokens; internalToken authenticates
	// the process's own MCP endpoint when it replays tool calls through the HTTP
	// stack. Both are nil/empty on API values built for tests without the wiring.
	agents        *agenttokens.Service
	internalToken string

	sshMu   sync.Mutex
	sshJobs map[string]*sshInstallJob
	sshSem  chan struct{}

	importMu  sync.Mutex
	imports   map[string]*stagedImport
	importSem chan struct{}

	baiduOAuthMu sync.Mutex
	baiduOAuth   *oauthcallback.Listener

	// pages caches the JSON of library reads that are expensive to compute and cheap
	// to repeat (browse, related, a selection, the artist index). See response_cache.go.
	pages *pageCache
}

// New builds the API and registers routes.
func New(cfg config.Config, d Deps) *API {
	a := &API{
		cfg: cfg, cat: d.Cat, repo: d.Repo, boms: d.Boms, nodes: d.Nodes, tasks: d.Tasks,
		lic: d.License, keys: d.Keys, aud: d.Audit, alerts: d.Alerts, cmds: d.Commands, apt: d.AptSrc,
		rolls: d.Rollouts, met: d.Metrics, lib: d.Library, zat: d.ZAT, upd: d.Update, mux: http.NewServeMux(),
		sshJobs: map[string]*sshInstallJob{}, sshSem: make(chan struct{}, 2),
		imports: map[string]*stagedImport{}, importSem: make(chan struct{}, 2),
		discovery: d.Discovery, connectAgent: connectAgentPeer,
		agents: d.Agents, internalToken: newInternalToken(),
	}
	a.admin = newSettingsAdmin(cfg)
	a.play = newPlayVault(cfg)
	a.pages = newPageCache(libraryCacheTTL, libraryCacheMaxBytes)
	a.deviceEpoch = uuid.NewString()
	if a.nodes != nil {
		a.play.onChange = a.nodes.NotifyChanges
		if a.discovery != nil {
			a.discovery.SetOnChange(a.nodes.NotifyChanges)
		}
	}
	if err := a.initializeSettingsProfile(); err != nil {
		slog.Error("settings profile initialization failed", "err", err)
	}
	a.initializeAccessFlags()
	a.initializeAllowedRoots()
	a.routes()
	return a
}

// Handler returns the root HTTP handler.
func (a *API) Handler() http.Handler { return a.mux }

// Three registrars replace the old generic route() helper: every pattern has to
// name its access tier, so a newly added endpoint cannot silently inherit
// anonymous access.
//
//	public     no browser-session guard; agent handlers enforce node credentials.
//	           Console bootstrap and artifact/catalog reads stay open.
//	playScope  the playback console: an approved play grant, or an admin session.
//	adminScope management: an administrator session over HTTPS or loopback.
func (a *API) public(pattern string, h http.HandlerFunc) {
	a.mux.HandleFunc(pattern, a.withAudit(h))
}

func (a *API) playScope(pattern string, h http.HandlerFunc) {
	a.mux.HandleFunc(pattern, a.withAudit(a.requirePlayScope(h)))
}

func (a *API) adminScope(pattern string, h http.HandlerFunc) {
	a.mux.HandleFunc(pattern, a.withAudit(a.requireSettingsAdmin(h)))
}

func (a *API) routes() {
	// Boot probes and the administrator session lifecycle. setup/login/logout
	// enforce their own transport, origin and rate rules, so they must not also
	// demand a session.
	a.public("GET /api/v1/health", a.health)
	a.playScope("GET /api/v1/devices/events", a.deviceEvents)
	a.public("GET /api/v1/discover", a.discoverNode)
	a.public("GET /api/v1/settings/session", a.settingsSession)
	a.public("POST /api/v1/settings/setup", a.setupSettingsAdmin)
	a.public("POST /api/v1/settings/login", a.loginSettingsAdmin)
	a.public("POST /api/v1/settings/logout", a.logoutSettingsAdmin)
	// The greeting is public, independently of session status.
	a.public("GET /api/v1/settings/profile", a.getSettingsProfile)
	a.adminScope("PATCH /api/v1/settings/profile", a.updateSettingsProfile)
	a.registerSettingsLanguageRoutes()
	a.registerSettingsAutoScanRoutes()
	a.registerSettingsAccessRoutes()
	a.registerSettingsAllowedRootsRoutes()
	a.adminScope("PATCH /api/v1/settings/onboarding", a.updateSettingsOnboarding)
	a.adminScope("GET /api/v1/settings/maintenance", a.settingsMaintenance)
	// The version-iteration card reads this single aggregate instead of four
	// endpoints, so an instance with the update service disabled gets one honest
	// 503 on the card rather than four half-rendered panels.
	a.adminScope("GET /api/v1/settings/maintenance/versions", a.settingsMaintenanceVersions)
	// The staged-cleanup pair: a preview that only walks the update pipeline's own
	// directories, and a write bound to that preview by token plus SCRUB. Deleting
	// a /dl/ package mid-playback is harmless for audio, but the pass shares the
	// confirmation contract of the other maintenance writes for uniformity.
	a.adminScope("GET /api/v1/settings/maintenance/scrub-preview", a.settingsScrubPreview)
	a.adminScope("POST /api/v1/settings/maintenance/scrub", a.settingsScrub)
	a.adminScope("GET /api/v1/settings/maintenance/text-preview", a.settingsTextRepairPreview)
	// The tag repair rewrites rows and rebuilds the artist/track keys, so it is wrapped and
	// confirmed like every other maintenance write. A console cached before 0.97 posts without a
	// token and is rejected with 400 rather than getting a silent write.
	a.adminScope("POST /api/v1/settings/maintenance/text-repair", a.withLibraryMaintenance(a.settingsTextRepairApply))
	a.adminScope("GET /api/v1/settings/maintenance/orphan-covers-preview", a.settingsOrphanCoverPreview)
	a.adminScope("GET /api/v1/settings/maintenance/metadata-preview", a.settingsMetadataOrganizationPreview)
	a.adminScope("POST /api/v1/settings/maintenance/metadata-organize", a.withLibraryMaintenance(a.settingsMetadataOrganizationApply))
	// Folders holding the same recordings twice are collected after any scan that moved rows and
	// reviewed here. The only write the review authorises appends folders to mounts.ignore_dirs,
	// which changes nothing about the rows already indexed — so neither call demands an idle library.
	a.adminScope("GET /api/v1/settings/maintenance/dup-dirs", a.settingsDupDirsPreview)
	a.adminScope("POST /api/v1/settings/maintenance/dup-dirs/exclude", a.settingsDupDirsExclude)
	a.adminScope("POST /api/v1/settings/maintenance/dup-dirs/dismiss", a.settingsDupDirsDismiss)
	a.registerSettingsCoverRoutes()
	a.registerSettingsLyricsRoutes()
	a.adminScope("POST /api/v1/settings/backup", a.exportSettingsBackup)
	a.adminScope("POST /api/v1/settings/restore", a.withLibraryMaintenance(a.restoreSettingsBackup))
	a.adminScope("POST /api/v1/settings/cleanup", a.withLibraryMaintenance(a.cleanupSettingsLibrary))
	// Console security surface: the certificate the HTTPS listener is serving, and
	// the one administrator credential. The password route accepts a bypass that
	// only the on-host control socket can request, see settings_security.go.
	a.adminScope("GET /api/v1/settings/tls", a.settingsTLS)
	// The audio transport is secured independently of the console, so it gets its own
	// read-only view rather than riding along on a certificate endpoint that reports
	// 503 whenever HTTPS was never enabled.
	a.adminScope("GET /api/v1/settings/zat", a.settingsZAT)
	a.adminScope("POST /api/v1/settings/password", a.changeSettingsAdmin)

	// Play-session pairing. A LAN client may only ask for a pairing and read the
	// state of its own request; minting, renaming and revoking grants belongs to
	// an authenticated administrator, on whichever device they manage from.
	a.public("POST /api/v1/play/pair", a.requestPlayPairing)
	a.public("GET /api/v1/play/pair", a.pollPlayPairing)
	a.public("POST /api/v1/play/pair/cancel", a.cancelPlayPairing)
	a.adminScope("GET /api/v1/play/grants", a.listPlayGrants)
	a.adminScope("POST /api/v1/play/grants/approve", a.approvePlayGrant)
	a.adminScope("POST /api/v1/play/grants/deny", a.denyPlayPairing)
	a.adminScope("PATCH /api/v1/play/grants/{id}", a.renamePlayGrant)
	a.adminScope("DELETE /api/v1/play/grants/{id}", a.revokePlayGrant)

	// Catalog (FR-3.1): terminals resolve their install plan here, so reads stay
	// open and only the mutations are administrative.
	a.public("GET /api/v1/apps", a.listApps)
	a.adminScope("POST /api/v1/apps", a.createApp)
	a.public("GET /api/v1/apps/{id}", a.getApp)
	a.adminScope("PATCH /api/v1/apps/{id}", a.updateApp)
	a.public("GET /api/v1/apps/{id}/versions", a.listVersions)
	// One read for the install wizard: every live version of every app, with the
	// app attached, so a self-supplied component is pickable without a template.
	a.public("GET /api/v1/installables", a.listInstallables)
	a.adminScope("POST /api/v1/apps/{id}/versions", a.addVersion)
	a.adminScope("POST /api/v1/apps/{id}/versions/import-local", a.importLocalVersion)
	a.adminScope("POST /api/v1/apps/{id}/versions/import-upload", a.analyzeImportUpload)
	a.adminScope("POST /api/v1/apps/{id}/versions/import-upload/commit", a.commitImportUpload)
	a.adminScope("POST /api/v1/apps/{id}/versions/{ver}/{arch}/ban", a.banVersion)
	a.adminScope("POST /api/v1/apps/{id}/versions/{ver}/{arch}/lifecycle", a.lifecycleVersion)
	// Deleting is not the everyday lever — ban and lifecycle are — but a wrong build
	// has to be removable once nothing points at it any more.
	a.adminScope("DELETE /api/v1/apps/{id}/versions/{ver}/{arch}", a.deleteVersion)

	// Open-source APT delivery (phase 2)
	a.public("GET /api/v1/apt-apps", a.listAptApps)
	a.adminScope("GET /api/v1/apt-sources", a.listAptSources)
	a.adminScope("POST /api/v1/apt-sources", a.createAptSource)
	a.adminScope("DELETE /api/v1/apt-sources/{id}", a.deleteAptSource)

	// Artifact repository (FR-3.3)
	a.public("GET /api/v1/repo/{app}/{ver}/{arch}", a.downloadArtifact)
	a.public("GET /api/v1/repo/{app}/{ver}/{arch}/sig", a.downloadSignature)

	// Android in-app updates: one operator-published manifest and APK per product
	// line. The terminal app and the stream endpoint are separate packages, so each
	// gets its own feed rather than one document the other has to reject.
	a.public("GET /api/v1/android/endpoint/update", a.androidUpdateFor(androidEndpointFeed))
	a.public("GET /api/v1/android/endpoint/update/apk/{name}", a.downloadAndroidUpdateFor(androidEndpointFeed))

	// BOM (FR-3.2). GET /boms/{id} is the terminal's latest-manifest read.
	a.adminScope("GET /api/v1/boms", a.listBoms)
	a.adminScope("POST /api/v1/boms", a.createBom)
	a.adminScope("POST /api/v1/boms/import", a.importBom)
	a.public("GET /api/v1/boms/{id}", a.latestBom)
	a.adminScope("GET /api/v1/boms/{id}/versions", a.listBomVersions)
	a.adminScope("GET /api/v1/boms/{id}/versions/{ver}", a.getBom)
	a.adminScope("GET /api/v1/boms/{id}/versions/{ver}/export", a.exportBom)
	a.adminScope("POST /api/v1/boms/{id}/versions/{ver}/validate", a.validateBom)
	a.adminScope("POST /api/v1/boms/{id}/versions/{ver}/publish", a.publishBom)
	a.adminScope("POST /api/v1/boms/{id}/rollback", a.rollbackBom)
	a.adminScope("DELETE /api/v1/boms/{id}", a.deleteBom)
	a.adminScope("DELETE /api/v1/boms/{id}/versions/{ver}", a.deleteBomVersion)

	a.adminScope("GET /api/v1/discovery/agents", a.pendingAgents)
	a.adminScope("POST /api/v1/discovery/agents/{id}/claim", a.claimAgent)
	a.adminScope("POST /api/v1/discovery/agents/{id}/ignore", a.ignoreAgent)

	// UPnP renderers: discovered by SSDP, approved by the operator, then an ordinary
	// selectable output. adminScope because approval trusts a device on the LAN.
	a.adminScope("GET /api/v1/dlna/devices", a.dlnaDevices)
	a.adminScope("POST /api/v1/dlna/search", a.searchDLNA)
	a.adminScope("POST /api/v1/dlna/devices/{udn}/approve", a.approveDLNA)
	a.adminScope("POST /api/v1/dlna/devices/{udn}/ignore", a.ignoreDLNA)
	a.adminScope("DELETE /api/v1/dlna/devices/{id}", a.forgetDLNA)
	// The merged network list is what 播放设备管理 reads: DLNA renderers and AirPlay speakers in
	// one table, one enabled column each, no second approval anywhere. Reading it is a playback
	// concern, not an admin one — the page shows it to anyone who can see the device list.
	a.playScope("GET /api/v1/devices/network", a.networkDevices)

	// AirPlay speakers: found by an mDNS browse, registered as switched-off outputs of the machine
	// running the server, and driven by a sidecar process. adminScope for the same reason renderers
	// are: these calls trust a device the LAN advertised, and pairing starts a process. Activation,
	// renaming and volume are not here — a speaker's device row is a host-node row, so the ordinary
	// /nodes/{id}/devices endpoints already serve it.
	a.adminScope("GET /api/v1/airplay/devices", a.airPlaySpeakers)
	a.adminScope("POST /api/v1/airplay/search", a.searchAirPlay)
	a.adminScope("POST /api/v1/airplay/devices/{id}/ignore", a.ignoreAirPlay)
	a.adminScope("DELETE /api/v1/airplay/devices/{id}", a.forgetAirPlay)
	a.adminScope("POST /api/v1/airplay/devices/{id}/pair", a.startAirPlayPairing)
	a.adminScope("GET /api/v1/airplay/devices/{id}/pair", a.airPlayPairStatus)
	a.adminScope("POST /api/v1/airplay/devices/{id}/pair/pin", a.sendAirPlayPairingPIN)
	a.adminScope("POST /api/v1/airplay/devices/{id}/pair/cancel", a.cancelAirPlayPairing)
	a.adminScope("POST /api/v1/airplay/devices/{id}/password", a.setAirPlayPassword)
	a.adminScope("POST /api/v1/airplay/devices/{id}/compat", a.setAirPlayCompat)
	a.adminScope("DELETE /api/v1/airplay/devices/{id}/credential", a.clearAirPlayCredential)

	// Agent registration consumes a token; reports and command polling verify node secrets.
	a.adminScope("POST /api/v1/nodes/token", a.issueToken)
	a.adminScope("GET /api/v1/nodes/install-info", a.installInfo)
	a.adminScope("GET /api/v1/nodes/token/{token}", a.tokenStatus)
	// SSH-assisted onboarding: probe confirms the host key before install.
	a.adminScope("POST /api/v1/nodes/ssh/probe", a.sshProbe)
	a.adminScope("POST /api/v1/nodes/ssh/install", a.sshInstall)
	a.adminScope("GET /api/v1/nodes/ssh/jobs/{id}", a.sshInstallStatus)
	a.public("POST /api/v1/nodes/register", a.registerNode)
	a.adminScope("POST /api/v1/nodes/restore", a.restoreNode)
	a.playScope("GET /api/v1/nodes", a.listNodes)
	// The console map's one aggregate read. Administrator tier because it carries the
	// full node rows; a play session keeps using the endpoints its own tier exposes.
	a.adminScope("GET /api/v1/topology", a.topology)
	a.adminScope("GET /api/v1/nodes/{id}", a.getNode)
	// Path has a trailing /history segment: a literal 4th segment ("metrics") would
	// collide with the wildcarded GET /api/v1/nodes/token/{token}, since neither wins.
	a.adminScope("GET /api/v1/nodes/{id}/metrics/history", a.nodeMetricsHistory)
	a.adminScope("PATCH /api/v1/nodes/{id}", a.patchNode)
	a.adminScope("DELETE /api/v1/nodes/{id}", a.deleteNode)
	a.adminScope("POST /api/v1/nodes/{id}/authorize", a.authorizeNode)
	a.adminScope("POST /api/v1/nodes/{id}/revoke", a.revokeNode)
	a.public("POST /api/v1/nodes/{id}/heartbeat", a.heartbeat)
	a.public("POST /api/v1/nodes/{id}/snapshot", a.snapshot)
	a.adminScope("POST /api/v1/nodes/{id}/commands", a.createCommand)
	a.adminScope("POST /api/v1/nodes/{id}/upgrade", a.nodeUpgrade)
	a.adminScope("POST /api/v1/nodes/{id}/power", a.nodePower)
	a.adminScope("POST /api/v1/nodes/{id}/devices/{hw}/activate", a.nodeDeviceActivate)
	a.adminScope("PATCH /api/v1/nodes/{id}/devices/{hw}", a.nodeDeviceRename)
	a.playScope("GET /api/v1/nodes/{id}/devices/{hw}/dsp", a.nodeDeviceDSP)
	a.adminScope("PUT /api/v1/nodes/{id}/devices/{hw}/dsp", a.setNodeDeviceDSP)
	a.adminScope("PATCH /api/v1/nodes/{id}/devices/{hw}/dsd", a.setNodeDeviceDSDMode)
	a.adminScope("PATCH /api/v1/nodes/{id}/devices/{hw}/volume-mode", a.setNodeDeviceVolumeMode)
	a.playScope("GET /api/v1/dsp/presets", a.dspPresets)
	// Saving a curve under a name is an operator's act, so it is admin-gated like the device write.
	a.adminScope("POST /api/v1/dsp/presets", a.dspPresetSave)
	a.adminScope("DELETE /api/v1/dsp/presets/{id}", a.dspPresetDelete)
	a.adminScope("POST /api/v1/nodes/{id}/apt-sources/apply", a.applyAptSources)
	// GET node sub-resources are dispatched through one single-segment wildcard
	// instead of separate literal routes: a literal "/nodes/token/{token}" would
	// otherwise ambiguity-conflict with "/nodes/{id}/apps" (and friends) because
	// the literal and wildcard cross at different positions. The token route is
	// strictly more specific, so it still wins for /nodes/token/{token}. The
	// wildcard uses handler-specific node, playback or administrator guards.
	a.public("GET /api/v1/nodes/{id}/{sub}", a.nodeSubresource)
	a.public("POST /api/v1/commands/{id}/result", a.commandResult)

	// Agent console proxies (any method; GET is not audited).
	a.adminScope("/api/v1/nodes/{id}/console/{rest...}", a.consoleProxy)
	a.adminScope("/api/v1/nodes/{id}/local/api/{rest...}", a.localAPIProxy)

	// Jobs (FR-3.5 / FR-3.10): the agent advances and annotates its own jobs
	// without a credential; starting one is an operator action.
	a.adminScope("POST /api/v1/jobs", a.createJob)
	a.public("GET /api/v1/jobs", a.listJobs)
	a.public("GET /api/v1/jobs/{id}", a.getJob)
	a.public("POST /api/v1/jobs/{id}/advance", a.advanceJob)
	a.public("POST /api/v1/jobs/{id}/phases", a.reportPhase)
	a.public("POST /api/v1/jobs/{id}/rollback-complete", a.rollbackComplete)

	// License (FR-6)
	a.adminScope("GET /api/v1/license", a.getLicense)
	a.adminScope("GET /api/v1/license/receipt", a.getLicenseReceipt)
	a.adminScope("POST /api/v1/license/activate", a.activateLicense)

	// Audit (FR-7.2)
	a.adminScope("GET /api/v1/audit", a.listAudit)
	a.adminScope("GET /api/v1/audit/export", a.exportAudit)

	// Alerts (FR-7.1)
	a.adminScope("GET /api/v1/alerts", a.listAlerts)
	a.adminScope("POST /api/v1/alerts/{id}/ack", a.ackAlert)
	a.adminScope("POST /api/v1/alerts/{id}/resolve", a.resolveAlert)
	a.adminScope("POST /api/v1/alerts/ack-all", a.ackAllAlerts)
	a.adminScope("POST /api/v1/alerts/scan", a.scanAlerts)

	// GPG keys / trust root (NFR-S2). The trust root is the public half of the
	// signing pair, so it stays downloadable without a session.
	a.adminScope("GET /api/v1/keys", a.listKeys)
	a.adminScope("POST /api/v1/keys/import", a.importKey)
	a.adminScope("POST /api/v1/keys/{id}/trust-root", a.setTrustRoot)
	a.public("GET /api/v1/keys/trust-root.asc", a.exportTrustRoot)

	// Staged rollouts (FR-3.5)
	a.adminScope("GET /api/v1/rollouts", a.listRollouts)
	a.adminScope("POST /api/v1/rollouts", a.createRollout)
	a.adminScope("GET /api/v1/rollouts/{id}", a.getRollout)
	a.adminScope("POST /api/v1/rollouts/{id}/advance", a.advanceRollout)
	a.adminScope("DELETE /api/v1/rollouts/{id}", a.deleteRollout)

	// Version convergence: server self-update + fleet auto-iteration.
	a.adminScope("GET /api/v1/update/status", a.updateStatus)
	a.adminScope("POST /api/v1/update/check", a.updateCheck)
	a.adminScope("POST /api/v1/update/apply", a.updateApply)
	a.adminScope("POST /api/v1/update/auto", a.updateAuto)
	// The upgrade policy the administrator answers once, plus the two controls the
	// overview offers on top of it.
	a.adminScope("POST /api/v1/update/follow", a.updateFollowSet)
	a.adminScope("POST /api/v1/update/follow/freeze", a.updateFollowFreeze)
	a.adminScope("POST /api/v1/update/follow/retry", a.updateFollowRetry)
	a.adminScope("GET /api/v1/update/fleet", a.updateFleet)
	a.adminScope("POST /api/v1/update/fleet/policy", a.updateFleetPolicy)
	a.adminScope("POST /api/v1/update/fleet/converge", a.updateFleetConverge)
	a.adminScope("POST /api/v1/update/fleet/{id}/retry", a.updateFleetRetry)

	// Media library: SMB mounts are operator configuration, the scanned catalog
	// is what a paired player reads.
	a.adminScope("GET /api/v1/mounts", a.listMounts)
	a.public("/api/v1/mcp", a.mcpEndpoint)
	a.adminScope("GET /api/v1/settings/agent-tokens", a.listAgentTokens)
	a.adminScope("POST /api/v1/settings/agent-tokens", a.createAgentToken)
	a.adminScope("DELETE /api/v1/settings/agent-tokens/{id}", a.deleteAgentToken)
	a.adminScope("POST /api/v1/mounts", a.addMount)
	a.adminScope("GET /api/v1/mounts/{id}", a.getMount)
	a.adminScope("PATCH /api/v1/mounts/{id}", a.patchMount)
	a.adminScope("POST /api/v1/mounts/{id}/test", a.testMount)
	// Remote (WebDAV) sources: the picker runs before a row exists, so the test and
	// browse routes take credentials in the body and never store them.
	a.adminScope("POST /api/v1/mounts/remote/test", a.testRemoteMount)
	a.adminScope("POST /api/v1/mounts/remote/browse", a.browseRemoteMount)
	a.adminScope("GET /api/v1/mounts/{id}/browse", a.browseMount)
	// Baidu Netdisk: OAuth flow and folder browser.
	a.adminScope("POST /api/v1/mounts/baidu/auth", a.baiduAuth)
	a.adminScope("POST /api/v1/mounts/baidu/token", a.baiduToken)
	a.adminScope("POST /api/v1/mounts/baidu/browse", a.baiduBrowse)
	a.adminScope("POST /api/v1/mounts/local/browse", a.browseLocalDirectory)
	a.adminScope("DELETE /api/v1/mounts/{id}", a.withLibraryMaintenance(a.deleteMount))
	a.adminScope("POST /api/v1/mounts/{id}/mount", a.mountShare)
	a.adminScope("POST /api/v1/mounts/{id}/unmount", a.unmountShare)
	a.adminScope("POST /api/v1/mounts/{id}/scan", a.scanMount)
	a.adminScope("GET /api/v1/mounts/{id}/scan/progress", a.scanProgress)
	a.adminScope("POST /api/v1/mounts/{id}/archive", a.archiveMount)
	// USB discovery confirm-first: a new volume only files a pending card; the
	// operator mounts it, ignores it (remembered by UUID) or restores the prompt.
	a.adminScope("GET /api/v1/volumes/discoveries", a.listDiscoveredVolumes)
	a.adminScope("POST /api/v1/volumes/{uuid}/mount", a.mountDiscoveredVolume)
	a.adminScope("POST /api/v1/volumes/{uuid}/ignore", a.ignoreDiscoveredVolume)
	a.adminScope("POST /api/v1/volumes/{uuid}/unignore", a.unignoreDiscoveredVolume)
	a.playScope("GET /api/v1/library/browse", a.browseLibrary)
	a.playScope("GET /api/v1/library/search", a.searchLibrary)
	a.playScope("GET /api/v1/library/browse/live", a.browseLibraryLive)
	a.playScope("POST /api/v1/library/live/index", a.indexLibraryLive)
	a.playScope("GET /api/v1/library/related", a.relatedAlbums)
	a.playScope("GET /api/v1/library/select", a.selectLibraryTracks)
	a.playScope("GET /api/v1/library/album-keys", a.libraryAlbumKeys)
	a.playScope("POST /api/v1/library/select-albums", a.selectAlbums)
	a.playScope("GET /api/v1/library/artist-index", a.artistIndex)
	a.playScope("GET /api/v1/library/new-albums", a.libraryNewAlbums)
	a.playScope("GET /api/v1/library/stats", a.libraryStats)
	// Live scan progress for the global banner: the per-source scan routes are
	// adminScope, so the play tier needs this read-only summary of running scans.
	a.playScope("GET /api/v1/library/scans", a.libraryScans)
	a.playScope("GET /api/v1/tracks", a.listTracks)
	a.playScope("GET /api/v1/tracks/{id}", a.getTrack)
	a.public("GET /api/v1/tracks/{id}/lyrics", a.getTrackLyrics)
	// Terminals render album art straight from the server, so cover bytes stay
	// open; the hashes are content-addressed and expose nothing on their own.
	a.public("GET /api/v1/covers/{hash}", a.getCover)
	a.public("GET /api/v1/covers/{hash}/{size}", a.getCoverSized)

	// ZAT push playback and per-device queues. queue/next, prev and jump are
	// public because the terminal drives them from its own local UI, and GET
	// play/queue are polled by the agent; everything else here is the console.
	a.playScope("GET /api/v1/playback/devices", a.listPlaybackDevices)
	a.playScope("POST /api/v1/playback/handoff", a.playbackHandoff)
	a.playScope("POST /api/v1/nodes/{id}/play", a.playTrack)
	a.playScope("POST /api/v1/nodes/{id}/stop", a.stopPlay)
	a.playScope("POST /api/v1/nodes/{id}/pause", a.pausePlay)
	a.playScope("POST /api/v1/nodes/{id}/resume", a.resumePlay)
	a.playScope("POST /api/v1/nodes/{id}/seek", a.seekPlay)
	a.playScope("POST /api/v1/nodes/{id}/volume", a.setNodeVolume)
	a.playScope("POST /api/v1/nodes/{id}/device", a.setNodeDevice)
	// Sleep timer stops playback at a deadline; per-node and persisted.
	a.playScope("PUT /api/v1/nodes/{id}/sleep", a.setSleepTimer)
	a.playScope("DELETE /api/v1/nodes/{id}/sleep", a.cancelSleepTimer)
	// Per-node playback queue (GET goes through the {sub} wildcard).
	a.playScope("PUT /api/v1/nodes/{id}/queue", a.setNodeQueue)
	a.playScope("POST /api/v1/nodes/{id}/queue/enqueue", a.enqueueTrack)
	a.playScope("POST /api/v1/nodes/{id}/queue/batch", a.enqueueTracks)
	a.public("POST /api/v1/nodes/{id}/queue/next", a.queueNext)
	a.public("POST /api/v1/nodes/{id}/queue/prev", a.queuePrev)
	a.public("POST /api/v1/nodes/{id}/queue/jump", a.queueJump)
	a.playScope("POST /api/v1/nodes/{id}/queue/mode", a.setQueueMode)
	// 随意听 rides the queue tier rather than becoming a mode of its own: it appends
	// ordinary entries, so terminals, handoff and the four modes mean what they did.
	a.playScope("POST /api/v1/nodes/{id}/radio/start", a.startRadio)
	a.playScope("POST /api/v1/nodes/{id}/radio/draft", a.draftRadio)
	a.playScope("POST /api/v1/nodes/{id}/radio/commit", a.commitRadio)
	a.playScope("POST /api/v1/nodes/{id}/radio/block", a.blockRadio)
	a.playScope("GET /api/v1/nodes/{id}/radio/status", a.radioStatus)
	a.playScope("POST /api/v1/nodes/{id}/radio/settings", a.setRadioPrefs)
	a.playScope("POST /api/v1/nodes/{id}/radio/stop", a.stopRadio)
	a.playScope("POST /api/v1/nodes/{id}/queue/remove", a.removeQueueItem)
	a.playScope("POST /api/v1/nodes/{id}/queue/move", a.moveQueueItem)
	a.adminScope("POST /api/v1/nodes/{id}/server-endpoint", a.pushServerEndpoint)

	// Playlists + play history (music-centric console).
	a.playScope("GET /api/v1/history", a.listHistory)
	a.playScope("POST /api/v1/history/hide", a.hideHistory)
	// P1-3 tail: the recent-listening shortlist rides the same play tier as the
	// hide verb — both are a listener tidying their own history surface, while
	// the whole-table clear stays admin-only.
	a.playScope("POST /api/v1/history/pin", a.setHistoryPin)
	a.adminScope("DELETE /api/v1/history", a.clearHistory)
	a.playScope("GET /api/v1/listening", a.listListening)
	a.playScope("GET /api/v1/favorites", a.listFavorites)
	a.playScope("GET /api/v1/favorites/select", a.selectFavoriteTracks)
	a.playScope("GET /api/v1/favorites/albums", a.listFavoriteAlbums)
	a.playScope("GET /api/v1/favorites/state", a.favoriteState)
	a.playScope("PUT /api/v1/favorites", a.saveFavorite)
	a.playScope("DELETE /api/v1/favorites", a.deleteFavorite)
	a.playScope("GET /api/v1/playlists", a.listPlaylists)
	a.playScope("POST /api/v1/playlists", a.createPlaylist)
	a.playScope("GET /api/v1/playlists/{id}", a.getPlaylist)
	a.playScope("PATCH /api/v1/playlists/{id}", a.renamePlaylist)
	a.playScope("DELETE /api/v1/playlists/{id}", a.deletePlaylist)
	a.playScope("POST /api/v1/playlists/{id}/items", a.addPlaylistItems)
	a.playScope("PUT /api/v1/playlists/{id}/items", a.setPlaylistItems)
	a.playScope("DELETE /api/v1/playlists/{id}/items/{pos}", a.removePlaylistItem)
	a.playScope("POST /api/v1/playlists/{id}/push", a.pushPlaylist)

	// Root-level distribution downloads and self metrics. /metrics/server sits
	// outside /api/v1, so the session cookie (Path=/api/v1) cannot reach it; it is
	// the operator curl endpoint documented in INSTALL.md and carries no library,
	// node-identity or credential data.
	a.public("GET /dl/{name}", a.downloadDist)
	a.public("GET /metrics/server", a.serverMetrics)
}

func (a *API) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"service":        "hifihub-server",
		"version":        metrics.Version,
		"signature_mode": a.cfg.SignatureMode,
		"play_gate":      a.cfg.PlayGateEnabled,
		"platform":       runtime.GOOS,
	})
}

// --- helpers ---

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type apiError struct {
	Code          string         `json:"code"`
	Message       string         `json:"message"`
	Error         *string        `json:"error,omitempty"`
	Detail        string         `json:"detail,omitempty"`
	TraceID       string         `json:"trace_id"`
	MessageCode   string         `json:"message_code"`
	MessageParams map[string]any `json:"message_params,omitempty"`
}

func newAPIError(code, message, detail string) apiError {
	return apiError{Code: code, Message: message, Detail: detail, TraceID: uuid.NewString(), MessageCode: "errors." + code}
}

// The original diagnostic strings and legacy codes are never translated.
func writeErr(w http.ResponseWriter, status int, code, message, detail string) {
	writeJSON(w, status, newAPIError(code, message, detail))
}

// fail preserves the legacy status/code contract while giving known service
// errors a more specific localized summary, including wrapped sentinel errors.
func fail(w http.ResponseWriter, err error, fallback ...string) {
	status, code := http.StatusBadRequest, "bad_request"
	switch {
	case errors.Is(err, catalog.ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, license.ErrInactive), errors.Is(err, task.ErrNodeUnauthorized):
		status, code = http.StatusConflict, "license_required"
	case errors.Is(err, library.ErrLibraryBusy):
		// Mount lifecycle and probe operations now fast-fail while a scan commits;
		// the console shows the dictionary line and offers a retry.
		status, code = http.StatusConflict, "library_busy"
	}
	body := newAPIError(code, err.Error(), "")
	if len(fallback) > 0 && fallback[0] != "" {
		code = fallback[0]
	}
	body.MessageCode = "errors." + serviceErrorCode(err, code)
	var input *inputError
	if errors.As(err, &input) {
		body.MessageParams = input.params
	}
	writeJSON(w, status, body)
}

// writeError keeps the management API's original error field and adds the
// standard envelope. Callers with product-owned text use writeErrorCode;
// callers holding an error use writeServiceError before losing its identity.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeErrorCode(w, status, statusErrorCode(status), msg)
}

func writeErrorCode(w http.ResponseWriter, status int, code, msg string, params ...map[string]any) {
	if code == "" {
		code = statusErrorCode(status)
	}
	body := newAPIError(code, msg, "")
	body.Error = &body.Message
	if len(params) > 0 {
		body.MessageParams = params[0]
	}
	writeJSON(w, status, body)
}

func writeServiceError(w http.ResponseWriter, status int, err error, fallback ...string) {
	code := statusErrorCode(status)
	if len(fallback) > 0 && fallback[0] != "" {
		code = fallback[0]
	}
	var params map[string]any
	var input *inputError
	if errors.As(err, &input) {
		params = input.params
	}
	writeErrorCode(w, status, serviceErrorCode(err, code), err.Error(), params)
}

// writeServiceErrorDetail is writeServiceError with an operator-facing diagnostic detail added
// to the envelope; the console renders the dictionary line for the code plus this detail.
func writeServiceErrorDetail(w http.ResponseWriter, status int, err error, detail string, fallback ...string) {
	code := statusErrorCode(status)
	if len(fallback) > 0 && fallback[0] != "" {
		code = fallback[0]
	}
	var params map[string]any
	var input *inputError
	if errors.As(err, &input) {
		params = input.params
	}
	body := newAPIError(serviceErrorCode(err, code), err.Error(), detail)
	body.Error = &body.Message
	body.MessageParams = params
	writeJSON(w, status, body)
}

func statusErrorCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusRequestTimeout:
		return "request_timeout"
	case http.StatusConflict:
		return "conflict"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusUnsupportedMediaType:
		return "unsupported_media_type"
	case http.StatusUnprocessableEntity:
		return "unprocessable_entity"
	case http.StatusTooManyRequests:
		return "too_many_requests"
	case http.StatusBadGateway:
		return "bad_gateway"
	case http.StatusServiceUnavailable:
		return "service_unavailable"
	case http.StatusGatewayTimeout:
		return "gateway_timeout"
	default:
		return "internal_error"
	}
}

// inputError carries authored validation metadata without changing its legacy
// diagnostic string. Parameter values remain data, never HTML or translation keys.
type inputError struct {
	code, diagnostic string
	params           map[string]any
}

func (e *inputError) Error() string { return e.diagnostic }

func invalidInput(code, diagnostic string, params ...map[string]any) error {
	err := &inputError{code: code, diagnostic: diagnostic}
	if len(params) > 0 {
		err.params = params[0]
	}
	return err
}

// Classify by error identity only, never by matching translated sentences or
// user-supplied text. Unknown errors retain an operation/status-level summary.
func serviceErrorCode(err error, fallback string) string {
	var input *inputError
	if errors.As(err, &input) {
		return input.code
	}
	switch {
	case errors.Is(err, catalog.ErrNotFound):
		return "not_found"
	case errors.Is(err, license.ErrInactive):
		return "license_required"
	case errors.Is(err, task.ErrNodeUnauthorized):
		return "node_unauthorized"
	case errors.Is(err, node.ErrPlaying):
		return "node_playing"
	case errors.Is(err, node.ErrLocalNode):
		return "local_node_no_agent"
	case errors.Is(err, commands.ErrHostChangeRefused):
		return "host_change_refused"
	case errors.Is(err, commands.ErrPlaying):
		return "upgrade_playing"
	case errors.Is(err, commands.ErrPlayingInstall):
		return "install_playing"
	case errors.Is(err, update.ErrBusy):
		return "update_busy"
	case errors.Is(err, rollouts.ErrRingBusy):
		return "rollout_ring_busy"
	case errors.Is(err, zatserver.ErrNotConnected):
		return "zat_not_connected"
	case errors.Is(err, zatserver.ErrPowerUnknown):
		return "power_action_invalid"
	case errors.Is(err, zatserver.ErrPowerUnsupported):
		return "power_unsupported"
	case errors.Is(err, zatserver.ErrAudioBackendUnavailable):
		return "audio_backend_unavailable"
	case errors.Is(err, zatserver.ErrInvalidDeviceKey):
		return "invalid_playback_device"
	case errors.Is(err, zatserver.ErrUnknownDevice):
		return "unknown_audio_device"
	case errors.Is(err, localaudio.ErrUnknownDevice):
		return "local_device_unavailable"
	case errors.Is(err, zatserver.ErrDeviceNotActivated):
		return "device_not_activated"
	case errors.Is(err, zatserver.ErrNoSession):
		return "no_playback_session"
	case errors.Is(err, zatserver.ErrQueueEmpty):
		return "queue_empty"
	case errors.Is(err, zatserver.ErrQueueEnd):
		return "queue_end"
	case errors.Is(err, zatserver.ErrQueueIndex):
		return "queue_index_invalid"
	case errors.Is(err, zatserver.ErrMQACapability):
		return "mqa_unsupported"
	case errors.Is(err, zatserver.ErrMQADevice):
		return "mqa_device_requires_hw"
	case errors.Is(err, zatserver.ErrDoPCapability):
		return "dop_unsupported"
	case errors.Is(err, zatserver.ErrDoPDevice):
		return "dop_device_requires_hw"
	case errors.Is(err, zatserver.ErrDTSNoFFmpeg):
		// A DTS disc has no pure-Go decoder in this build: ffmpeg is not a preference, it is
		// the only thing that reads the format. Naming it beats "decode failed", which leaves
		// the operator looking at the music source instead of at the server package list.
		return "dts_ffmpeg_missing"
	case errors.Is(err, zatserver.ErrConvertNoFFmpeg):
		// The same dependency reached a format with no native decoder at all — MP3, OGG,
		// ADTS AAC, 32-bit float WAV. The music source is fine; the server package list is not.
		return "convert_ffmpeg_missing"
	case errors.Is(err, zatserver.ErrNeedsRescan):
		// ffmpeg converts to a rate and a channel count it has to be told: a row the scan
		// never probed that deeply needs a rescan, not a different decoder.
		return "play_needs_rescan"
	case errors.Is(err, library.ErrNotMounted):
		return "source_not_mounted"
	case errors.Is(err, library.ErrLibraryBusy):
		return "library_busy"
	case errors.Is(err, library.ErrInvalidLibraryBackup):
		return "backup_invalid"
	case errors.Is(err, library.ErrInvalidLibraryCleanup):
		return "cleanup_invalid"
	case errors.Is(err, library.ErrLibraryMaintenance):
		return "maintenance_failed"
	// A rejected per-source scan override is the same client mistake the global
	// card reports, so it reuses that dictionary entry instead of adding a code.
	case errors.Is(err, library.ErrAutoScanInterval), errors.Is(err, library.ErrAutoScanFlag):
		return "settings_autoscan_invalid"
	// A duplicate-folder confirmation whose list moved under the operator, or whose selection is
	// no longer a choice the review can make, is answered by re-reading the panel rather than by
	// writing something the operator never saw.
	case errors.Is(err, library.ErrDupDirsPreviewMismatch):
		return "dup_dirs_stale"
	case errors.Is(err, library.ErrDupDirsSelection):
		return "dup_dirs_selection_invalid"
	// A refused directory exclusion list is the same kind of client mistake as a bad
	// scan setting: the dictionary line says what the field is for, and the message
	// names the entry that was refused and why.
	case errors.Is(err, library.ErrIgnoreDirs):
		return "ignore_dirs_invalid"
	default:
		return fallback
	}
}

// clientIP extracts the remote host without the port.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// statusRecorder captures the response status for the audit middleware.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// auditSkip lists the mutations that report terminal state instead of an
// operation: a heartbeat every few seconds and a snapshot after every change.
// Together they were 94% of the audit table, which is what made the log unreadable.
// Liveness already shows on the terminal page, and an unauthenticated heartbeat
// still writes its own node_auth row, so nothing but the repetition is lost.
var auditSkip = map[string]bool{
	"POST /api/v1/nodes/{id}/heartbeat": true,
	"POST /api/v1/nodes/{id}/snapshot":  true,
}

// withAudit records every mutation (non-GET/HEAD). Detail carries only the
// method and path — never request bodies — so secrets are never logged.
func (a *API) withAudit(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.aud == nil || r.Method == http.MethodGet || r.Method == http.MethodHead || auditSkip[r.Pattern] {
			h(w, r)
			return
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		h(rec, r)
		actor := r.Header.Get("X-Actor")
		if actor == "" {
			actor = "admin"
		}
		target := r.PathValue("id")
		if target == "" {
			target = r.URL.Path
		}
		result := "ok"
		if rec.status >= 400 {
			result = "err"
		}
		e := domain.Audit{
			Actor:      actor,
			IP:         clientIP(r),
			Action:     r.Method,
			Target:     target,
			Detail:     r.Method + " " + r.URL.Path,
			Result:     result,
			DurationMS: time.Since(start).Milliseconds(),
		}
		if err := a.aud.Write(e); err != nil {
			slog.Warn("audit write failed", "err", err)
		}
	}
}

func decode(r *http.Request, v any) error {
	defer r.Body.Close()
	return json.NewDecoder(r.Body).Decode(v)
}

func jsonUnmarshalString(s string, v any) error {
	return json.Unmarshal([]byte(s), v)
}
