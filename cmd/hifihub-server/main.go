// Command hifihub-server is the Zephyr HiFi Kit management backend (FR-1..FR-9).
// This increment delivers the distribution core: catalog, artifact repository,
// BOM gates, node registry and the provision state machine with the play gate.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"hifihub/server/internal/airplay"
	"hifihub/server/internal/alerts"
	"hifihub/server/internal/api"
	"hifihub/server/internal/agenttokens"
	"hifihub/server/internal/aptsrc"
	"hifihub/server/internal/audit"
	"hifihub/server/internal/bom"
	"hifihub/server/internal/catalog"
	"hifihub/server/internal/commands"
	"hifihub/server/internal/config"
	"hifihub/server/internal/decode"
	"hifihub/server/internal/discovery"
	"hifihub/server/internal/dlna"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/keys"
	"hifihub/server/internal/library"
	"hifihub/server/internal/license"
	"hifihub/server/internal/metrics"
	"hifihub/server/internal/mount"
	"hifihub/server/internal/node"
	"hifihub/server/internal/repo"
	"hifihub/server/internal/rollouts"
	"hifihub/server/internal/serverpush"
	"hifihub/server/internal/signature"
	"hifihub/server/internal/store"
	"hifihub/server/internal/task"
	"hifihub/server/internal/update"
	"hifihub/server/internal/volume"
	"hifihub/server/internal/watch"
	"hifihub/server/internal/web"
	"hifihub/server/internal/zatserver"

	"hifihub/zat/mdns"
)

