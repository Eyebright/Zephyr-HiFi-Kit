# Zephyr HiFi Kit

**和风HiFi音乐播放套件 · Version 0.99 · Release tag `v0.99`**

[Language selection](README.md) · [繁體中文](README.zh-Hant.md) · [简体中文](README.cn.md) · [Installation guide](INSTALL.md) · [Changelog](CHANGELOG.md)

Zephyr HiFi Kit connects music files, a searchable library and local or network playback devices. The server reads local directories or NAS shares, provides an embedded web console, manages playback queues, plays through the server host's own default output on Windows and Linux, and streams audio through ZAT (Zephyr Audio Transport). It also provides terminal enrollment, software delivery, licensing and maintenance.

Servers target Linux amd64/arm64 and Windows amd64. Linux audio terminals use ALSA; Android terminals use AAudio. **Both the Linux and Windows server can play through the system default output directly and can also stream to remote terminals; the Windows side is not an automatically registered system service.**

## What is new in 0.99

0.99 is the topology network-output and terminal-health batch after 0.98: the first nine bullets are the new work, and the bullets after them describe what 0.98 and 0.97 introduced and this release carries in full.

- The topology view gains a network playback device layer: beyond server → terminal → terminal-attached outputs, online network playback devices (DLNA renderers, AirPlay speakers and friends) are listed as their own layer with enabled state and failure reason.
- The phone's bottom navigation swaps the cast shortcut for playlists, putting a direct playlists entry on the controller's bottom bar.
- Terminal health goes white-box: the agent heartbeat reports process-level CPU/memory (`/proc/self`) and the process holding the DAC, terminal cards split whole-machine from agent-own usage and name the DAC holder, and alerting adds node_offline, node_temp (≥80 °C) and node_cpu (≥90 %) rules reusing the 24-hour post-ack silence hysteresis.
- IR remote volume keys: KEY_VOLUMEUP/VOLUMEDOWN/MUTE drive ±5 % steps and mute against the ZAT snapshot volume as the single source of truth, in sync with the console slider.
- Reconnection turns aggressive: the first 30 seconds after a drop retry on 1s,1s,2s,2s… capped at 5s so brief flickers recover in seconds; past the window the original doubling sequence resumes with the same ceiling.
- Security close-out: terminals holding an SPKI pin refuse the plaintext fallback on TLS probe timeout or handshake failure — previously the only downgrade path — and the reason lands in the snapshot Detail for the console.
- Players show the negotiated output rate (`output_rate`) with a warning badge and explanation when the source rate differs; the PWA offline cold start is fixed by inlining `ZEPHYR_CONFIG` into `index.html` and deleting `server-config.js`, the one file the precache manifest missed.
- Front-end guardrails and concurrency: a new ACT/CHG static consistency test matches `data-act` producers against the registry both ways with dynamic keys allowlisted, dead catalogue keys, orphan actions, zero-call functions and the callerless album-regroup maintenance routes are removed, alerts dual writes share a sequence number, topology refreshes coalesce while busy, and AirPlay pairing polling skips hidden tabs.
- Front-end cache: `CACHE_VERSION` in `sw.js` moves to v64 (v61 in 0.98; v62 on the navigation line, v63 on the topology line, v64 for this batch).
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
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, MCP plugin and website downloads all use 0.99.
- Upgrading: from 0.98 this swaps binaries and the embedded console — no schema, queue or grant migration is involved. The 0.97-on-0.96 notes still apply: it too is a binary swap, the queue's `shuffle_order` column is cleared by the program itself, the transcode path and DTS surround discs depend on ffmpeg, and the udev chain that the USB gate relies on landed in 0.96 (see [INSTALL.md](INSTALL.md)). See the upgrade notes in [CHANGELOG.md](CHANGELOG.md).

## Capabilities and limits

