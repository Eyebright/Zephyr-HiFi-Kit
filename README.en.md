# Zephyr HiFi Kit

**和风HiFi音乐播放套件 · Version 1.29 · Release tag `v1.29`**

[Language selection](README.md) · [繁體中文](README.zh-Hant.md) · [简体中文](README.cn.md) · [Installation guide](INSTALL.md) · [Changelog](CHANGELOG.md)

Zephyr HiFi Kit connects music files, a searchable library and local or network playback devices. The server reads local directories or NAS shares, provides an embedded web console, manages playback queues, plays through the server host's own default output on Windows and Linux, and streams audio through ZAT (Zephyr Audio Transport). It also provides terminal enrollment, software delivery, licensing and maintenance.

Servers target Linux amd64/arm64 and Windows amd64. Linux audio terminals use ALSA; Android terminals use AAudio. **Both the Linux and Windows server can play through the system default output directly and can also stream to remote terminals; the Windows side is not an automatically registered system service.**

## What is new in 1.29

1.29 turns the home "猜你喜欢" (Recommended for you) panel into a real recommendation board: it auto-drafts a batch on open, understands whole albums, lets you veto rows for good, and never leaves an empty board after a push — and the queue's radio block stops evaporating when you edit the list:

- The home tab is renamed from "随意听" to "猜你喜欢": opening the panel auto-drafts one batch (a once-per-device-per-unit gate, no retry on failure); the draft grows an album-granularity unit that expands whole records (skipping queued tracks, one album per artist, cover and total duration riding along); ticking rows and "push selected" lands them at the queue tail, while "play these" starts the station or tail-appends onto the live one — never a second.
- Row-level "don't recommend this again": one vote per track, one per whole album; the veto list lives inside the radio's existing single state row (capped at 300, oldest evicted, surviving a stop), the refused row drops on the spot while the same draft backfills the gap, and no re-roll or widening ever brings it back.
- No empty window after pushing: both push verbs immediately draft the next batch on success, so the home board greets you with a fresh slate instead of the cold-start line; a successful push also throws the queue drawer open on the spot.
- Consistent queue echoes: remove/move/batch/enqueue all answer with the same radio block the queue poll carries — deleting a row no longer wipes the console's radio panel — and clearing the whole queue now stops the radio session and its drafts.
- History drill-down rows adopt the file-library action set with batch selection (select all / invert / add / push), while pin and hide collapse into trailing icon keys; the settings wording aligns to "which pool radio draws from".
- Guards & baseline: five new veto/HTTP-loop assertions and a block stub in the fake endpoint; 1,129 frontend guard tests green, the Go suite fully green (`CGO_ENABLED=0`), the build idempotent across 20 byte-identical outputs, CACHE_VERSION v2768348930, the boot-size ratchet landing at 312,738 B gz.
## What is new in 1.28 (past release)

1.28 puts the upgrade chain back on the server itself and makes the console keys event-driven: auto-follow upgrades are productized onto the settings update card, transport keys stop waiting for polling, and the radio finally queues before it plays:

- Auto-follow upgrades: server self-update becomes a one-time policy — 0-step follow, an observation window with a manual-defer state, freeze/unfreeze and retry; the policy row, badge and one-time ask live on the settings "About" card, and the home page's duplicate follow card is retired with its recovery buttons migrated onto that card.
- Event-driven transport keys: pause/resume settles from the POST's own echo, the server pushes a payload-less `playback` hint over the shared SSE trunk (coalesced single-flight re-reads), and the 1-second status poll re-arms as a 4-second safety net while the live stream is up; resume is lifted out of the library-maintenance write-lock queue and DLNA control actions get a whole-round 3-second budget.
- Three radio fixes: an idle station start no longer skips the unplayed tail — radio tracks queue behind what is already there; the home entry joins the "Recently played" tab row (switch and three stat tiles share one painter with the queue bar); the first batch is queued first via `radio/draft` (15-minute expiry) and only commits when you press "play these".
- Console polish: the sidebar's doubled separator collapses to one, the advanced-maintenance button joins the tab row at the right, that row's separator moves above the buttons with a 14px head gap, maintenance cards are reordered by read frequency, and the date fields' 220px width finally sticks — pinned on a block box instead of an ignored inline label.
- Guards & baseline: new style pins for the separator's top-line/no-bottom-line, the head gap, the sidebar un-rule and the block-level date field; the boot-size ratchet lands at 308,323 B gz and CACHE_VERSION moves to v3801261457.
- Regression: 1,126 frontend guard tests green, the Go suite fully green (`CGO_ENABLED=0`), version-code audit all five sites on one number, the build idempotent across 20 byte-identical outputs, brandicon drift-free; every deploy re-checked in a live browser viewport.
## What is new in 1.27 (past release)

1.27 takes weight off the console's first paint and gives the address bar something to hold: the player bar, favorites and library engines leave the synchronous bundle for on-demand "islands", and views finally become URLs you can bookmark and reload into:

- Islands for the boot surface: the three engines split into dedicated chunks (island-player/favorites/library), and the library island is fetched only when the library is first opened; the synchronous island bundle shrinks from 40.4 KB to 25.8 KB gz and the total synchronous boot payload is back to 299.6 KB gz. An end-to-end case caught — and fixed — the mobile bottom bar's dead first tap on Library (a bare call into a not-yet-loaded island).
- View URL routing: views and library tabs are addressable via `?view=…&tab=…`; bookmarks and reloads land on the same screen, pairing deep links keep precedence (`?pair=`), and browser back closes drawers and layers first — once the stack empties it exits the console. Offline reloads still get the cached shell (the navigation query allowlist covers only view/tab/pair; foreign keys like ?token= are never intercepted).
- Build & guard chain: the i18n-before-vite step coupling is fixed — one build reaches its fixed point instead of `--idempotent` hiding a second-pass correction; plus a boot-budget ratchet (down-only, refreshing the baseline is itself a review), four island-bridge invariant tests, island-glue unit tests, and a coverage matrix pinning four artifacts across four assertion layers.
- Settings rework: the backup and restore cards merge into one danger-zone card (controls and ids untouched), the two data-cleanup rows get mutually exclusive wording, a by-date "message center" purge joins them (same validation and task pipeline as the operation log), and the License section folds into "About" with its deep links migrated. Along the way a December-era regression died: the cleanup confirm text unconditionally read the orphan-cover preview, so the two kinds without one threw a TypeError before the dialog and never sent the request.
- Old ledger settled: the player bar's favorite-album menu (`#pb-favorite-album/menu`), which had no production generator left, is retired — three dead engine branches, two test stubs and four orphan i18n keys, with a reverse pin keeping it from creeping back.
- Regression: 1,081 frontend guard tests pass, the Go suite is fully green, the version-code audit reports all five sites on the same number, the build is idempotent across 20 byte-identical outputs, and the Playwright e2e run finishes 125 passed + 1 pre-existing skip.
## What is new in 1.26 (past release)

1.26 hands the upgrade chain's long tail to the administrator: the Maintenance section gains a version-iteration health card and an upgrade-leftover scrub card, so redundant records that were never reclaimed before finally have a surface that reports them — and deletes them on request:

- Version-iteration health: one aggregate endpoint folds the server's current version, the fleet's version spread and laggards, and distribution artifacts redundant against the live release into a single card — which terminals sit behind, which packages can go.
- Upgrade-leftover scrub: a whitelisted sweep that previews with a token; nothing deletes without the SCRUB word and an unchanged manifest. Three file lines — update staging, the online-play feed cache, redundant dist packages — plus three record lines: stale update-node rows (removed or long-offline terminals), overdue unconfirmed USB candidates, and overdue command/task history (record rows past a 30-day window; history tables only terminal states past 90 days).
- The browse cache reports only: it converges with the library generation on its own, so the card shows its rows and bytes without ever offering it for deletion — and ordinary browsing cannot invalidate a preview.
- History tables never auto-delete: command and job history are pruned only by explicit choice; the operation log stays as before — a 30-day background cleanup plus the existing date-picked manual clear in settings.
- Regression: 1,074 frontend guard tests (1,030 web console + 44 agent) pass, the Go suite is fully green, and the Playwright e2e run passes end to end.
## What is new in 1.25 (past release)

1.25 turns "just press shuffle" into something that actually keeps playing: the library runs its own station, every pick explains itself, and both preferences move into settings and retune the live session — plus an old hole in random sampling that affected the whole library:

- Shuffle-radio arrives: `radio/start`, `radio/status` and `radio/stop` on the play scope, backed by a selection core that computes explainable score terms before turning them into weights (floored at 0.1, because an unfloored cooling turns into a hard exclusion) and draws without replacement. Per-artist batch quota with a hard cross-batch gap, an album spacing window, a new-music quota carried over between batches and multiplicative cooling for recently heard tracks all apply; when constraints clash they surrender in a fixed order, and the scope (source / artist / album / genre) is never relaxed. The candidate pool reuses the random-browse shuffle key and takes the first 1,200 rows, so one seed reproduces one pool, and the tracks table gains a single `last_radio_pick_at` column instead of a new table.
- Every pick says why: each queue row trails its artist–album subtitle with a closed-set reason token (genre / never heard / same artist / campaign …). Stalls are split into exhausted pool, read failure and full queue — only the first earns a "back to the whole library" pointer in the live line beside the switch, and a pass that quietly widened past the genre scope says so — while a slice that runs dry is re-cut with a fresh seed, so a session is no longer capped by the pool.
- Both preferences live in settings and take effect immediately: scope and novelty move from the queue panel to Settings → Admin & preferences, stored in the browser. `radio/settings` retunes the running session instead of restarting it (a restart would wipe the runway counter and reason table), the client sends only the axis name, and a terminal temporarily missing from the device list is retuned through the node id its own session carries.
- Genres are reconciled first, and untagged tracks still get airtime: 262 raw genre values collapse into 135 logical ones, with the browse panel and filters, the radio pool and its narrowing and similar-album recommendations all reading that one key, and the "same genre" rung matching membership instead of a substring. A purely derived genre hint inherits dominant corroborating evidence; in radio, side B is only reached once side A runs dry, corroboration scores half and never poses as a genre, and the campaign axis runs on an explicit word list plus a `track_campaign` table.
- An old sampling bug is fixed: the `library_shuffle` sort key was missing its murmur3 finalisation, so with shared id prefixes "take the smallest N" really took an adjacent block — the first 200 of 1,000 same-prefix ids covered 8 of 40 artists and now covers 39–40. The random browse page and random draws use the same key and benefit too.
- Interface and website: the connection status chip moves from the top-right corner into the sidebar footer, the contact line collapses to `©2026 Zephyr.HK` followed by an envelope icon, and on narrow screens it rides along with the drawer pinned to its lower edge. The landing page is rebuilt with a standalone download centre (13 items with real byte sizes and SHA256 checksums), four scenario cards and a five-dimension comparison table.
- Regression: the full Go suite passes, all 1,067 front-end guard cases (1,023 console + 44 endpoint-side) pass, and the end-to-end suite is green.