func main() {
	// "hifihub-server admin ..." manages a running instance over the control socket.
	// It must be dispatched before any boot work, or the CLI would open a second
	// database handle and contend with the service for its own channels.
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		os.Exit(adminMain(os.Args[2:]))
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg := config.Load()
	// ffmpeg 是安装期依赖（install.sh 会检测并自动补装，容器镜像内置，
	// start.ps1 缺失时给出安装命令）。启动时把解析到的可执行文件记一笔，
	// 缺失则点名警告：DSD→PCM 转换、网盘在线播放与没有原生解码器的格式（MP3/OGG/AAC）
	// 到时会明确报错，但管理与原生 S16LE 播放不受影响，所以不阻断启动。
	if path, ok := decode.FFmpegExecutable(); ok {
		slog.Info("ffmpeg ready", "path", path)
	} else {
		slog.Warn("未找到 ffmpeg：DSD→PCM 转换、网盘在线播放与 MP3/OGG/AAC 等格式播放需要它。Linux：apt-get install -y ffmpeg；Windows：winget install Gyan.FFmpeg；或用 HIFIHUB_FFMPEG 指向可执行文件后重启服务端")
	}
	if err := os.MkdirAll(cfg.ArtifactsDir, 0o755); err != nil {
		logger.Error("create artifacts dir", "err", err)
		os.Exit(1)
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		logger.Error("open store", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	verifier := signature.New(cfg.SignatureMode, cfg.GPGHome)
	cat := catalog.New(st)
	rp := repo.New(cfg.ArtifactsDir, verifier, repo.WithSigner(signature.NewSigner(cfg.SignatureMode, cfg.SigningGPGHome, cfg.SigningKey)))
	boms := bom.New(st, cat)
	nodes := node.New(st, cfg.OfflineAfter)
	lic := license.New(st, verifier)
	// Android terminals have no operator authorize step: grant seats to any
	// registered-but-unauthorized android node while seats remain.
	if seats, _, err := lic.SeatLimit(); err == nil {
		if ns, err := nodes.List(); err == nil {
			used, _ := nodes.AuthorizedCount()
			for _, n := range ns {
				if used >= seats {
					break
				}
				if n.Arch == "android" && !n.Authorized {
					if err := nodes.SetAuthorized(n.NodeID, true); err == nil {
						used++
						logger.Info("auto-authorized android terminal", "node", n.NodeID, "alias", n.Alias)
					}
				}
			}
		}
	}
	ks := keys.New(cfg.GPGHome, st)
	cmds := commands.New(st)
	aptSrc := aptsrc.New(st)
	agents := agenttokens.New(st)
	if err := aptSrc.Seed(); err != nil {
		logger.Warn("seed apt sources", "err", err)
	}
	if err := cat.SeedAptApps(); err != nil {
		logger.Warn("seed open-source apps", "err", err)
	}
	if err := cat.SeedCommercialApps(); err != nil {
		logger.Warn("seed commercial apps", "err", err)
	}
	if err := cat.SeedComponentLibrary(); err != nil {
		logger.Warn("seed component library", "err", err)
	}
	if err := cat.SeedAppOrigins(); err != nil {
		logger.Warn("seed app origins", "err", err)
	}
	aud := audit.New(st)
	alts := alerts.New(st, nodes, lic, cmds, cfg.DataDir)
	tasks := task.New(st, nodes, boms, cat, cfg.PlayGateEnabled, cfg.IdleWaitTimeout)
	rolls := rollouts.New(st, nodes, tasks, boms)
	met := metrics.New(cfg.DBPath)

	// Media library (SMB mounts + scanned tracks) and the ZAT push-playback
	// server: the Roon-like core of Zephyr HiFi Kit. Mount dirs are a
	// privileged, optional concern (kernel mount.cifs needs root), so create
	// them best-effort: the management core must start unprivileged. Each mount
	// point is created lazily at mount time by the library service.
	if err := os.MkdirAll(cfg.MountDir, 0o755); err != nil {
		logger.Warn("mount dir unavailable; SMB mounts require root", "dir", cfg.MountDir, "err", err)
	}
	if err := os.MkdirAll(cfg.MountCredDir, 0o700); err != nil {
		logger.Warn("mount cred dir unavailable", "dir", cfg.MountCredDir, "err", err)
	}
	// Album art used to live in SQLite, where production had accumulated 1.6 GB of
	// BLOBs: enough to make every library export fail its size cap and to keep
	// cover requests queueing behind the single pooled connection. Offloading is a
	// one-time, resumable upgrade; if it fails the service still serves the old
	// layout and retries on the next start, so it must not stop boot.
	if err := library.MigrateCovers(context.Background(), st.DB, cfg.CoversDir); err != nil {
		logger.Warn("offload album art from the database", "err", err)
	}
	mntMgr := mount.NewBackend(mount.ExecRunner{}, cfg.MountCredDir)
	lib := library.New(st, mntMgr, cfg.MountDir, cfg.CoversDir)
	alts.SetLibraryService(lib)
	// Remote (WebDAV) sources need two directories the local and SMB paths never use:
	// the key ring that seals their share credentials at rest, and a scratch root for the
	// few tags that cannot be read from an HTTP range. Set them before anything can scan,
	// including the interrupted-Resume below, or the first remote row stores its password
	// in plaintext and every later tag read fails. The key is created on first use, so a
	// server with no WebDAV source never writes one.
	lib.SetRemoteSources(cfg.SecretsDir, cfg.WebDAVDir, cfg.WebDAVConcurrency)
	// An AirPlay pairing result and a receiver's passcode are the same kind of secret as a WebDAV
	// password — needed in full at session start, never shown again — so they are sealed with the
	// same master.key and live in the same directory. A backup of <DataDir> therefore restores every
	// credential the server holds, and one without it says so instead of playing a speaker that
	// cannot be re-paired.
	nodes.SetAirPlaySecretsDir(cfg.SecretsDir)

	// A scan interrupted by a process restart resumes from its persisted walk
	// cursor instead of starting over (long NAS walks survive deployments).
	startInterruptedScanResume(lib, logger)

	// Timestamped duplicates — one file stored twice in the same folder under a name
	// that only differs by the `_YYYYMMDDHHMMSS` stamp a downloader appends — are
	// marked here, before the indexes that count them are built, so an upgraded
	// database answers with the deduped counts on its first request instead of
	// waiting for the next scan. A library whose marks are already current costs one
	// extra pass over the catalog rows and no writes.
	if err := lib.EnsureCopyMarks(context.Background()); err != nil {
		logger.Warn("copy marks", "err", err)
	}
	if err := lib.EnsureArtistIndex(context.Background()); err != nil {
		logger.Warn("artist index", "err", err)
	}
	if err := lib.EnsureTrackKeys(context.Background()); err != nil {
		logger.Warn("track keys", "err", err)
	}
	// Folders that hold the same recordings twice — an album on the NAS and again inside a
	// netdisk archive, or one 分卷 mirrored into another volume of the very same netdisk — are
	// collected here so 设置 → 源管理 has a list to review on the first boot after an upgrade
	// instead of after the next scan. The table is derived state: any scan that moves rows
	// rebuilds it, and nothing outside the review panel reads it.
	if err := lib.EnsureDupDirs(context.Background()); err != nil {
		logger.Warn("duplicate folders", "err", err)
	}
	zat := zatserver.New(cfg.ZATAddr, nodes, lib, st)
	// The ZAT source shares the platform leaf with the console: one key on the
	// host, one fingerprint for an operator to pin. A missing pair degrades to
	// plaintext rather than taking playback away.
	zatCert, zatCertErr := zatTLSCertificate(cfg)
	zat = zat.WithTLS(cfg.ZATTLS, zatCert)

	// Version convergence: self-upgrade from the release feed and poll terminals to
	// this server's version. Restart swaps the running unit via systemd; without
	// systemd the upgrade stages and waits for a manual restart.
	//
	// Feed selection is zero-configuration by design. An untouched instance reads the
	// official signed channel manifest, verified against the compiled-in publication
	// key, and falls back to the legacy GitHub Releases feed when that document is
	// simply unreachable — which is also the path an installation that predates signed
	// manifests keeps using. HIFIHUB_UPDATE_MANIFEST (or HIFIHUB_UPDATE_FEED pointing
	// at a *.json document) aims the same client at an internal mirror, and a plain
	// non-JSON HIFIHUB_UPDATE_FEED opts out of manifests entirely.
	var restart func() error
	if _, err := exec.LookPath("systemctl"); err == nil {
		restart = func() error {
			return exec.Command("systemctl", "restart", "hifihub-server.service").Start()
		}
	}
	trust, trustErr := update.EmbeddedTrustRoot()
	if trustErr != nil {
		logger.Error("解析内置发布公钥失败", "err", trustErr)
	}
	if cfg.ReleaseKeysFile != "" && trust != nil {
		if err := trust.LoadKeysFile(cfg.ReleaseKeysFile); err != nil {
			logger.Error("加载发布公钥文件失败，继续使用内置信任根", "err", err, "path", cfg.ReleaseKeysFile)
		}
	}
	for _, bad := range update.AddPublicAssetHost(cfg.ArtifactHosts) {
		logger.Warn("忽略非法的制品主机名", "host", bad)
	}
	feedURL := strings.TrimSpace(cfg.UpdateFeedURL)
	manifestURL := strings.TrimSpace(cfg.UpdateManifestURL)
	if manifestURL == "" && strings.HasSuffix(feedURL, ".json") {
		manifestURL, feedURL = feedURL, ""
	}
	legacy := update.NewFeed(feedURL)
	var feed update.Feed = legacy
	feedCacheDir := filepath.Join(cfg.DataDir, "update-feed")
	if manifestURL == "" && feedURL == "" && trust != nil && !trust.Empty() {
		// Nothing configured: the official signed channel.
		manifestURL = update.DefaultManifestURL(cfg.UpdateChannel)
	}
	if manifestURL != "" && trust != nil && !trust.Empty() {
		feed = update.NewManifestFeed(update.ManifestConfig{
			URL:      manifestURL,
			Channel:  cfg.UpdateChannel,
			CacheDir: feedCacheDir,
			Trust:    trust,
			Fallback: legacy,
			GOOS:     runtime.GOOS,
			GOARCH:   runtime.GOARCH,
		})
	} else if trust != nil && trust.Empty() {
		logger.Warn("本构建未内置发布公钥，签名清单源已停用，仅使用传统发布源")
	}
	upd := update.New(st, nodes, cmds, tasks, lic, verifier, feed, update.Options{
		Current:      metrics.Version,
		FeedURL:      feedURL,
		ManifestURL:  manifestURL,
		Channel:      cfg.UpdateChannel,
		SelfEnabled:  cfg.UpdateSelfEnabled,
		AutoApply:    cfg.UpdateAutoApply,
		FleetEnabled: cfg.UpdateFleetEnabled,
		Interval:     cfg.UpdateInterval,
		MaxParallel:  cfg.UpdateMaxParallel,
		MaxAttempts:  cfg.UpdateMaxAttempts,
		RingPercent:  cfg.UpdateRingPercent,
		DistDir:      cfg.DistDir,
		StageDir:     cfg.UpdateStageDir,
		FeedCacheDir: feedCacheDir,
		GOOS:         runtime.GOOS,
		GOARCH:       runtime.GOARCH,
		Restart:      restart,
		// The policy question the console asks once. HIFIHUB_UPDATE_MODE answers it for
		// fleet-managed instances; otherwise an explicitly set HIFIHUB_UPDATE_AUTO counts
		// as the answer and a silent one leaves the choice pending.
		FollowMode:        cfg.UpdateFollowMode,
		AutoApplyExplicit: cfg.UpdateAutoApplyExplicit,
		FollowSoakHours:   cfg.UpdateSoakHours,
	})
	alts.SetUpdateService(upd)

	var agentDiscovery *discovery.Service
	if cfg.DiscoveryEnabled && cfg.MDNSEnabled {
		agentDiscovery, err = discovery.New(filepath.Join(cfg.DataDir, "discovery-ignored.json"))
		if err != nil {
			logger.Error("load agent discovery ignore state", "err", err)
			os.Exit(1)
		}
	}

	// UPnP renderers are found by SSDP searches and driven over SOAP. Enabling this registers
	// the renderers the operator already approved, so they are selectable before the first
	// search completes.
	var dlnaDiscovery *dlna.Service
	if cfg.DLNAEnabled {
		dlnaDiscovery, err = zat.EnableDLNA(cfg.DLNAInterval, filepath.Join(cfg.DataDir, "dlna-ignored.json"))
		if err != nil {
			logger.Error("load dlna renderer ignore state", "err", err)
			os.Exit(1)
		}
		// A renderer is handed a URL rather than a stream of bytes, so playing to one needs a
		// listener the device can dial. This is the only inbound audio port in the product, and
		// it is a separate bind from the management API on purpose: the paths it serves are
		// tokens this process minted, never files, and it needs no exemption on the port that
		// serves settings, mounts and audit logs.
		//
		// A failure to bind is a warning, not an exit: the console and every other output still
		// work, the renderers stay listed, and a play says so instead of the server refusing to
		// start because a port was taken.
		if err := zat.EnableDLNAStream(cfg.DLNAStreamAddr, cfg.DLNAStreamHost, listenPort(cfg.ListenAddr)); err != nil {
			logger.Warn("dlna audio pull endpoint", "addr", cfg.DLNAStreamAddr, "err", err)
		}
	}

	// AirPlay speakers are found by a DNS-SD browse and fed by a sidecar process running on this
	// machine, which makes one an output of the host rather than a node: its device row sits beside
	// the sound cards, the 播放设备管理 switch gates it, and its queue is keyed the same way.
	// Enabling it republishes the speakers already switched on, so they are selectable before the
	// first browse completes.
	//
	// A failure is a warning rather than an exit, because AirPlay is one output among several: a
	// server with no cliairplay installed, or one started on a platform the sidecar is not published
	// for, still plays through its DAC and its terminals, and the console reports why.
	var airplayDiscovery *airplay.Service
	if cfg.AirPlayEnabled {
		airplayDiscovery, err = zat.EnableAirPlay(zatserver.AirPlayConfig{
			Interval:   cfg.AirPlayInterval,
			IgnorePath: filepath.Join(cfg.DataDir, "airplay-ignored.json"),
			Sidecar:    cfg.Cliairplay,
			SidecarDir: executableDir(),
			// The per-instance id is what a pairing is computed from: a receiver pairs with this
			// sender, so a DACP id that changed on restart would silently invalidate every
			// ceremony the operator completed.
			IdentitySeed: cfg.DiscoveryID,
			IfaceIP:      cfg.AirPlayInterface,
			PublishIP:    cfg.AirPlayPublishIP,
		})
		if err != nil {
			logger.Warn("airplay outputs", "err", err)
		}
	}

	a := api.New(cfg, api.Deps{
		Cat: cat, Repo: rp, Boms: boms, Nodes: nodes, Tasks: tasks,
		License: lic, Keys: ks, Audit: aud, Alerts: alts, Commands: cmds, AptSrc: aptSrc,
		Rollouts: rolls, Metrics: met, Library: lib, ZAT: zat, Update: upd, Discovery: agentDiscovery, Agents: agents,
	})

	// Root mux: REST API under /api/v1/, agent distribution files under /dl/,
	// self metrics under /metrics/, embedded management console at /.
	mux := http.NewServeMux()
	mux.Handle("/api/v1/", a.Handler())
	mux.Handle("/dl/", a.Handler())
	mux.Handle("/metrics/", a.Handler())
	mux.Handle("/", web.Handler(func() string {
		language, err := lib.GetSettingsLanguage()
		if err != nil {
			return "zh-CN"
		}
		return language
	}))
	// One compression layer in front of every console transport: SSE, range
	// reads and /dl/ artifacts pass through, JSON and static text get gzipped.
	root := web.Gzip(mux)

	// Console transports. Both are optional: a failure here must not stop the
	// plain listener, because on a single-host install the loopback path is still
	// the documented way in.
	console, err := openConsoleTLS(cfg, root)
	if err != nil {
		logger.Error("console https listener unavailable, administrator access stays loopback-only",
			"addr", cfg.HTTPSAddr, "err", err)
	}
	// The fingerprint is what the CLI prints and what the settings page shows, so a
	// user can compare it against the browser warning before trusting the leaf.
	if console != nil {
		a.SetConsoleTLS(console.cert)
	}
	// Only the socket carries the local-channel mark: it is the one transport where
	// an operator who has lost the password can still prove control of the host.
	control, err := openControlSocket(cfg, api.LocalAdminChannel(root))
	if err != nil {
		logger.Warn("control socket unavailable, the on-host admin CLI cannot reach this instance",
			"socket", cfg.ControlSocket, "err", err)
	}
	// The redirect is only installed once a TLS listener actually exists, so a
	// browser is never sent to a port that refuses connections. Whether it acts on
	// a given request is decided per request, so the console can move the switch
	// without a restart.
	plain := http.Handler(root)
	if console != nil {
		plain = api.BrowserHTTPSRedirectLive(cfg, a.HTTPSRedirectEnabled)(root)
	}

	// baseCtx is the parent of every request context on the main listener. Without
	// it, http.Server.Shutdown only stops accepting and then *waits* for handlers
	// that are holding a connection open — the console's device-event long poll, a
	// /dl/ download a terminal is still reading — which is why every restart logged
	// shutdown err="context deadline exceeded" and the handlers were cut off without
	// a chance to clean up (send STOP, release a pull session, checkpoint). Cancelling
	// baseCtx first turns those handlers back; Shutdown then finishes promptly.
	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()

	srv := newHTTPServer(baseCtx, cfg.ListenAddr, plain)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Server-driven address configuration: when a terminal is offline (for
	// example after the server's DHCP address changed), push our reachable
	// address to its local console. The agent proves its identity first.
	// A non-production instance sharing a database copy must opt out (HIFIHUB_ENDPOINT_PUSH=false):
	// the agent persists what it receives, so a throwaway boot can strand a real
	// terminal on an address that stops existing.
	if cfg.EndpointPushEnabled {
		go pushLoop(ctx, nodes, cfg, func() serverpush.Transport {
			return serverpush.Transport{Mode: zat.TLSPolicy(), SPKI: zat.TLSPin()}
		})
	} else {
		slog.Info("server endpoint push disabled by configuration")
	}
	// Recover saved music sources after a reboot (Windows loses its SMB session).
	go reconnectSources(ctx, lib)
	// Incremental rescan of the configured music folders: the same update-mode
	// walk the settings page triggers by hand, so a copied-in album indexes itself
	// instead of waiting for an operator. The environment supplies the startup
	// default interval and the kill switch; each music source carries its own switch
	// and interval, edited on its row in the settings page. The loop shares the single
	// scan slot with manual scans and the resume above, and re-arms only after a pass
	// finishes.
	lib.SetAutoScanDefaults(library.AutoScanOptions{
		Enabled:  cfg.LibraryAutoScan,
		Interval: cfg.LibraryScanInterval,
	})
	// Lyric levels are the file's own tags, then a sidecar beside it, then LRCLIB. The
	// last one only runs for a track the first two could not answer, and it identifies
	// this build the way the service asks callers to, because a community database has
	// to be able to tell a player from a scraper. A lookup that fails is cached as
	// "not yet known" and retried on a schedule, never while playback waits.
	lib.SetLyricsOptions(library.LyricsOptions{
		Online:    cfg.LyricsOnline,
		Base:      cfg.LyricsBase,
		UserAgent: "ZephyrMusic/" + metrics.Version,
		Gap:       cfg.LyricsGap,
	})
	// Sources added before the per-source row existed store "follow the global
	// card", which no page can show or edit any more. Convert them once, at boot, to
	// what that card was actually enforcing; the statement is idempotent, so a repeat
	// start changes nothing. The library logs how many rows it converted.
	if _, err := lib.MigrateAutoScanDefaults(); err != nil {
		slog.Warn("音乐源自动扫描设置换算失败，旧数据按启用处理", "err", err)
	}
	// decodable is derived from two facts: the native decoder set stored per row, and
	// whether this process can run ffmpeg. The first is only known at scan time, the
	// second only at boot, so the index is reconciled here once before any scan or
	// browse reads it. Rows indexed before the convertible column existed are rebuilt
	// by the same statement, which is what makes an MP3 already on disk show up as
	// playable without a full rescan.
	if n, err := lib.SyncConvertibleDecodable(); err != nil {
		slog.Warn("可转换曲目可播状态对账失败，界面按索引原样显示", "err", err)
	} else if n > 0 {
		slog.Info("已按 ffmpeg 可用性更新可播状态", "tracks", n)
	}
	go lib.AutoScanLoop(ctx)

	// Scratch janitor for the cloud sources' tag-reading temp files. Every
	// materialisation removes its own tags-* file on all paths, so this is only
	// the backstop for residue whose writer is gone — a crashed or power-cycled
	// server, like the 2026-12 Baidu read hang that left a tags-*.mp4 past 1 GiB
	// on disk. Its age thresholds sit far above every in-flight read timeout, so
	// a live download is never collected mid-copy.
	go lib.StartScratchJanitor(ctx)

	// USB volume monitoring: watches for removable drives and auto-registers them
	// as music sources. The watcher is platform-specific (udev on Linux, volume
	// enumeration on Windows). A nil watcher means the platform doesn't support
	// it; the library still works, just without removable sources.
	if volWatcher, err := volume.NewWatcher(); err != nil {
		slog.Warn("USB 卷监控不可用", "platform", "unsupported", "err", err)
	} else {
		volMgr := volume.NewManager(volWatcher, lib, 800*time.Millisecond)
		go func() {
			slog.Info("USB 卷监控已启动", "platform", runtime.GOOS)
			volMgr.Run(ctx)
		}()
	}

	// File system watch: monitors local and removable sources for changes and
	// triggers incremental scans. Network sources (WebDAV, Baidu) are not watched;
	// they continue to use scheduled incremental scans.
	if watchMgr, err := watch.NewManager(watch.DefaultConfig(), lib); err != nil {
		slog.Warn("文件监听不可用", "err", err)
	} else {
		lib.SetWatchStarter(watchMgr)
		go func() {
			<-ctx.Done()
			watchMgr.Close()
		}()
		slog.Info("文件监听已启动")
	}

	// Album covers follow the lyrics' shape with the same politeness: the file's own picture,
	// then a sidecar, then Cover Art Archive for the release the tags name, then a
	// MusicBrainz search that has to survive the album's own metadata. Nothing is written
	// that cannot pass the confidence bar, a rate limit is retried rather than answered, and
	// Deezer — the one source nobody has verified for third-party clients — stays off.
	lib.SetCoverOptions(library.CoverOptions{
		Online:       cfg.CoversOnline,
		AutoFill:     cfg.CoversAutoFill,
		Deezer:       cfg.CoversDeezer,
		MBBase:       cfg.CoversMBBase,
		CAABase:      cfg.CoversCAABase,
		UserAgent:    "ZephyrMusic/" + metrics.Version,
		Gap:          cfg.CoversGap,
		Batch:        cfg.CoversBatch,
		PassInterval: cfg.CoversPassInterv,
		MinScore:     cfg.CoversMinScore,
	})
	go lib.CoverFillLoop(ctx)

	if agentDiscovery != nil {
		go agentDiscovery.Run(ctx, func(p discovery.Pending) bool {
			return nodes.EnrollmentKnown(p.Fingerprint, p.IP)
		})
	}
	if dlnaDiscovery != nil {
		go dlnaDiscovery.Run(ctx)
	}
	if airplayDiscovery != nil {
		go airplayDiscovery.Run(ctx)
	}

	go backgroundLoop(ctx, nodes, tasks, alts)
	go updateLoop(ctx, upd, cfg.UpdateInterval)

	go func() {
		// Bind before advertising: a TXT record that names a port nobody opened
		// would strand terminals on a dead address, and the /24 fallback would keep
		// picking the same dead address out of the record.
		if err := zat.Listen(); err != nil {
			logger.Error("zat server", "err", err)
			return
		}
		if zatCertErr != nil {
			logger.Error("zat tls certificate unavailable, transport follows the policy",
				"policy", zat.TLSPolicy(), "err", zatCertErr)
		}
		logger.Info("zat server listening",
			"addr", zat.Addr(),
			"tls", zat.TLSPolicy(),
			"spki", zat.TLSPin())
		advertiseZAT(ctx, cfg, zat.Addr(), logger)
		if err := zat.Serve(ctx); err != nil {
			logger.Error("zat server", "err", err)
		}
	}()

	go func() {
		logger.Info("hifihub-server listening",
			"addr", cfg.ListenAddr,
			"db", cfg.DBPath,
			"artifacts", cfg.ArtifactsDir,
			"dist", cfg.DistDir,
			"signature_mode", cfg.SignatureMode,
			"play_gate", cfg.PlayGateEnabled)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server", "err", err)
			stop()
		}
	}()

	if console != nil {
		go func() {
			logger.Info("console https listening",
				"addr", console.ln.Addr().String(),
				"source", console.cert.Source,
				"expires", console.cert.NotAfter.Format(time.RFC3339),
				"sha256", console.cert.Fingerprint,
				"urls", strings.Join(consoleEndpoints(cfg), " "))
			if err := console.serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("console https server", "err", err)
				stop()
			}
		}()
	}
	if control != nil {
		go func() {
			logger.Info("control socket listening", "socket", control.path)
			if err := control.serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("control socket server", "err", err)
				stop()
			}
		}()
	}

	<-ctx.Done()
	logger.Info("shutting down")
	// Release the request contexts first, so a handler that is long-polling or
	// streaming returns on its own instead of making Shutdown burn its deadline.
	cancelBase()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		// Still timed out: name it, then drop the remaining connections instead of
		// letting systemd escalate to SIGKILL with cleanup half done.
		logger.Error("shutdown", "err", err)
		if cerr := srv.Close(); cerr != nil {
			logger.Warn("forced server close", "err", cerr)
		}
	}
	if console != nil {
		if err := console.shutdown(shutdownCtx); err != nil {
			logger.Error("console shutdown", "err", err)
		}
	}
	if control != nil {
		if err := control.shutdown(shutdownCtx); err != nil {
			logger.Error("control socket shutdown", "err", err)
		}
	}
	// Last, after the decoders are gone. The WebDAV stream proxy is a loopback listener that
	// only exists because a play asked for it; leaving it bound means a supervisor restart
	// finds the old process's port, and a still-running ffmpeg keeps pulling bytes from a
	// server that has already said goodbye.
	if err := lib.CloseRemoteSources(); err != nil {
		logger.Error("remote stream shutdown", "err", err)
	}
}