| Area | Implemented behavior and limitations |
|---|---|
| Music sources | Server-side absolute directories and SMB/NAS shares; Windows uses system SMB/UNC sessions, while Linux has a CIFS backend and can also read pre-mounted directories |
| Source lifecycle | Reuse of an existing physical source; incremental scans skip files whose size and modification time are unchanged; full rescans are available; archiving retains catalog entries and source identity without deleting music files |
| Library | Artist, album, track, genre, year, composer and folder browsing; search, sorting, pagination, favorites, playlists, history and listening statistics |
| Playback | ZAT streaming plus local server output (WinMM on Windows, aplay/pw-play/paplay on Linux); per-device queues and order (idle queue actions start playback), pause/resume/stop, seeking, volume, 16-band EQ/PEQ and sleep timers. Remote terminals support DSD PCM/DoP; local PCM output does not support MQA/DoP bit-perfect passthrough |
| Network outputs | UPnP/DLNA renderers and (Linux servers) AirPlay speakers appear in 播放设备 as soon as discovery finds them and stay switched off until the operator turns one on; nothing can be pushed to a device nobody enabled, which is reported as `device_not_activated`. Enabled state follows the stable device id across address changes and restarts, offline devices are marked offline rather than removed, DLNA pulls audio over the one-time-token stream port `7900`, which needs a firewall rule for the trusted subnet, and AirPlay is push — the speaker never dials back, so no extra listening port opens, only mDNS reachability on the LAN |
| Administrator | One administrator, session cookies and a display name; localhost receives a trusted session automatically while remote administration still requires explicit login; not a multi-user or role-switching system, and sensitive handlers validate access on the server |
| First run | Skippable welcome screen and three-step setup; persisted display name and progress; skipping does not create a password, install terminals or bypass authorization |
| Terminals | One-time enrollment tokens, SSH auto-install with host-key confirmation, online status, per-terminal authorization, DAC and playback-protection settings, Linux software installation and system maintenance |
| Delivery and licensing | Signed artifacts, BOM desired state, jobs, staged delivery and audit logs; app catalog split into public and self-supplied apps; 3 built-in terminal seats, expandable with an offline-signed license |
| Agent access | The `hifihub-player` MCP plugin reuses the server admin API for library search, queue and playback control plus per-device equalisation; localhost obtains an admin session automatically while remote deployments supply their own cookie; it bypasses neither seat licensing nor play gates |
| Maintenance | Music-data export/restore, artwork capacity/missing/orphan reporting and cleanup; exports contain cover metadata only, so artwork files must travel with a whole-data-directory backup. This is not a complete backup of credentials, node identities or original audio files |

This describes source-code capabilities, not acceptance testing on every platform. Release 0.99 follows the CI verification pipeline (including a Windows host job and audio-build tests) and is continuously exercised on the local production server; there is still no claim that every format, DAC, NAS or synchronized multi-room configuration has been verified.

### Choosing an audio build

- **Management server:** the pure-Go build decodes FLAC (16/24/32-bit) and supported integer PCM WAV; the Linux CGO audio build uses libFLAC. MQA / MQA-CD is detected and passed through bit-perfectly to the DAC (no resampling, software volume locked); unfolding stays in the DAC. DSD defaults to PCM conversion; bit-perfect DoP requires explicit per-device selection, with an ffmpeg PCM fallback when DoP is rejected; native DSD transport is still planned.
- **Local server audio:** the outputs enumerated on the server machine are offered and playback uses the one you pick, without consuming a terminal seat — WinMM on Windows, S16LE PCM piped into `aplay`, `pw-play` or `paplay` on Linux. Both support S16LE, the existing sample-rate list and up to two channels; ffmpeg converts other PCM/DSD input. MQA/DoP bit-perfect passthrough is not supported. Linux needs one of those three commands and an account in the `audio` group.
- **AirPlay output:** Linux servers only, because the upstream `cliairplay` publishes Linux binaries. Decoded S16LE PCM at 44.1 kHz/stereo is piped into the sidecar, which owns the RAOP and AirPlay 2 session; DSD and higher rates are converted to PCM first, and the release bundle carries the pinned binary. Nothing connects back to the server, so no firewall port opens — what matters is that the server can reach the speaker's subnet and that mDNS gets through. One speaker plays per session, with multi-room left for a later release.
- **Management Linux terminal:** no ALSA playback backend. It supports management and delivery, not audible ZAT playback. Install an audio terminal build to play music.
- **Audio Linux terminal:** CGO + ALSA. Preserving the original sample rate and bit depth depends on the DAC, device selection, volume and other settings; “bit-perfect” output is not an unconditional guarantee.
- **Linux terminal support matrix:** Ubuntu 22.04/24.04, Debian 12 and Raspberry Pi OS Bookworm are the initially supported releases; derivatives whose `ID_LIKE` points at Debian/Ubuntu (such as Armbian) install after a warning. Management and audio packages cover amd64, arm64 and armhf; Raspberry Pi OS does not support amd64. Terminals with a sound card prefer the audio package. The installer and terminal console both report compatibility checks.
- **Android:** AAudio requests exclusive mode first and may fall back to shared mode. Results depend on the device and system audio path.
- `ffmpeg` is an install-time dependency: the Linux installer installs it when missing (and the container image ships it), while the Windows start script detects its absence and prints a `winget install Gyan.FFmpeg` command — the ZIP still bundles no external tools. Set `HIFIHUB_FFMPEG` to point at a self-supplied binary. `ffprobe` and GPG remain optional per-feature installs; see [INSTALL.md](INSTALL.md) for their uses and current decoding limits — installing tools does not automatically enable every playback format.