## What is new in 1.24 (past release)

1.24 reconciles "listed in the library" with "actually playable": formats this build has no native decoder for now play through an ffmpeg PCM fallback, the playable flag returns to being a derived value, and the bit-perfect claim stops resting on the terminal's own acknowledgement:

- Four more formats play: MP3, ADTS AAC, OGG Vorbis and 32-bit float WAV used to sit greyed out and unselectable. When opening a file fails and ffmpeg can turn it into PCM, the server falls back to that path — start, progress, seeking and queue advance behave as with any other format, on local files and network shares alike, and the CUE sample window survives the conversion chain.
- The format fact is kept apart from the host dependency: a track records whether its format can be converted while playability becomes derived, reconciled both ways against this machine's ffmpeg on every start — install it and restart to make rows selectable, remove it and they go back, and natively decodable rows are never revoked, with no full rescan needed. Library backups carry the field, restoring onto another server recomputes playability from that machine's ffmpeg, and backups written before the column still restore.
- A missing dependency says so up front: when the conversion path cannot find ffmpeg, the play request answers immediately with "this format needs ffmpeg, please install it and retry" and names the format, in Simplified, Traditional and English alike, instead of failing part-way through. Rows the probe recognised as audio but could not measure ask for a rescan of that source.
- The bit-perfect claim is withdrawn where it never applied: the terminal's ack only speaks for its own DAC write, so the server drops the claim for any play it converted — at setup and on every seek reopen — and the web console, the Android terminal's local console, the stream endpoint app and the Windows remote all read that single verdict and mark the play as converted. Only a stream that really carries a DSD rate calls itself DSD→PCM.
- Strict sessions admit these tracks: a `strict` bit-perfect session plays a track whose only path is conversion rather than refusing it, since there is no better candidate to prefer; the existing EQ hard-lock is untouched.
- Regression: all 48 Go packages pass and the 1,039 front-end guard cases (995 console + 44 endpoint-side) are green. End-to-end acceptance ran in an isolated instance against a snapshot of the production library on the server itself — 57 convertible rows reconciled between 55,286 and 55,229 playable both ways, converted playback with zero underruns and working seeks, strict mode admitting the track, and backup export and restore reconciled per host — all without touching the system ffmpeg.

## What is new in 1.23 (past release)

1.23 polishes the navigation and status surfaces: deep library paths collapse into a one-line breadcrumb that expands in place, scan progress takes a single row instead of three, and the connect-address list follows the server's live IP:

- Collapsed library breadcrumbs: drilling into deep folders condenses the path to "first segment … last two segments current segment" — the ellipsis expands the full path in place and collapses again, stepping back to a middle segment resets the expansion, the current segment is the page title itself, and every segment carries a 44 px touch target on phones.
- One-line scan banner: each scanning source now occupies a single row — icon, source name, phase and percent over a 2 px hairline bar; clicking the row expands the walked/added/updated counters in place, failed sources expand themselves and turn red, and the banner no longer covers the global-search dropdown during a scan.
- Connect addresses follow the machine: the "About → how to connect" list reads the server's live listening addresses instead of a snapshot frozen at certificate issuance, so after the host's LAN address changes the page shows the new one immediately and the retired address no longer takes a slot.
- Regression: all 1,035 front-end guard cases (993 console + 42 endpoint-side) and the server-side `api` TLS contract tests pass; all three changes were swap-deployed to the LAN instance and reviewed on real hardware.

## What is new in 1.22 (past release)

1.22 overhauls how the playback console feels while making the USB-exclusive output path bit-perfect: global search, optimistic interactions and adaptive netdisk buffering land, the badge no longer lights only for MQA/DoP, and the Android endpoint can now pass MQA streams bit-for-bit to hardware-unfolding DACs:

- Bit-perfect badge on the exclusive path: PCM tracks light the badge as soon as the endpoint claims the DAC over usbfs at unity volume with EQ off (previously only MQA/DoP streams showed it); lowering software volume clears it automatically since soft gain rewrites the bits, while MQA/DoP — which bypass the volume entirely — stay exempt from the gate.
- MQA hardware-unfolding passthrough: the endpoint's USB diagnostics page carries a per-DAC "this DAC unfolds MQA in hardware" confirmation, on by default and revocable, remembered per device identity (descriptor serial, falling back to VID:PID); a confirmed endpoint hot-advertises the capability over the heartbeat and the server routes MQA tracks to the raw usbfs path, widening the 16-bit core into 32-bit words by lossless left-alignment so the DAC itself lights its MQA indicator. Unconfirmed devices stay refused rather than played as noise.
- Global search in the top bar: one box queries albums, artists, tracks, playlists and devices at once through a single three-way server request, with tiered hit ranking, cover thumbnails, keyword highlighting, Ctrl/⌘K to focus and recent queries echoed back in the empty box.
- Interaction states across the console: transport keys, volume and seek paint optimistic feedback instantly and roll back with a reason on failure; double-clicking the volume icon mutes and tints the whole button amber, with the tooltip teaching the gesture; clearing splits into two gears — one click drops the unplayed tail, a double click wipes the table outright with no confirmation dialog; easily undone actions (favorites, playlist removals) return a visible undo receipt; disclosure and sort states are mirrored for assistive tech.
- Netdisk playback rides out throttle dips: SETUP advertises each stream's buffer ceiling and the terminal widens its PCM queue to match, while the server tiers the pre-buffer and pump ceiling by measured throughput — Baidu's burst-then-throttle pattern is absorbed by the buffer instead of stuttering.
- Regression: the zatserver, zatclient, usbplayer and androidcore suites are green, the five-site version-code audit gate agrees, all 1,028 front-end guard cases pass, and a DMP-A6 + SMSL end-to-end run played an MQA track bit-perfect with zero underruns; the console revamp was swapped onto the LAN instance and signed off on real hardware.

## What is new in 1.21 (past release)

1.21 is the unified front-end release: console requests, realtime and the spectrum engine collapse into single-source modules, admin views load on demand, the first paint sheds over a third of its weight, and the site gains day/night theming plus a kiosk surface and an Android remote shell:

- Single-source core: the new `frontend/` workspace and its design tokens are the shared truth for console and site, committed build output guarded by a CI drift gate; ApiCore's conditional GET reuses 304 responses as the same parsed object with zero payload, and play-tier sessions are hard-blocked from every admin endpoint before fetch under a two-way route-drift test.
- Realtime and traffic: one SSE dispatcher suspends event-attached polling while live and falls back automatically when degraded. Measured on a 60-second admin window: −59% requests, −70% bytes versus the previous build, with the degraded fallback matching the old behavior request for request.
- Lean first paint: terminal and settings bundles load on demand (placeholder plus retry cards), five screens are island-ized with classic assets retired, and i18n splits into boot/admin blocks — synchronous first-load payload drops from 464.9 to 298.3 KB gz (−36%) with DOM contracts and precache coverage unchanged.
- The spectrum canvas engine ships as its own module: retheming rebuilds LUTs and gradients while the waterfall history survives, and real-browser frame cost matches the old engine within 0.1 ms (p95 0.30 ms).
- Terminals: the agent console gains a `?surface=kiosk` TV surface with its own transport panel and zero default-surface leakage, and the new `android-remote/` Capacitor shell mirrors MediaSession to drive playback endpoints directly.
- Front-end cache: `CACHE_VERSION` is now recomputed from a content fingerprint.
- Regression: 1,026 node guard tests (agent 42 included), Go web/api suites, a byte-stable 17-artifact build, zero dead keys, Playwright 109 passed / 1 skipped; the three browser-side rechecks (304 reuse, admin request counts, spectrum frame cost) are closed with measurements.

## What is new in 1.18 (past release)

1.18 is the batch that makes installs land, upgrades survive and the old line retire cleanly: the server upgrade moved out of the request context into a detached job, the duplicate-folder review went bulk, the add-terminal wizard is now SSH-only, numeric registration codes left with the server channel that issued them, and the legacy Android terminal tree retired — the stream endpoint is now the only Android product:

- Backgrounded server upgrade: `POST /update/apply` answers 202 once the gates pass while a detached job downloads, verifies and swaps the 40+ MB package; the console polls the status through applying → restarting → the new version. A slow link can no longer abort the download at the browser's 120-second timeout (the root cause of the v1.22 `context canceled` failure), and a second click mid-upgrade gets a clear in-flight notice.
- Bulk duplicate-folder review: select-group, select-all-pending and clear-selection, with handled groups folded into a counted summary — no more tick-by-tick review on thousand-row libraries.
- APT source URLs stop overflowing: the source address cell and key metadata wrap on narrow screens instead of shoving whole rows past the phone viewport.
- SSH-only add-terminal wizard: the manual-command path, architecture picker, install-command copy and the Android numeric-code hint were deleted with their three-locale strings.
- Numeric registration codes retired: `digits`/`arch` on `/nodes/token` and the numeric gate in the shared Android core are gone; dual-handshake discovery with a one-click claim is the only enrolment path.
- Legacy Android tree retired: `android/` (`hk.zephyr.terminal`), its build script, CI jobs and the server's `/api/v1/android/update*` terminal feeds were deleted. Only the stream endpoint (`android-endpoint/`, `hk.zephyr.connect`) ships now, built locally with its own version line and manifest feed. The shared Go core and the full endpoint build chain re-verified green.
- Front-end cache: console scripts and styles changed, so `sw.js` raises `CACHE_VERSION` to v121.
- Regression: 908 console guard tests, 9 script guards, both versionCode audit anchors agree; the touched Go packages and the agent's `androidcore`/`config` tests are green.