// startInterruptedScanResume walks the scan the previous process left half-done.
// It claims the single scan slot first, exactly like a manual scan does, so the
// scheduled incremental pass sees the slot busy and skips this round instead of
// queueing a second walk of the same source behind the resume on the scan lock.
// It reports the mount it was asked to resume and whether that mount got the slot;
// without a persisted cursor there is nothing to resume and nothing is claimed.
func startInterruptedScanResume(lib *library.Service, logger *slog.Logger) (string, bool) {
	mid, _, ok := lib.InterruptedScan()
	if !ok {
		return "", false
	}
	if !lib.MarkScanStarted(mid) {
		logger.Info("startup scan resume skipped: another scan is running", "mount", mid)
		return mid, false
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		defer lib.FinishScan(mid)
		if _, err := lib.ScanChangesForAPI(ctx, mid, false); err != nil {
			logger.Warn("resume interrupted scan", "mount", mid, "err", err)
		}
	}()
	return mid, true
}

// updateLoop drives version convergence on its own cadence: one immediate pass
// at boot, then every interval. Tick self-checks the feed (auto-applying when
// enabled and idle) and iterates the fleet toward this server's version.
func updateLoop(ctx context.Context, upd *update.Service, interval time.Duration) {
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	upd.Tick(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			upd.Tick(ctx)
		}
	}
}