## Get 0.99

Choose `v0.99` in the [existing repository's Releases](https://github.com/Eyebright/Zephyr-HiFi-Kit/releases) and verify the published checksums. The naming table below does not assert that assets have already been uploaded.

| Purpose | Release asset |
|---|---|
| Multi-architecture Linux management server | `Zephyr-HiFi-Kit-server-0.99.tar.gz` |
| Linux audio server | `Zephyr-HiFi-Kit-server-0.99-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-server-0.99-audio-arm64.tar.gz` |
| Windows amd64 server | `Zephyr-HiFi-Kit-server-0.99-windows-amd64.zip` |
| Windows amd64 server installer (optional, per-user) | `Zephyr-HiFi-Kit-server-0.99-windows-amd64-setup.exe` |
| Linux management terminal debs | `Zephyr-HiFi-Kit-terminal-0.99-linux-amd64.deb` / `Zephyr-HiFi-Kit-terminal-0.99-linux-arm64.deb` / `Zephyr-HiFi-Kit-terminal-0.99-linux-armhf.deb` |
| Linux management terminal collection | `Zephyr-HiFi-Kit-terminal-0.99-linux.tar.gz` |
| Linux audio terminal bundle | `Zephyr-HiFi-Kit-terminal-0.99-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-terminal-0.99-audio-arm64.tar.gz` / `Zephyr-HiFi-Kit-terminal-0.99-audio-armhf.tar.gz` |
| Android terminal | `Zephyr-HiFi-Kit-terminal-0.99.apk` |
| Agent plugin (MCP) | `Zephyr-HiFi-Kit-mcp-plugin-0.99-windows-amd64.zip` / `-linux-amd64.zip` / `-linux-arm64.zip` |
| Container image | `ghcr.io/eyebright/zephyr-hifi-kit-server:0.99` |

The public product name is Zephyr HiFi Kit. **Internal `hifihub` service names, paths, environment variables and APIs remain compatible.** Terminal debs still declare `Package: hifihub-agent`; `/dl/` uses `hifihub-agent_0.99_<arch>.deb` for management and `hifihub-agent_0.99_<arch>_audio.deb` for audio. Do not rename existing configuration just to match the new branding.

The agent plugin ships with the matching server release: unpack `Zephyr-HiFi-Kit-mcp-plugin-0.99-<platform>.zip` and place the `hifihub-player` folder inside it into your agent's plugin directory. The packaged `.mcp.json` already points at `bin/hifihub-mcp` for that platform. It connects to `http://127.0.0.1:8080` by default and picks up a local admin session; remote deployments must set `HIFIHUB_BASE_URL` and `HIFIHUB_SESSION_COOKIE`. See the [plugin guide](plugins/hifihub-player/README.md).

## Quick start

### Windows server

Extract the ZIP and enter its same-named directory in PowerShell:

```powershell
Expand-Archive -LiteralPath .\Zephyr-HiFi-Kit-server-0.99-windows-amd64.zip -DestinationPath .
Set-Location .\Zephyr-HiFi-Kit-server-0.99-windows-amd64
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

The same release also carries `Zephyr-HiFi-Kit-server-0.99-windows-amd64-setup.exe`. It installs exactly the directory above, per user, under `%LOCALAPPDATA%\Zephyr-HiFi-Kit\server`, with Start Menu entries and an optional start-at-sign-in task; it registers no Windows Service, changes no firewall rule or execution policy, and its uninstaller removes program files while leaving the data directory alone. See [INSTALL.md](INSTALL.md) section 2.10.

The Windows distribution set contains management terminal packages. For actual Linux-terminal playback, replace `dist/` with the matching 0.99 audio distribution set: update the installer, audio deb and `SHA256SUMS` together. Do this before enabling fleet convergence; otherwise management packages can replace audio-capable terminals. Keep unrelated architecture files and checksums consistent.

Windows upgrades are manual: stop playback and the server process, back up the complete data directory and configuration, replace the program and distribution files, then restart using the same data path. The package does not promise in-place self-update. Local source paths refer to the server, not the browser's computer; Windows SMB access uses the server account's network session and share permissions.

### Linux server

Install on a trusted network. The Linux template defaults to `0.0.0.0:8080`, so restrict access before startup.

```sh
sudo apt-get update
sudo apt-get install -y gnupg
tar -xzf Zephyr-HiFi-Kit-server-0.99.tar.gz
cd Zephyr-HiFi-Kit-server-0.99/server
sudo ./install.sh
curl -fsS http://127.0.0.1:8080/api/v1/health
```

For native FLAC decoding, use the audio server bundle for the host architecture and install its matching libFLAC runtime. Configuration remains in `/etc/hifihub/server.env`; state remains in `/var/lib/hifihub-server`. A headless server can be administered through an SSH local port forward and a localhost browser URL; see [INSTALL.md](INSTALL.md).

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

- **Upgrade from 0.4.3 to 0.99 manually once.** The old updater hard-codes the former asset names; the new release cannot repair asset selection in the old running process.
- Windows uses manual process replacement with data preservation. Containers are upgraded by replacing the image while retaining the data volume.
- Linux self-update and terminal convergence depend on enabled settings, suitable assets, verification, runtime permissions and playback gates; unattended upgrades are not guaranteed in every deployment.
- Keep `HIFIHUB_SIGNATURE_MODE=enforce` in production. Install GPG and import trusted public keys when signature verification is needed. Keep signing private keys offline or on a controlled signing host; release packages must not contain private keys, passwords or private music libraries. Locally supplied packages need no signature of their own: when a detached signature is missing the server signs the artifact with its own key and verifies it before storing it, and `HIFIHUB_SIGNING_KEY` pins the signing key.
- The built-in administrator is not a universal access barrier for all APIs. Restrict network access; do not expose HTTP, ZAT or terminal-local consoles directly to the public Internet.

## Development

`cmd/hifihub-server/` is the server entry point; `internal/` contains APIs, library services, decoders and the embedded console; `agent/` is a separate Go module; `zat/` holds the shared transport; `packaging/` and `scripts/` contain deployment/build tooling. `prototype/` is not evidence of implemented runtime functionality.

Use a Go toolchain satisfying `go.mod` (currently `go 1.27.4`). From the repository root:

```sh
VERSION=0.99 sh scripts/build-release.sh
go test ./...
go -C agent test ./...
node --test internal/web/*.test.cjs
```

Linux audio builds additionally require CGO and libFLAC/ALSA development libraries. Android builds require the SDK/NDK and Gradle. See [INSTALL.md](INSTALL.md) for details. These are reproduction commands, not a claim that they were executed during this documentation update.

[Website](https://zephyr.hk) · services@zephyr.hk · GNU AGPL-3.0 [LICENSE](LICENSE) · [NOTICE](NOTICE) · [Third-party notices](THIRD_PARTY_NOTICES.md)