## What is new in 1.17 (past release)

1.17 is a navigation, library-hygiene and Android-update-channel batch: detail pages that take over the content region now mirror into browser history, duplicate folders found by a scan get reviewed one group at a time, the server access switches move back into Settings, and the terminal app and the stream endpoint each get their own validated OTA feed:

- Detail-page back stack: an album page, a playlist page and Open folder now each stack a page layer in the browser's history, so the back key, the Android back gesture and the in-page Back button walk the same stack. One back closes exactly one layer, and a drawer or modal on top closes first while the page underneath stays put.
- Open folder leads back: the folder screen that 打开文件夹 lands on now carries a `‹ album title` row above its breadcrumb, ellipsized within the row, so browsers without a back gesture still have a way home. Album-to-similar-album hops do not stack, so Back still returns to the screen before the album.
- Duplicate-folder review: after any scan that moved rows, the library lists the folders holding the same recordings twice or four times deep for review under Settings → Maintenance. The only write it authorises appends the chosen folder to that music source's ignore list and the next scan prunes the index rows — nothing on the cloud drive or NAS is touched, deleted or moved, and no idle library is required.
- Server access moved into Settings: the three runtime switches (play pairing, plaintext admin, forced redirect) moved from the device list to Settings → About → How to connect, sharing one TLS read with the address and certificate rows; the device list keeps its grant actions and the read-only transport tally.
- Android OTA split per product line: the terminal app and the stream endpoint each poll their own feed, with manifest, package name, artifact prefix and download path validated per feed — two APKs published in one release can no longer be offered to the wrong app.
- Front-end cache: console scripts and styles changed, so `sw.js` raises `CACHE_VERSION` to v119.
- Regression: new page-layer and jump round-trip cases plus a cross-layer gate for the duplicate-folder review; the full console suite passes at 908 tests.

## What is new in 1.16 (historical)

1.16 is a DLNA / network-output experience batch: a server-driven Android stream endpoint, device discovery turned into a two-stage handshake with refresh-as-probe, a console backdrop that follows the melody during DLNA playback, and the terminal renamed Zephyr Connect:

- Android stream endpoint and DLNA session takeover: a standalone Android stream-endpoint app (`android-endpoint/`, `scripts/build-android-endpoint.ps1`) lets an Android device act either as a terminal or as a server-driven streaming output; DLNA session takeover claims a track the renderer starts on its own at a queue boundary as the live session, with Eversolo DMP-A6 output-stage telemetry landing alongside it.
- Terminal renamed Zephyr Connect: the terminal app is now Zephyr Connect and the APK is published as `Zephyr-Connect-<version>.apk`; the upgrade path accepts both names so existing installs keep updating.
- Two-stage device handshake + refresh-as-probe: `POST /dlna/search` and `POST /airplay/search` now return 202 and run the discovery round in the background, converging through the existing devices event; `GET /devices/network` exposes `searching`/`last_pass` and kicks one throttled background probe when the data is stale — reading the list refreshes the room, and the button state is cleared only by server truth rather than latching.
- DLNA backdrop follows the melody: the console backdrop is no longer ZAT-terminal-only. A renderer pulls buffered bytes and a prefetching device runs ahead of its own clock, so the curve is fed by a shadow decode paced to the position the device reports — covering both the PCM the server decoded and the untouched passthrough file, while DSD and unbounded CUE segments stay neutral like the ZAT bitstream path.
- Terminal buffer reporting: distinguishes "cannot report" from "measured 0", so a DLNA play no longer shows an alarming red 0 ms.
- Queue and playback fixes: the queue "clear" returns to a single button — click clears unplayed, double-click clears all (260 ms window); virtual-list node rebuilds no longer swallow double-click seek; a wrapping breadcrumb title no longer tips the panel.
- Net-drive and live directories: live directory listing accepts both path forms and a net-drive album's "open folder" strips the source root so the breadcrumb lands on the album; client-read music sources now say "connected (client-read)" instead of masquerading as a kernel mount.
- Faster shutdown: shutdown cancels the request context first instead of always waiting out Shutdown's 10 seconds.
- Front-end cache: `sw.js` `CACHE_VERSION` moves to v116 because the console script changed.
- Docs and website: `README.md`, `README.cn.md`, `README.en.md`, `README.zh-Hant.md`, `INSTALL.md` and the trilingual website pages sync the 1.16 highlights and pointers, including the renamed download entry.
- Unified release: server, Linux agent, Android core and APK (version code 1016000), build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples move to 1.16.

## What is new in 1.15 (historical)

1.15 replaces the "newest tag" rule with a signed channel manifest and adds the host node's system view, a two-choice queue Clear menu and usable behaviour across all three equaliser modes:

- A signed channel manifest is now the primary source: `stable.json` ships with an ed25519 sidecar `.sig`, and the server verifies the signature before parsing, then checks `sha256` and `size` after download. A `sequence` rollback, an expired `not_after`, a failed signature or an invalid document are hard failures — the update is refused, the current version and the last valid manifest are kept, and the console says the signature check failed rather than turning a rejection into a fallback. Only a transport failure lets the legacy GitHub Releases feed answer, marked `trust=fallback`; the cached last-valid manifest is stored as raw bytes plus sidecar and re-verified after a restart, and backoff is two-tier.
- Compatibility semantics moved into the document: `min_from` states the oldest version allowed to upgrade straight to this one, so instances below the floor turn Apply now into a manual upgrade and skip auto-apply, while terminal targets come from the compatibility matrix within `min_server`/`max_server` — a terminal no longer waits for its server and cannot receive an agent that server is unable to drive.
- Following the signed source needs no configuration: the official address `https://zephyr.hk/update/v1/<channel>.json` and the release public keys are built in, defaulting to `stable`; `HIFIHUB_UPDATE_MANIFEST` points at an internal or mainland mirror, `HIFIHUB_UPDATE_CHANNEL` switches channel, `HIFIHUB_RELEASE_KEYS` appends keys during a rotation overlap (additions only) and `HIFIHUB_ARTIFACT_HOSTS` adds artifact domains, while `HIFIHUB_UPDATE_FEED` stays compatible — a `.json` is read as a manifest, anything else remains the pure legacy feed. Download hosts open to the GitHub Pages and raw family and must otherwise match the manifest origin.
- Publishing side: `cmd/release-keygen` creates the seed and prints the public-key line to embed; `cmd/release-manifest` walks the Release assets for digests and sizes, increments `sequence`, keeps historical entries, writes `index.json`, re-checks with `-verify` against the built-in root, and answers with `-pubkey` whether shipped instances would reject a manifest signed by that key; `release-manifest.yml` signs and pushes the document into `docs/update/v1/` on the default branch, reusing the same docs tree Pages already serves. Version spelling stays two-part — a `min_from` of `1.10.0` would place every `1.10` instance below the floor and stop their automatic upgrades.
- The server's own host node gains system information: the agent's collectors moved into the `hostinfo` package behind `GET /api/v1/nodes/{id}/system`, with the local node sampling in-process (`source=live`) and a terminal answering its last heartbeat (`source=heartbeat`), the difference exposed by the field rather than buried in the numbers; the host row no longer reports the server process's CPU and memory as whole-machine readings (the process share moved to `agent_cpu`/`agent_mem_mb`) and disks follow the same `metrics.Disks` reading as `/metrics/server`. Hostname, kernel string and volume layout stay behind the administrator layer.
- Local network diagnostics and the package health check run inside the server process: probes finish in the background and report through the agent's own Result path, so the drawer needs no node-type branching; probe targets are fixed by the package (the server's listening address plus two well-known multicast groups), a request cannot choose a host or port, `os-upgrade`/`apt-install`/`apt-source` are refused with the command to copy, every round writes a `node_command_host` audit row and only one check runs at a time. The check deliberately skips `apt-get update` — the service account cannot write `/var/lib/apt/lists` — and reports index staleness instead, returning the upgradable count and reboot requirement with the `packages` block.
- The queue's Clear button became a two-choice menu: Clear all keeps the existing behaviour (overwrite with an empty list and stop playback), while Clear unplayed tracks drops only the tail past the cursor — the played prefix and the current track are preserved and resubmitted with their original `position`, so no `stop` is sent and the current track ends naturally. An empty queue and a cursor already on the last row each get their own message.
- All three equaliser modes became usable: the graphic mode draws a read-only composite response curve above the faders, synthesised from the same filter chain the server runs, with double-click to zero a band, click-to-jump on the curve and sideways scrolling on narrow screens; the parametric mode turns that curve into a control (drag for frequency and gain, wheel for Q, a touch hold for band width, double-click to add and right-click to delete, capped at the server's `MaxPEQBands`) with the numeric form folded into a `<details>`; presets became thumbnail curve cards that switch the equaliser type and filters together, plus an A/B slot that keeps the other tuning as a dashed reference line. The API and `dsp.go` are untouched.
- Tests and gates: manifest shape and selection, compatibility ranges, signature verification (tampering, rollback, expiry, channel mismatch, wrong key id), conditional requests and cache reload, two-tier backoff, fallback only on transport failure, `min_from` blocking auto-apply, artifact mirroring with strict size checks and the download-host allowlist are each covered; the front end gained queue-menu structure, cursor-preservation and empty-state guards, and gates pin the marker names and two-part version form shared with the shell helper.
- Front-end cache: `CACHE_VERSION` in `sw.js` moves from v104 at 1.10 to v105 with the queue Clear menu and v106 with the EQ curve work, landing on v107 for this merged batch.
- Docs and website: `README.md`, `README.cn.md`, `README.en.md`, `README.zh-Hant.md`, `INSTALL.md` and the trilingual website pages sync the 1.15 highlights and pointers, including the manifest variable table, the mirror commands and the two-part version rule.
- Unified release: server, Linux agent, Android core and APK (version code 1011000), build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples move to 1.11.
## What is new in 1.05 (historical)

1.05 is the playback-stability and library-performance batch after 1.04:

- DLNA offline judgement: renderer presence now follows SSDP advertisement intervals instead of terminal heartbeats, ending the periodic false-offline marks and the playback failures behind them.
- Cloud-drive scan first-failure surfacing: the concrete cause of the round’s first unreadable audio file rides in the live progress, the scan report and exactly one server-log line; later failures only move the counter.
- Read-failure-rate breaker and backoff: once 50+ sampled describe attempts show a 90%+ failure share a cloud scan aborts the round, keeping already-indexed rows and the mount usable; a tripped source’s scheduled scans back off exponentially from one hour up to twelve and a clean round resets the streak, while manual rescans stay available.
- Folder-browsing snapshots: unfiltered folders pages are cached durably per normalized query and library generation and identical concurrent requests coalesce into one computation, removing the roughly two-second full-library rescan on cold clicks; the generation persists across restarts, and scans, source edits and play-history writes invalidate the snapshots.
- Console badge trim: the player info row no longer renders the connection-state, output-rate and playing/paused badges above the terminal buffer readout, and the trilingual copy left unreferenced was removed.
- Front-end cache: `CACHE_VERSION` in `sw.js` reaches v83 with this batch.
- Docs and website: `README.md`, `README.cn.md`, `README.en.md`, `README.zh-Hant.md`, `INSTALL.md` and the trilingual website pages sync the 1.05 highlights and pointers.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples move to 1.05.

## What is new in 1.04 (historical)

1.04 is the conversion-transparency, seeking-state, shuffle-queue and playback-console batch after 1.03:

- ALSA fallback disclosure: when an hw direct open fails and the terminal falls back to plug, the conversion is no longer silent — the SETUP ack reports the fallback device and reason behind the machine-readable `alsa_plug_fallback` prefix, the server projects `output_fallback`, and the console's player bar and now-playing details show a "Plug fallback" badge whose trilingual tooltip names the actual device and explains that the sample format is converted by the ALSA plug layer rather than a bit-perfect hardware path; stopping or switching devices clears it.
- Soft-volume dither and real buffer reporting: S16 soft volume adds TPDF dithering whenever playback is not bit-perfect, removing quantisation crackle and detail loss in quiet fades; the SETUP ack now carries the terminal's real buffer frames (players without a report fall back to 4096) so the remaining-buffer readout reflects the device.
- Seeking transient state: after a seek interrupts the transcode chain and before the first frame reaches the terminal, playback status reports `seeking` and the console shows a "Seeking…" warning badge while playing (suppressed when paused), so slow restarts such as DTS no longer look frozen.
- Android terminal: during bit-perfect (MQA/DoP) playback the disabled volume slider now explains why — volume is locked at 100% — in all three languages.
- Leaving shuffle restores the sequence queue: the original linear order is saved as `sequence_order` before entering shuffle, and leaving shuffle restores it with the cursor on the current track; edits and enqueues during shuffle keep that saved order in sync.
- Live spectrum backdrop: the playback console's frequency-response backdrop is driven by the live spectrum of the track being streamed; the server reports 24 log-spaced bands, which the console polls, falling back to a static neutral curve when idle or paused.
- Reshuffle button removed: the playback console drops the Reshuffle button, its action and trilingual copy, along with the `reshuffle` parameter and `reshuffle_not_supported` error on `POST /nodes/{id}/queue/mode`; enqueuing in shuffle mode still re-rolls the queue automatically.
- Clock-style durations: the queue total duration, player progress and track durations use zero-padded clock formatting (`mm:ss` under an hour, `hh:mm:ss` from an hour), removing the `queueDurationHours`/`queueDurationMinutes` copy.
- Front-end cache: `CACHE_VERSION` in `sw.js` reaches v82 with this batch.
- Docs and website: `README.md`, `README.cn.md`, `README.en.md`, `README.zh-Hant.md`, `INSTALL.md` and the trilingual website pages sync the 1.04 highlights and pointers.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples move to 1.04.

## What is new in 1.03 (historical)

1.03 is the terminal-upgrade and playback-stability fix batch after 1.02:

- tar.gz self-upgrade for non-Debian terminals: the agent heartbeat reports `upgrade_format` (`deb` with dpkg, `tar.gz` with systemd only) and the server selects the management or audio `hifihub-agent_<version>_linux_<arch>[_audio].tar.gz` by format and build flavour; the terminal verifies SHA256, unpacks safely (rejecting absolute paths, `..` and symlinks), atomically replaces `/usr/local/bin/hifihub-agent` with an optional systemd unit update, and restores the previous files when restart fails. Missing `systemctl` returns a clear error; 1.02 non-Debian terminals need one manual upgrade with the new installer first.
- Silent track-switch fix: the terminal reactivates the output before reusing a gapless handle after EOF (ALSA `snd_pcm_prepare`, AAudio `requestStart`, USB pump restart) and falls back to a full reopen when reuse fails; other write failures rebuild the player and retry the current chunk, then report one non-fatal underrun and release the handle instead of showing "playing" with no sound.
- Playback-latency fix: `stageHist.quantile` no longer panics on an out-of-range overflow bucket, with a regression test.
- Devices and console: the device list pins local audio first and folds playback devices; the playback console gains a frequency-response backdrop and shows the terminal's own buffer figure as the remaining buffer.
- Shuffle queue: enqueuing tracks in shuffle mode re-rolls the queue with the current (or autoplaying) track anchored first and the cursor reset to zero.
- Front-end cache: `CACHE_VERSION` in `sw.js` reaches v78.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples move to 1.03.

## What is new in 1.02 (historical)

1.02 is the Safari compatibility, trilingual copy and terminal-console slimming batch:

- Safari compatibility fixes: older Safari's `AudioContext.resume()` TypeError and page-reveal issues are fixed, along with trilingual 404, language-redirect and WebAudio behaviour.
- Language audit regressions resolved across the trilingual consoles and terminal interfaces.
- Terminal consoles slimmed: the Linux/Windows terminal local console becomes a read-only playback console with full trilingual UI; the Android terminal console is localized in zh-CN, zh-TW and en.
- Front-end cache: `CACHE_VERSION` in `sw.js` reaches v76.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, MCP plugin and website downloads all use 1.02.

## What is new in 1.01 (historical)

1.01 is the settings-polish and shuffle-UX batch after 1.0: the first four bullets are the new work, and the bullets after them describe what 1.0, 0.99, 0.98, 0.97 and 0.96 introduced and this release carries in full.

- Settings polish: music-source row actions fold behind a more menu; online cover fill gains a per-pass progress bar with processed / total / resolved / pending counts and polls while a fill is running; maintenance, backup and restore, data cleanup and lyric cleanup each get their own busy state and in-progress label; the connect card moves into About, leaving the authorization section to key management; three-language copy and settings tests follow.
- Draggable shuffled queues and reshuffle: a shuffled queue can be drag-reordered, with single-item moves and whole-table edits staying in shuffle mode and playing the new order; the player console gains a reshuffle button (`POST /nodes/{id}/queue/mode` with `reshuffle:true`) that anchors the current track first, re-runs Fisher-Yates and sets `position=0`, while plain mode requests stay idempotent; the Android console marks shuffled rows and the Linux terminal local console shows the playback mode and wraps prev/next at queue edges in shuffle/loop-all.
- Front-end cache: `CACHE_VERSION` in `sw.js` reaches v74 — both branches had moved it from v73 to v74, and the merged tree keeps v74.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, MCP plugin and website downloads all use 1.01.

- Resume playback after brief disconnects (T12 phase two): a terminal that reconnects inside the 30-second window auto-resumes the current track at the break point (pts converted to milliseconds) while the agent parks its PCM buffer across the outage; any queue change during the outage (jump, reorder, clear) abandons the resume and a release STOP goes to the reconnected terminal to free the sound card; transcoding chains that cannot seek back fall back to replaying the track from the top.
- Tighter track transitions (T10 phase one): STOP frames carry an optional advance hint, attached on EOF-driven auto-advances, and within a 5-second window the agent reuses the output handle it already holds on the same device for a same-format track, shrinking the gap between consecutive tracks, with a fallback to close-and-reopen on timeout or format change.
- Device-removal demotion chain (T13): the ZAT protocol gains the machine-readable `device_gone` error code and all three platforms report a vanished output device as non-fatal; the server demotes along node default → terminal default → other activated outputs in sort order →, with none left, clearing the resume mark, stopping and surfacing a reason-naming notice; Windows detects removal through an idempotent poll-plus-errno pair because waveOut delivers no device-change callback.
- Pinned history and single-item queue actions (T18): the recent-listening drill gains a persisted server-side `recent_pins` shortlist (kind-keyed so albums/artists can join later) with pinned entries leading the list and `POST /api/v1/history/pin` on the play tier; console history rows grow a pin button that repaints without reordering the DOM, and new queue remove/move endpoints power single-item actions in the player panel.
- UE/UI second wave · access chain and phone basics: a connect-info card surfaces the console addresses; pairing codes print and are consumed on scan; the mDNS hostname is formalised and pinned into the certificate; docs route phones to the `.local` console entry; drawers and the player modal join the browser history stack; a debounced disconnect banner, queue-add retry state and visible export failures arrive; touch sizing and the input zoom guard extend to 980px; the shell snapshot goes stale-while-revalidate with precompressed asset caching; the player reads queue snapshots and paged library windows; and the overview resumes the last playback context in one tap.
- UE/UI second wave · terminal health and playback observability: per-backend output underrun counts ride STATUS up through the server's local-sink feed projection to the console badge and an endpoint buffer water-level meter; start-of-play is histogrammed across four milestones per terminal; heartbeats sample into a bounded terminal-metrics ring table shown as a 7-day resource trend chart in the detail drawer; and `agent-logs` fetches the most recent terminal journal remotely with secret redaction, surfaced in a console log drawer.
- UE/UI second wave · water-level loop, endpoint hot-switch and upgrade facets: buffer state is reported in stages and the pacing loop closes on them, driving the player water level from the end-to-end projection (T6); a moved server endpoint is hot-switched without restarting the terminal (T11); upgrade failures are classified by stage with android awaits surfaced (T23), discovery sweep and agent fallback ports become overridable, and a finished SSH install points straight at the authorization gate.
- UE/UI second wave · terminal side, remote control and front-end convergence: the terminal console gains local sleep timers and queue jump; the Android playback notification carries MediaStyle transport controls; zephyr-remote grows playlist ls/show/play verbs plus a read-only DSP panel; Linux and Android console panels show recent history (P2-4); front-end reads converge to single sources of truth for the session, licenses, /nodes and the clock, and terminal drawers repaint by diff; the queue drag handle arms with haptics and refuses shuffles, and the recent-listening card grows frequent views and history tidy-up.
- UE/UI second wave · settings polish and security: music-source actions fold behind a more menu, cover-fill tiles rebalance behind a details row, and long setting texts collapse into one-line conclusions; terminals gain the `HIFIHUB_AGENT_LOCAL_READONLY_AUTH` switch (default off) gating local console reads behind auth; docs spell out the Windows room options and add remote-access guidance.
- i18n dead-key audit gate (S6): the new zero-dependency script `scripts/i18n-deadkeys.cjs` (anchor plus brace balancing plus `vm` static evaluation over a 685-file corpus) runs in CI after the front-end suite; the dead-key baseline is now zero, with the last one (`topology.intro`) deleted.
- Online-issue fixes: the SSH probe survives a target without `hostname` (exit 127); Baidu Netdisk sources grow an in-place re-authorize button that refreshes the token and remounts while the folder, index and scan settings stay untouched, and the connection test no longer blocks for webdav/baidu sources; and in shuffle mode an album/playlist replacing the whole queue re-shuffles anchored on the requested first track instead of tail-appending.
- Front-end cache (1.0): `CACHE_VERSION` in `sw.js` steps from v64 to v73.
- The topology view gains a network playback device layer: beyond server → terminal → terminal-attached outputs, online network playback devices (DLNA renderers, AirPlay speakers and friends) are listed as their own layer with enabled state and failure reason.
- The phone's bottom navigation swaps the cast shortcut for playlists, putting a direct playlists entry on the controller's bottom bar.
- Terminal health goes white-box: the agent heartbeat reports process-level CPU/memory (`/proc/self`) and the process holding the DAC, terminal cards split whole-machine from agent-own usage and name the DAC holder, and alerting adds node_offline, node_temp (≥80 °C) and node_cpu (≥90 %) rules reusing the 24-hour post-ack silence hysteresis.
- IR remote volume keys: KEY_VOLUMEUP/VOLUMEDOWN/MUTE drive ±5 % steps and mute against the ZAT snapshot volume as the single source of truth, in sync with the console slider.
- Reconnection turns aggressive: the first 30 seconds after a drop retry on 1s,1s,2s,2s… capped at 5s so brief flickers recover in seconds; past the window the original doubling sequence resumes with the same ceiling.
- Security close-out: terminals holding an SPKI pin refuse the plaintext fallback on TLS probe timeout or handshake failure — previously the only downgrade path — and the reason lands in the snapshot Detail for the console.
- Players show the negotiated output rate (`output_rate`) with a warning badge and explanation when the source rate differs; the PWA offline cold start is fixed by inlining `ZEPHYR_CONFIG` into `index.html` and deleting `server-config.js`, the one file the precache manifest missed.
- Front-end guardrails and concurrency: a new ACT/CHG static consistency test matches `data-act` producers against the registry both ways with dynamic keys allowlisted, dead catalogue keys, orphan actions, zero-call functions and the callerless album-regroup maintenance routes are removed, alerts dual writes share a sequence number, topology refreshes coalesce while busy, and AirPlay pairing polling skips hidden tabs.
- Front-end cache: `CACHE_VERSION` in `sw.js` moves to v64 (v61 in 0.98; v62 on the navigation line, v63 on the topology line, v64 for the 0.99 batch; 1.0 moves it on to v73; 1.01 moves it to v74; 1.02 moves it to v76).
- Playback devices come back to the sidebar as an expandable group: the 播放设备 entry opens onto 拓扑 / 设备列表 / 软件包与源 sub-entries that switch the devices page between its map, list and package views. The group defaults to open, keeps its state for the session, and the mobile drawer renders the same list.
- Settings is one click from the topbar: the 管理员 dropdown is gone and a 设置 button takes its place, opening the settings page directly — where the unlock card still handles administrators who are not yet unlocked. Everything the dropdown held, the display-name field and the lock-administrator action, stays reachable inside the settings page; icon, title and aria-label follow `core.settings` across the three languages.
- A plain local music folder can repair its absolute path in place: the server-side folder field in Settings is editable again for sources that are not USB volumes, `UpdateMount` admits `target` only for that case and still applies the absolute-path, existence and `allowedRoots` checks. Track identity is source ID plus relative path, so the index and play statistics survive untouched when the new path leads to the same files; volume-backed rows still refuse path edits.
- SMB sources adopt system-managed mounts: the service runs unprivileged, so an SMB source may name a directory that fstab or systemd automount already has mounted instead of the server calling `mount.cifs` — `/proc/mounts` must show it as a cifs mount of the same host+share. Unmount, archive and delete never release the system mount, a local row whose folder is exactly that mount can be relabeled SMB in place (index, statistics and track identities kept), and mount rows expose a read-only `external` flag for the console.
- Shuffle is now the queue itself. The hidden frozen permutation in `shuffle_order` is gone: switching shuffle on writes the anchored Fisher-Yates result — current track first, the rest shuffled — straight into `playback_queue.track_ids` and clears the order column, so the list on screen is the order that plays. Next, previous and the end-of-queue wrap therefore step `pos±1`; legacy rows that still carry a frozen order fold it in lazily on the first read; edits made while shuffling keep the listener's new order; and leaving shuffle leaves the shuffled list as the linear order. The console drops its no-dragging-while-shuffled gate, repaints from the mode-switch response, and shows the new "queue locked into its shuffled order — drag to adjust" hint (all three languages).
- Backup and maintenance collapses from ten cards to seven: the metadata organiser, the album regroup and the tag-encoding repair become one library-info repair card (*fill missing tags* / *repair damaged tags*), and the two danger cards become one data-cleanup card (all track indexes / the audit log). Album regrouping loses its own entry because the re-scan, the fill and the repair each regroup the rows they touch; `/settings/maintenance/album-regroup` stays on the server for upgrade backfill. In the library sense, metadata now reads *tags* across the interface and the error strings, while package, artifact and APT metadata deliberately keeps its wording.
- Numbers before destruction: the all-indexes dialog quotes the live track count, the orphan-cover cleanup first reads the new `GET /settings/maintenance/orphan-covers-preview` for rows and bytes before the dialog opens, and both sit behind the idle gate that answers 409 `maintenance_playback_active` while anything plays. Fifteen copy compressions and 88 unreferenced catalogue keys go with it.
- `POST /settings/maintenance/text-repair` gains a confirm token (breaking): the body must carry `{"confirm":"REPAIR"}` or the server answers 400 `text_repair_confirmation_required`. A console cached from an earlier release presses that button into the 400 and its explanation until the service worker reaches this version.
- The Baidu authorization flow stops dead-ending on the popup: the console is served from `https://zephyr.local` while the callback page is `http://zephyr.local:18931/callback`, so `popup.location.href` is unreadable across origins and the page closes itself — an empty code used to print "authorization not completed" and return before `POST /mounts/baidu/token` was ever reached. Polling now always ends in a token request with `code` allowed to be empty, a blocked popup takes the same server-captured path, only a failing token response reports an error, and `oauth_callback_timeout` maps to its own message naming the address the device must be able to open. That single token call also gets a 130-second budget: the server holds the request for its full two-minute callback window, and the console's 30-second default hung up first, turning the specific hint into a generic timeout.
- The server's own audio on the topology page folds into a list: the host card now uses the same output rows a terminal card has, closed by default, with the choice remembered locally so a reload keeps it. While the sound genuinely runs through the host the list stays open and the toggle disappears, so a live output cannot be folded out of sight.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, MCP plugin and website downloads all use 1.0.
- Upgrading: the 1.0 batch still swaps binaries and the embedded console — the new `recent_pins` shortlist and the terminal-metrics ring table are created by the program itself, and no library index, queue or grant data migration is involved; the resume, track-transition and device-removal refinements lean on the extended terminal protocol, so upgrading server and terminals (Linux agent, Android APK) together is recommended, with older terminals degrading to the previous behaviour. The 0.99-on-0.98 notes still apply: that too was a binary and console swap. The 0.97-on-0.96 notes still apply as well: it too is a binary swap, the queue's `shuffle_order` column is cleared by the program itself, the transcode path and DTS surround discs depend on ffmpeg, and the udev chain that the USB gate relies on landed in 0.96 (see [INSTALL.md](INSTALL.md)). See the upgrade notes in [CHANGELOG.md](CHANGELOG.md).

## Capabilities and limits

| Area | Implemented behavior and limitations |
|---|---|
| Music sources | Four mount types: server-local directories (`local`), SMB/NAS (`smb`), WebDAV (`webdav`) and Baidu Netdisk (`baidu`). Windows uses system SMB/UNC sessions, Linux mounts through the kernel `mount.cifs`, and directories already mounted by fstab/systemd are adopted as external sources. WebDAV credentials are sealed with secretbox, TLS offers system-verification/certificate-pinning/explicit-insecure modes and a Range probe runs before cataloguing. Baidu Netdisk uses OAuth2 with a server-side loopback callback, indexes only what falls inside the mounted directory and supports live folder browsing plus on-demand cataloguing. A USB drive inserted while the server runs is mounted read-only through the shipped udev rule and lands in the library as a “pending confirmation” card that can be adopted or dismissed in one click |
| Source lifecycle | Reuse of an existing physical source; incremental scans skip files whose size and modification time are unchanged; full rescans are available; archiving retains catalog entries and source identity without deleting music files |
| Library | Artist, album, track, genre, year, composer and folder browsing; search, sorting, pagination, favorites, playlists, history and listening statistics |
| Audio formats | Native decoding covers FLAC (libFLAC on the Linux audio build, the pure-Go implementation elsewhere) and 16/24-bit integer PCM WAV. DSF/DFF are emitted as DoP, stereo, up to roughly DSD256 — higher rates are converted to PCM automatically, and native DSD and DST are not implemented. DTS-in-WAV discs are downmixed to stereo by ffmpeg with integer clamping (ffmpeg must be present on the host). An external `.cue` (UTF-8/UTF-16 detection, multiple `FILE` blocks, CD-frame indexes) splits a whole-disc WAV/FLAC image into virtual tracks, with a sample window honoured by both native decoding and ffmpeg conversion. MP3/AAC/ALAC/OGG/OPUS are catalogued and identified but never decoded server-side; the single exception is a DLNA renderer that declares support, which receives the original file and decodes it itself. Network-disk sources do not allow CUE splitting or DSD/MQA passthrough |
| Bit-perfect and MQA | MQA / MQA-CD is detected and passed through bit-perfectly; unfolding stays in an MQA-capable DAC and the server ships no MQA decoder. It requires a terminal that reports MQA capability and a `hw:` output, during which software volume is locked and DSP is bypassed. DSD over DoP likewise applies only to remote audio terminals and must be switched on per device (PCM conversion is the default). Server-local playback is PCM only |
| Playback | ZAT streaming, server-local output (WinMM on Windows, aplay/pw-play/paplay on Linux) and network outputs (UPnP/DLNA renderers, AirPlay speakers on Linux servers). Every playback device owns its queue and one of four modes (sequential / repeat all / repeat one / shuffle; an idle device starts playing when something is queued), plus pause/resume/stop, seeking, volume and a sleep timer. Per-device equalisation (16-band graphic EQ + up to 8 RBJ PEQ bands + pre-amp gain + soft limiter) runs inside the server PCM path. Sample rates are negotiated against terminal capability and only stepped down to the highest rate at or below the source — silent upsampling never happens |
| Network outputs | UPnP/DLNA renderers and (Linux servers) AirPlay speakers appear under Playback devices as soon as discovery finds them and stay switched off until the operator turns one on; nothing can be pushed to a device nobody enabled, which is reported as `device_not_activated`. Enabled state follows the stable device id across address changes and restarts, offline devices are marked offline rather than removed, and an offline network speaker also drops out of the active-device list in the playback console until it returns. DLNA pulls audio over the one-time-token stream port `7900`, which needs a firewall rule for the trusted subnet, and AirPlay is push — the speaker never dials back, so no extra listening port opens, only mDNS reachability on the LAN |
| Playback protocols | Home-grown ZAT: the first four bytes sniff TLS/ZAT1 and version, TLS 1.3 with auto/off/require plaintext policy, SPKI pins handed out at enrollment, pinned terminals refuse a plaintext downgrade, reconnects within 30 s resume playback, and handoff keeps its synchronous handshake. DLNA: the server acts as control point for LAN renderers (M-SEARCH discovery → GetProtocolInfo → SetAVTransportURI pull), forwarding the original file whenever the renderer declares support. AirPlay: streamed through the `cliairplay` sidecar, recognising both RAOP and AirPlay 2, with HomeKit PIN pairing and password-protected speaker support, fixed at 44.1 kHz/16-bit stereo, one process per speaker and one speaker at a time. There is no public HTTP audio-stream endpoint that a player could dial into directly |
| Administrator | One administrator, session cookies and a display name; localhost receives a trusted session automatically while remote administration still requires explicit login; not a multi-user or role-switching system, and sensitive handlers validate access on the server |
| First run | Skippable welcome screen and three-step setup; persisted display name and progress; skipping does not create a password, install terminals or bypass authorization |
| Terminals | One-time enrollment tokens, SSH auto-install with host-key confirmation, online status, per-terminal authorization, DAC and playback-protection settings, Linux software installation and system maintenance |
| Delivery and licensing | Signed artifacts, BOM desired state, jobs, staged delivery and audit logs; app catalog split into public and self-supplied apps; 3 built-in terminal seats, expandable with an offline-signed license |
| Interface languages | Simplified Chinese, Traditional Chinese and English across the web console, the Linux terminal's local console, the Android terminal and the marketing site. The server returns semantic error codes that the front-end localises from its own dictionaries, and CI gates both missing translations and dead keys. The PWA shell ships an offline snapshot with rollback and honours `prefers-reduced-motion` |
| Performance and engineering | A read-only SQLite pool keeps browse and playback hot reads behind the single writer; the browse cache is invalidated by library generation and backed by persistent snapshots with same-query coalescing; responses carry weak ETags through one gzip path; cover art is content-hashed and stored outside SQLite; scans run incrementally, on a schedule and from fsnotify events, with a read-failure circuit breaker that backs off hourly up to 12 h; playback POSTs return once the queue is loaded while the handshake and old-stream teardown move to the background; the play gate defers maintenance and delivery jobs into idle windows; staged terminal rollouts converge per ring with rollouts/BOM rollback and custom apt sources |
| Agent access | The `hifihub-player` MCP plugin reuses the server admin API for library search, queue and playback control plus per-device equalisation; localhost obtains an admin session automatically while remote deployments supply their own cookie; it bypasses neither seat licensing nor play gates |
| Maintenance | Music-data export/restore, artwork capacity/missing/orphan reporting and cleanup; exports contain cover metadata only, so artwork files must travel with a whole-data-directory backup. This is not a complete backup of credentials, node identities or original audio files |

This describes source-code capabilities, not acceptance testing on every platform. Release 1.22 follows the CI verification pipeline (including a Windows host job and audio-build tests) and is continuously exercised on the local production server; there is still no claim that every format or DAC or NAS has been verified. One library can be listened to from many devices independently, but the server performs no cross-terminal clock sync, so nothing here should be accepted as a synchronized multi-room system.

### Choosing an audio build

- **Management server:** the pure-Go build decodes FLAC (16/24/32-bit) and supported integer PCM WAV; the Linux CGO audio build uses libFLAC. MQA / MQA-CD is detected and passed through bit-perfectly to the DAC (no resampling, software volume locked); unfolding happens in the DAC. DSD defaults to PCM conversion and is only bit-perfect over DoP once that is enabled per playback device, capped near DSD256 in stereo with anything higher falling back to PCM. Whole-disc CUE images are split into virtual tracks and DTS-in-WAV discs are downmixed by ffmpeg; MP3/AAC/ALAC/OGG/OPUS and 32-bit float WAV are outside server-side decoding, with DLNA passthrough as the only exception. Where DoP is unsupported an ffmpeg PCM fallback is used; native DSD transport is still to come.
- **Local server audio:** the outputs enumerated on the server machine are offered and playback uses the one you pick, without consuming a terminal seat — WinMM on Windows, S16LE PCM piped into `aplay`, `pw-play` or `paplay` on Linux. Both support S16LE, the existing sample-rate list and up to two channels; ffmpeg converts other PCM/DSD input. MQA/DoP bit-perfect passthrough is not supported. Linux needs one of those three commands and an account in the `audio` group.
- **AirPlay output:** Linux servers only, because the upstream `cliairplay` publishes Linux binaries. Decoded S16LE PCM at 44.1 kHz/stereo is piped into the sidecar, which owns the RAOP and AirPlay 2 session; DSD and higher rates are converted to PCM first, and the release bundle carries the pinned binary. Nothing connects back to the server, so no firewall port opens — what matters is that the server can reach the speaker's subnet and that mDNS gets through. One speaker plays per session, with multi-room left for a later release.
- **Management Linux terminal:** no ALSA playback backend. It supports management and delivery, not audible ZAT playback. Install an audio terminal build to play music.
- **Audio Linux terminal:** CGO + ALSA. Preserving the original sample rate and bit depth depends on the DAC, device selection, volume and other settings; “bit-perfect” output is not an unconditional guarantee.
- **Linux terminal support matrix:** Ubuntu 22.04/24.04, Debian 12 and Raspberry Pi OS Bookworm are the initially supported releases; derivatives whose `ID_LIKE` points at Debian/Ubuntu (such as Armbian) install after a warning. Management and audio packages cover amd64, arm64 and armhf; Raspberry Pi OS does not support amd64. Terminals with a sound card prefer the audio package. The installer and terminal console both report compatibility checks.
- **Android:** AAudio requests exclusive mode first and may fall back to shared mode. Results depend on the device and system audio path.
- `ffmpeg` is an install-time dependency: the Linux installer installs it when missing (and the container image ships it), while the Windows start script detects its absence and prints a `winget install Gyan.FFmpeg` command — the ZIP still bundles no external tools. Set `HIFIHUB_FFMPEG` to point at a self-supplied binary. `ffprobe` and GPG remain optional per-feature installs; see [INSTALL.md](INSTALL.md) for their uses and current decoding limits — installing tools does not automatically enable every playback format.

## Scenarios

From a single listening room to a multi-terminal Hi-Fi fleet — Zephyr HiFi Kit converges Roon / HQPlayer playback terminals, x86 mini PCs, and Raspberry Pi ARM terminals onto one Linux or Windows server, with unified orchestration, signed delivery, and staged rollouts. These are the situations it is built for.

- **Multi-terminal Hi-Fi fleets**: one server runs many playback terminals, and Roon Bridge, HQPlayer NAA, and system updates share a single GPG-signed delivery chain — define the desired state once and the whole fleet converges.
- **Listening rooms and showrooms**: demo stations and display fleets are orchestrated together and grouped by room or alias; playback gating intercepts on both sides, so upgrades and service restarts never cut off a listening session.
- **One library, many independent rooms**: a Raspberry Pi or mini PC in every room, all sharing one library, favorites set and listening history while each picks its own music and plays independently — one desired state, staged upgrades room by room, terminals joining with a single command, accidental deletions that can be undone.
- **Roon / HQPlayer power users**: for enthusiasts already running Roon Core or HQPlayer, converge NAA terminals and versions onto one rollback-capable delivery source, with full BOM history kept.
- **Operators and integrators**: batch deployment and remote operations for clients — seat licensing, ring-by-ring rollouts, an operation log, a dedicated command channel, and mDNS / SSDP network diagnostics, all in one console.
- **Offline and air-gapped networks**: master keys and licenses are issued offline and the server only verifies signatures; a pure-Go single binary with a single SQLite file keeps the whole chain inside an isolated LAN with no internet access.

Platform coverage: server on **Linux multi-arch / Windows amd64** · management terminals on **amd64 / arm64 / armhf** · Linux audio terminals on **amd64 / arm64 / armhf** (x86 mini PCs · Raspberry Pi 4/5 · Raspberry Pi 2/3) · managed apps **Roon Bridge / HQPlayer NAA / system updates**.

## Capabilities across nine domains

Not a roadmap, not placeholders. Every item below has corresponding Go code, API routes, and end-to-end smoke assertions in the repository. The landing page keeps only a summary; this section is the full list.

### Delivery core

An application catalog and multi-arch artifact repository, with GPG verification enforced on ingest. BOM desired state supports draft, validate, publish, import, export, and rollback to history; the job state machine runs from preflight to verification, with automatic rollback on failure.

- Ingest enforces signature verification; unsigned artifacts are rejected
- Full BOM version history, rollback to any published version
- Playback gating: never interrupt playback, services wait for idle
- 10-stage job state machine with a failure rollback chain

### Terminal lifecycle

One-time registration tokens (TTL optional), a three-step add wizard, terminal configuration panels, and restore after deregistration.

- Alias · room · desired BOM · DAC arbitration
- Playback protection · maintenance windows · offline threshold
- Deregister with undo, so mistakes are reversible

### Licensing

Offline-signed license activation, real-time seat usage, and per-terminal grant and revoke.

- Licenses are signed offline; the server only verifies
- License and authorization gates before every rollout
- Seat usage at a glance; overage is blocked immediately

### Operations and diagnostics

Remote apt checks and upgrades over a dedicated command channel; mDNS / SSDP / multicast network diagnostics; alerts for a kernel awaiting reboot.

- Rollouts advance ring by ring; no progress while a ring is incomplete
- System upgrades gated by playback protection on both sides
- Network diagnostics pinpoint discovery protocol faults

### Trust root

An offline master key, controlled signing subkeys, and a server-side public-key trust root split the work; keys can be imported and trust roots exported.

- The server never holds a private key
- Terminal local console changes require the node key
- Operation log with CSV / JSON export

### Music and audio devices

Start listening from the home page, with a site-wide player bar on every page; a categorized library and favorites make picking tracks easy, and the Audio Devices page manages playback devices in one place.

- Home page and site-wide player bar
- Categorized library and favorites
- Add and manage terminals in Audio Devices

### Terminal agent

Registration, heartbeat, snapshots; job execution covers apt, dpkg, config rendering, and a systemd unit allowlist; DAC arbitration and local playback protection gates; a built-in local console (services, system updates, network diagnostics, power). It runs as root, but every action is bound by the allowlist and switches (amd64 / arm64 / armhf, ALLOW_POWER, ALLOW_LOCAL, node key gate).

### Audio stack · the ZAT protocol

Not just orchestrating someone else's playback terminals — Zephyr HiFi Kit is a complete audio path in its own right: local folders, SMB/CIFS, WebDAV and Baidu Netdisk all feed the library, and a plugged-in USB drive is mounted read-only and waits for adoption. Containers are recognised by file header; FLAC and integer PCM WAV decode natively, an external CUE splits a whole-disc image into virtual tracks, DTS-in-WAV discs are downmixed by ffmpeg, DSF/DFF travel as DoP, and MQA / MQA-CD is detected then passed through bit-perfectly for the DAC to unfold. Audio reaches terminals over the home-grown ZAT protocol (sample-clock PTS, node-key authentication, license gating) for bit-perfect ALSA output, or is handed to LAN DLNA renderers and AirPlay speakers. Every playback device owns its queue, playback mode and equalisation.

- Local folders / SMB / WebDAV / Baidu Netdisk sources, USB drives adopted after a confirmation card
- Native FLAC and integer WAV decoding, containers detected by file header, real libFLAC on the audio build
- Whole-disc CUE images become virtual tracks, DTS-in-WAV is downmixed to stereo and clamped by ffmpeg
- DSF/DFF over DoP (stereo, up to roughly DSD256), MQA detected and passed through for the DAC to unfold
- ZAT streaming: sample-clock PTS · node-key authentication · license gating · resume after a reconnect inside 30 s
- DLNA renderers get the original file when they declare support, AirPlay is pushed through cliairplay; each device keeps its own queue and 16-band EQ/PEQ
- Bit-perfect ALSA output on the terminal plus the now-playing console

### Auto-update · server self-upgrade and terminal convergence

The server periodically checks the release source for the latest version, verifies it three ways (feed SHA256 digest, optional GPG signature, and the in-package SHA256SUMS), then atomically swaps the binary and restarts while refreshing the terminal distribution set. Terminal agents always follow the server: signed upgrade commands go out ring by ring, and download, verification, dpkg, and restart are fully automatic; convergence is confirmed only after the heartbeat reports the new version. Failures back off and retry, and once the limit is reached they are suspended with one-click retry, while playing terminals wait for idle on their own. On an offline network, point the release source at a mirror and the loop closes.

- Triple verification plus atomic swap; a crash never leaves a half-written binary
- Rings advance only when fully aligned; parallelism and retry limits are adjustable
- Playback protection gates both sides, so upgrades never cut the sound
- Live console state: check · upgrade · converge · retry suspended

## Get 1.22

Choose `v1.22` in the [existing repository's Releases](https://github.com/Eyebright/Zephyr-HiFi-Kit/releases) and verify the published checksums. The naming table below does not assert that assets have already been uploaded.

| Purpose | Release asset |
|---|---|
| Multi-architecture Linux management server | `Zephyr-HiFi-Kit-server-1.11.tar.gz` |
| Linux audio server | `Zephyr-HiFi-Kit-server-1.22-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-server-1.22-audio-arm64.tar.gz` |
| Windows amd64 server | `Zephyr-HiFi-Kit-server-1.22-windows-amd64.zip` |
| Windows amd64 server installer (optional, per-user) | `Zephyr-HiFi-Kit-server-1.22-windows-amd64-setup.exe` |
| Linux management terminal debs | `Zephyr-HiFi-Kit-terminal-1.22-linux-amd64.deb` / `Zephyr-HiFi-Kit-terminal-1.22-linux-arm64.deb` / `Zephyr-HiFi-Kit-terminal-1.22-linux-armhf.deb` |
| Linux management terminal collection | `Zephyr-HiFi-Kit-terminal-1.22-linux.tar.gz` |
| Linux audio terminal bundle | `Zephyr-HiFi-Kit-terminal-1.22-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-terminal-1.22-audio-arm64.tar.gz` / `Zephyr-HiFi-Kit-terminal-1.22-audio-armhf.tar.gz` |
| Android stream endpoint (own version line) | `Zephyr-Connect-Endpoint-<version>.apk`, see GitHub Releases |
| Agent plugin (MCP) | `Zephyr-HiFi-Kit-mcp-plugin-1.22-windows-amd64.zip` / `-linux-amd64.zip` / `-linux-arm64.zip` |
| Container image | `ghcr.io/eyebright/zephyr-hifi-kit-server:1.22` |

The public product name is Zephyr HiFi Kit. **Internal `hifihub` service names, paths, environment variables and APIs remain compatible.** Terminal debs still declare `Package: hifihub-agent`; `/dl/` uses `hifihub-agent_1.22_<arch>.deb` for management and `hifihub-agent_1.22_<arch>_audio.deb` for audio. Do not rename existing configuration just to match the new branding.

The agent plugin ships with the matching server release: unpack `Zephyr-HiFi-Kit-mcp-plugin-1.22-<platform>.zip` and place the `hifihub-player` folder inside it into your agent's plugin directory. The packaged `.mcp.json` already points at `bin/hifihub-mcp` for that platform. It connects to `http://127.0.0.1:8080` by default and picks up a local admin session; remote deployments must set `HIFIHUB_BASE_URL` and `HIFIHUB_SESSION_COOKIE`. See the [plugin guide](plugins/hifihub-player/README.md).

## Quick start

### Windows server

Run the one-line install in PowerShell (resolves the latest Release, downloads `setup.exe`, verifies it against the release `SHA256SUMS` and installs silently):

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"
```

The script uses the existing per-user `Zephyr-HiFi-Kit-server-1.22-windows-amd64-setup.exe`, installing to `%LOCALAPPDATA%\Zephyr-HiFi-Kit\server` with Start Menu entries and a start-at-sign-in task — no Windows Service, no firewall or execution-policy changes — then starts the server in the foreground (`Ctrl+C` stops it). Windows amd64 only (Arm64 Windows 11 runs the x64 build via emulation; 32-bit Windows is unsupported). Because `irm | iex` cannot pass arguments, pin a version with `$env:ZEPHYR_VERSION='1.22'`; a saved copy also accepts `-Version 1.22`, `-DryRun` and `-NoStart`. See [INSTALL.md](INSTALL.md) section 2.1.

For offline or restricted environments, install manually: extract the ZIP and enter its same-named directory in PowerShell:

```powershell
Expand-Archive -LiteralPath .\Zephyr-HiFi-Kit-server-1.22-windows-amd64.zip -DestinationPath .
Set-Location .\Zephyr-HiFi-Kit-server-1.22-windows-amd64
.\start.ps1
```

Open `http://localhost:8080/`. The launcher defaults to HTTP `127.0.0.1:8080`, ZAT `0.0.0.0:7800`, and `$env:LOCALAPPDATA\Zephyr-HiFi-Kit\data` for persistent data. Set `HIFIHUB_DATA_DIR` to the original data directory before starting a migrated installation. Server self-update, automatic update application and terminal version convergence default to disabled in this launcher. For direct audio, choose “Server local audio” on the sidebar's Devices page; see [INSTALL.md](INSTALL.md) section 2.6.

If script execution is restricted, do not disable execution policy system-wide. You can run the EXE directly from the extracted directory after setting the environment explicitly:

```powershell
$root = (Get-Location).Path
if (-not $env:HIFIHUB_DATA_DIR) {
    $env:HIFIHUB_DATA_DIR = Join-Path $env:LOCALAPPDATA 'Zephyr-HiFi-Kit\data'
}
$env:HIFIHUB_LISTEN = '127.0.0.1:8080'
$env:HIFIHUB_ZAT_ADDR = '0.0.0.0:7800'
$env:HIFIHUB_DIST_DIR = Join-Path $root 'dist'
$env:HIFIHUB_GPG_HOME = Join-Path $env:HIFIHUB_DATA_DIR 'gnupg'
$env:HIFIHUB_MOUNT_DIR = Join-Path $env:HIFIHUB_DATA_DIR 'mounts'
$env:HIFIHUB_MOUNT_CRED_DIR = Join-Path $env:HIFIHUB_DATA_DIR 'cifs'
$env:HIFIHUB_SIGNATURE_MODE = 'enforce'
$env:HIFIHUB_UPDATE_SELF = 'false'
$env:HIFIHUB_UPDATE_AUTO = 'false'
$env:HIFIHUB_UPDATE_FLEET = 'false'
[System.IO.Directory]::CreateDirectory($env:HIFIHUB_GPG_HOME) | Out-Null
& (Join-Path $root 'Zephyr-HiFi-Kit-server.exe')
```

For LAN access, explicitly set `HIFIHUB_LISTEN` to the desired LAN address and permit only trusted LAN peers through the firewall. TCP 8080 is HTTP/API/downloads; TCP 7800 is ZAT. Changing the bind address does not enable remote administrator login. Read the authentication and reverse-proxy limitations below before exposing a listener.

The same release also carries `Zephyr-HiFi-Kit-server-1.22-windows-amd64-setup.exe`. It installs exactly the directory above, per user, under `%LOCALAPPDATA%\Zephyr-HiFi-Kit\server`, with Start Menu entries and an optional start-at-sign-in task; it registers no Windows Service, changes no firewall rule or execution policy, and its uninstaller removes program files while leaving the data directory alone. See [INSTALL.md](INSTALL.md) section 2.10.

The Windows distribution set contains management terminal packages. For actual Linux-terminal playback, replace `dist/` with the matching 1.22 audio distribution set: update the installer, audio deb and `SHA256SUMS` together. Do this before enabling fleet convergence; otherwise management packages can replace audio-capable terminals. Keep unrelated architecture files and checksums consistent.

Windows upgrades are manual: stop playback and the server process, back up the complete data directory and configuration, replace the program and distribution files, then restart using the same data path. The package does not promise in-place self-update. Local source paths refer to the server, not the browser's computer; Windows SMB access uses the server account's network session and share permissions.

### Linux server

Install on a trusted network. The Linux template defaults to `0.0.0.0:8080`, so restrict access before startup.

Run the one-line install on the server (resolves the latest Release, picks the package for the architecture, verifies it against the release `SHA256SUMS` and runs the bundled `server/install.sh`):

```sh
curl -fsSL https://zephyr.hk/install.sh | sudo bash
```

Linux amd64/arm64 only, with root and systemd required. The management edition is the default; append `--audio` for the audio edition (`curl -fsSL https://zephyr.hk/install.sh | sudo bash -s -- --audio`), pin a version with `--version 1.22`, and print the resolved URLs without installing using `--dry-run`.

For offline or restricted environments, install manually:

```sh
sudo apt-get update
sudo apt-get install -y gnupg
tar -xzf Zephyr-HiFi-Kit-server-1.11.tar.gz
cd Zephyr-HiFi-Kit-server-1.22/server
sudo ./install.sh
curl -fsS http://127.0.0.1:8080/api/v1/health
```

For native FLAC decoding, use the audio server bundle for the host architecture (or add `--audio` to the one-line command above) and install its matching libFLAC runtime. Configuration remains in `/etc/hifihub/server.env`; state remains in `/var/lib/hifihub-server`. A headless server can be administered through an SSH local port forward and a localhost browser URL; see [INSTALL.md](INSTALL.md).

### Welcome and three-step setup

1. **Administrator and security:** create the administrator through localhost on the server. Supply a 1–40-character display name and a password of at least 12 characters. The name personalizes greetings; it is not another login account. Existing administrators sign in automatically on localhost and still enter their password for remote use.
2. **Add music sources:** under Settings → Music folders, add a local directory or NAS share, enable/mount it, test access and scan. This step may be deferred.
3. **Connect playback terminals:** issue a one-time token in the terminal center, install on the target device manually, confirm it is online, authorize it and select its audio output.

You can skip the welcome screen and resume from Settings → Administrator and preferences. Skipping only hides the guide; it does not mark configuration complete. Finishing the guide returns to the home page without starting playback. Legacy instances with an administrator are not forced to reset their password or repeat onboarding.

**Initial setup is stricter than login:** current code permits initialization only through a local localhost connection. Administrator login is accepted in a secure context — TLS as seen by the server, or a strict loopback connection — and, with `HIFIHUB_ADMIN_ALLOW_HTTP=true` (the shipped default), also over plain HTTP from a private/LAN source address; public or non-private sources still need HTTPS or a connection on the server itself, and `HIFIHUB_ADMIN_ALLOW_HTTP=false` closes cleartext administration again. Cleartext management, playback pairing and forced redirection are runtime switches: the console moves them in the remote-controller list's "How the server is reached" panel, the change is stored and takes effect on the next request, and the environment only seeds the first boot (see INSTALL.md 3.3). The local network needs no password at all: while `HIFIHUB_LAN_ADMIN=true` (the shipped default), a request whose real source is the server itself or a private address acts as the administrator, and setting it to `false` asks every device for the password once more (a browser on the server keeps getting its session automatically, as before). The decision uses the address the connection arrived from. `X-Forwarded-For` is read only when that address is itself the server or a machine inside the network, so a client out on the internet gains nothing by claiming a LAN address — a forwarded header can only move a request out of the grant, never into it. `Forwarded`/`X-Forwarded-Proto` are never trusted, so terminating TLS at a proxy does not make administrator authentication pass on its own. Same-origin, CSRF, JSON and cross-site checks apply to a local source exactly as they do anywhere else. Keep an eye on what the network can observe: on a shared network a cleartext login carries the password and session cookie in the open, and any device on that network is an administrator while the grant is on. Do not spoof headers or weaken authorization to work around this restriction. From a phone on the same LAN, the first-choice entry is `https://<hostname>.local:8443/`: the server advertises its hostname over mDNS, and the SRV/A records and the certificate SAN derive from the same name (see INSTALL.md 3.3).

### Enroll a terminal

Sign in as administrator and open Audio Devices → Add terminal to obtain the token and installation command. Use a server LAN address reachable from the terminal, not localhost. The Linux installer chooses the architecture automatically. On Android, install the APK: first launch auto-discovers the server on the LAN, and the address only needs to be typed when the scan finds nothing; then enter the 6–8 digit numeric code and optional alias. Enrollment, online status and authorization are separate states; the built-in three seats still require explicit per-terminal authorization.

Audio Devices shows each terminal's current version, the server target version and its build flavor (audio or management), with single and batch Agent upgrades. Upgrades verify SHA256, wait for playing terminals to become idle, and select the package matching the build flavor so an audio terminal is never replaced by a management build; see INSTALL.md 6.3 for importing audio packages.

## Upgrades and security

- **Upgrade from 0.4.3 to 1.22 manually once.** The old updater hard-codes the former asset names; the new release cannot repair asset selection in the old running process.
- Windows uses manual process replacement with data preservation. Containers are upgraded by replacing the image while retaining the data volume.
- Linux self-update and terminal convergence depend on enabled settings, suitable assets, verification, runtime permissions and playback gates; unattended upgrades are not guaranteed in every deployment.
- Keep `HIFIHUB_SIGNATURE_MODE=enforce` in production. Install GPG and import trusted public keys when signature verification is needed. Keep signing private keys offline or on a controlled signing host; release packages must not contain private keys, passwords or private music libraries. Locally supplied packages need no signature of their own: when a detached signature is missing the server signs the artifact with its own key and verifies it before storing it, and `HIFIHUB_SIGNING_KEY` pins the signing key.
- The built-in administrator is not a universal access barrier for all APIs. Restrict network access; do not expose HTTP, ZAT or terminal-local consoles directly to the public Internet.

## Development

`cmd/hifihub-server/` is the server entry point; `internal/` contains APIs, library services, decoders and the embedded console; `agent/` is a separate Go module; `zat/` holds the shared transport; `packaging/` and `scripts/` contain deployment/build tooling. `prototype/` is not evidence of implemented runtime functionality.

Use a Go toolchain satisfying `go.mod` (currently `go 1.27.4`). From the repository root:

```sh
VERSION=1.22 sh scripts/build-release.sh
go test ./...
go -C agent test ./...
node --test internal/web/*.test.cjs
```

Linux audio builds additionally require CGO and libFLAC/ALSA development libraries. Android builds require the SDK/NDK and Gradle. See [INSTALL.md](INSTALL.md) for details. These are reproduction commands, not a claim that they were executed during this documentation update.

[Website](https://zephyr.hk) · services@zephyr.hk · GNU AGPL-3.0 [LICENSE](LICENSE) · [NOTICE](NOTICE) · [Third-party notices](THIRD_PARTY_NOTICES.md)