// backgroundLoop sweeps stale nodes offline, re-checks jobs waiting for idle
// and refreshes the deduplicated alert rules.
func backgroundLoop(ctx context.Context, nodes *node.Service, tasks *task.Service, alts *alerts.Service) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	cleanupTicker := time.NewTicker(6 * time.Hour)
	defer cleanupTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if n, err := nodes.SweepOffline(); err == nil && n > 0 {
				slog.Info("marked nodes offline", "count", n)
			}
			// An AirPlay speaker's online window lapses without a write, so the sweep is the
			// only thing that can tell the console its picker entry is now a dead end.
			if err := nodes.SweepAirPlayPresence(); err != nil {
				slog.Warn("airplay presence sweep", "err", err)
			}
			if _, err := alts.Scan(); err != nil {
				slog.Warn("alert scan", "err", err)
			}
			jobs, err := tasks.List("")
			if err != nil {
				continue
			}
			for _, j := range jobs {
				if j.State == domain.JobWaitingIdle {
					if _, err := tasks.Advance(j.ID); err != nil {
						slog.Warn("recheck waiting job", "job", j.ID, "err", err)
					}
				}
			}
		case <-cleanupTicker.C:
			// Delete resolved/acknowledged alerts and audit rows older than 30 days.
			cutoff := time.Now().AddDate(0, 0, -30).Unix()
			if n, err := alts.Cleanup(cutoff); err != nil {
				slog.Warn("alert cleanup", "err", err)
			} else if n > 0 {
				slog.Info("cleaned up old alerts and audit rows", "count", n)
			}
		}
	}
}

// pushLoop periodically offers the current server address to offline terminals.
// The transport callback is read per push because the leaf key can be reissued while
// the process runs (a new LAN address grows the SAN set), and a stale pin in a
// terminal's state file is a lockout.
func pushLoop(ctx context.Context, nodes *node.Service, cfg config.Config, transport func() serverpush.Transport) {
	last := map[string]time.Time{}
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		pushOffline(ctx, nodes, cfg, last, transport)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func pushOffline(ctx context.Context, nodes *node.Service, cfg config.Config, last map[string]time.Time, transport func() serverpush.Transport) {
	ns, err := nodes.List()
	if err != nil {
		return
	}
	for _, n := range ns {
		if !n.Authorized || n.Secret == "" || n.IP == "" || n.Status == "online" {
			continue
		}
		if time.Since(last[n.NodeID]) < 45*time.Second {
			continue
		}
		last[n.NodeID] = time.Now()
		go func(n domain.Node) {
			pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			res, err := serverpush.Push(pctx, n.NodeID, n.IP, n.Secret, listenPort(cfg.ListenAddr), listenPort(cfg.ZATAddr), transport())
			if err != nil {
				slog.Debug("server endpoint push", "node", n.NodeID, "ip", n.IP, "err", err)
				return
			}
			if res.Changed {
				slog.Info("server endpoint pushed", "node", n.NodeID, "url", res.ServerURL)
			}
		}(n)
	}
}

// advertiseZAT announces the ZAT source as _zephyr-audio._tcp.local so a terminal
// can find this server in one multicast round-trip instead of sweeping its /24.
// UDP/5353 is often already held by avahi or Bonjour and some hosts have no
// multicast-capable interface, so a failure is only a warning: the signed
// /api/v1/discover probe (PROTOCOL.md §4) still works, which is why the discovery
// endpoint is never gated on this.
func advertiseZAT(ctx context.Context, cfg config.Config, zatAddr string, logger *slog.Logger) {
	if !cfg.MDNSEnabled {
		logger.Info("mdns advertisement disabled by configuration")
		return
	}
	zatPort := listenPort(zatAddr)
	if zatPort == 0 {
		logger.Warn("mdns: cannot read the bound ZAT port, terminals will use subnet discovery", "addr", zatAddr)
		return
	}
	adv, err := mdns.Start(ctx, mdns.Params{
		Instance:     cfg.DiscoveryID,
		HostLabel:    cfg.MDNSHostname,
		ZATPort:      zatPort,
		HTTPPort:     listenPort(cfg.ListenAddr),
		ProtoVersion: zatserver.ProtoVersion(),
		Caps:         zatserver.AdvertisedCodecs(),
	})
	if err != nil {
		logger.Warn("mdns: publish _zephyr-audio._tcp, terminals will fall back to subnet discovery", "err", err)
		return
	}
	logger.Info("mdns advertisement live",
		"service", adv.Instance()+"."+mdns.ServiceType,
		"domain", mdns.Domain,
		"txt", strings.Join(adv.TXT(), " "))
}

// executableDir is where the running server binary lives, which is the directory a release bundle
// puts its sidecars in. An empty answer means "do not look beside the binary", leaving PATH and
// HIFIHUB_CLIAIRPLAY — a go-run or a systemd unit with an odd WorkingDirectory still finds the
// sidecar the usual way.
func executableDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

func listenPort(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(p)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// newHTTPServer builds a listener-bound HTTP server whose requests inherit
// baseCtx. Keeping the construction in one place is what lets a test prove that
// cancelling the base context unblocks a held request before Shutdown's deadline.
func newHTTPServer(baseCtx context.Context, addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
	}
}

// reconnectSources restores shares whose saved state is mounted. Failures are
// retried a few times because a NAS may still be booting when the server starts.
func reconnectSources(ctx context.Context, lib *library.Service) {
	for attempt := 1; attempt <= 3; attempt++ {
		rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		attempted, restored, failures := lib.Reconnect(rctx)
		cancel()
		if attempted > 0 {
			slog.Info("music sources reconnect", "attempt", attempt, "attempted", attempted, "restored", restored, "failed", len(failures))
		}
		for _, f := range failures {
			slog.Warn("music source reconnect failed", "err", f)
		}
		if len(failures) == 0 || ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}
