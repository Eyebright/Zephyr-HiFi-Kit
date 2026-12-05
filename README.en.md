# Zephyr HiFi Kit

**和风HiFi音乐播放套件 · Version 0.91 · Release tag `v0.91`**

[Language selection](README.md) · [简体中文](README.cn.md) · [Installation guide](INSTALL.md) · [Changelog](CHANGELOG.md)

Zephyr HiFi Kit connects music files, a searchable library and local or network playback devices. The server reads local directories or NAS shares, provides an embedded web console, manages playback queues, plays through the Windows host's default output and streams audio through ZAT (Zephyr Audio Transport). It also provides terminal enrollment, software delivery, licensing and maintenance.

Servers target Linux amd64/arm64 and Windows amd64. Linux audio terminals use ALSA; Android terminals use AAudio. **The Windows server can play through the system default output directly and can also stream to remote terminals; it is not an automatically registered Windows system service.**

## What is new in 0.91

- The feature set is 0.90's, plus two changes: the license formally becomes **GNU AGPL-3.0**, and output rows on narrow screens (<720px) get a 44px touch height. The number is 0.91 rather than 0.90.1 because the pipeline reads a three-segment tag as an Android-only hotfix line, which would publish a patch release with no server artifact. The bullets below describe what 0.90 introduced and this release carries over.
- The playback-device page is a topology view: the same devices are no longer listed twice on one page. The server sits in the middle, terminals are cards, their outputs hang underneath and a link means audio is actually flowing. A 拓扑 / 列表 segmented control stays in the page header, remembers the choice, and the list mode opens each terminal's outputs directly. On narrow screens (<720px) it becomes a vertical tree — expand a terminal card, tap an output for a bottom sheet.
- One request reads the whole map: a new `GET /api/v1/topology` aggregate replaces one call per terminal; sessions that cannot use it fall back to the per-node path and say so on the map.
- Three groups the map could not show before: newly discovered but unregistered terminals wait outside the ring as dashed cards with inline add / ignore (ignore silences one for a day), authorized playback controllers arrive as cards with a detail and a revoke, and ready-but-silent outputs appear once the idle-links toggle is on. A terminal can now announce itself with nobody typing an address — new enrollment protocol plus an agent mDNS service type, and the server dials back and compares the fingerprint before anything is registered.
- Concurrent plays no longer stack: the several play requests a single tap can produce within tens of milliseconds are serialized per terminal. Supersede-and-install happens under one lock, SETUP acknowledgements are routed by session, a superseded request stops quietly, identical (terminal, device, track) requests share one execution, and auto-advance is single-flight — so `终端 SETUP 失败（播放被新请求取代）` no longer drags a server-side PCM fallback behind it.
- Console feel: an unchanged 4-second poll no longer rebuilds the DOM, the cover art resolves to one hash, time-dependent text is patched in place, queue rows reorder by drag while double-click keeps working, and sample rate, bit depth and channel count come from the API instead of being guessed from the container.
- Operations fixes: the settings device list follows a terminal's heartbeat peer address after a DHCP change, a ZAT TLS connection is no longer overwritten by the plaintext writer when the handshake finishes asynchronously, an acknowledged alert stays quiet for 24 hours per kind and node across restarts, and the installer tells "already root" apart from "sudo is missing".
- Carried over from 0.89: zero-configuration terminal discovery (`_zephyr-audio._tcp.local`, with the subnet sweep and signed `/api/v1/discover` fallback), ZAT TLS with SPKI pinning, the full-viewport console with real source specs in the queue, and the `e2e/` Playwright suite. From 0.88: the LAN-reachable defaults (no forced HTTPS redirect, no pairing code on the local network, cleartext management allowed from private sources), the read-only “How the server is reached” block, headless `hifihub-server admin` over the local control socket, the self-signed HTTPS console and the public / play / administrator route tiers.
- License change: this repository now ships **GNU AGPL-3.0** (full text in [LICENSE](LICENSE)), effective with 0.91. AGPL-3.0 allows commercial use and redistribution, but treats offering a modified version over a network as distribution: anyone doing so must also offer its complete corresponding source and keep the copyright and license notices. v0.90 and earlier artifacts stay under the terms they were published with (PolyForm Noncommercial 1.0.0 for 0.88–0.89, MIT for 0.87 and older); copies already received keep those terms.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, MCP plugin and website downloads all use 0.91.
- Upgrading: moving from 0.90 is a binary swap — the database, administrator settings, library index and play grants need no migration, since this release changes one narrow-screen CSS rule plus the version string. From anything older than 0.90, a clean install is still recommended; back up the data directory first. On a LAN, prefer `http://<host>:8080`; 8443 uses the self-signed leaf whose SAN set does not contain a `.local` name, so a browser warns once. See the upgrade notes in [CHANGELOG.md](CHANGELOG.md).
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, MCP plugin and website downloads all use 0.91.

## Capabilities and limits

| Area | Implemented behavior and limitations |
|---|---|
| Music sources | Server-side absolute directories and SMB/NAS shares; Windows uses system SMB/UNC sessions, while Linux has a CIFS backend and can also read pre-mounted directories |
| Source lifecycle | Reuse of an existing physical source; incremental scans skip files whose size and modification time are unchanged; full rescans are available; archiving retains catalog entries and source identity without deleting music files |
| Library | Artist, album, track, genre, year, composer and folder browsing; search, sorting, pagination, favorites, playlists, history and listening statistics |
| Playback | ZAT streaming plus local Windows server output; per-device queues and order (idle queue actions start playback), pause/resume/stop, seeking, volume, 16-band EQ/PEQ and sleep timers. Remote terminals support DSD PCM/DoP; local PCM output does not support MQA/DoP bit-perfect passthrough |
| Administrator | One administrator, session cookies and a display name; localhost receives a trusted session automatically while remote administration still requires explicit login; not a multi-user or role-switching system, and sensitive handlers validate access on the server |
| First run | Skippable welcome screen and three-step setup; persisted display name and progress; skipping does not create a password, install terminals or bypass authorization |
| Terminals | One-time enrollment tokens, SSH auto-install with host-key confirmation, online status, per-terminal authorization, DAC and playback-protection settings, Linux software installation and system maintenance |
| Delivery and licensing | Signed artifacts, BOM desired state, jobs, staged delivery and audit logs; app catalog split into public and self-supplied apps; 3 built-in terminal seats, expandable with an offline-signed license |
| Agent access | The `hifihub-player` MCP plugin reuses the server admin API for library search, queue and playback control plus per-device equalisation; localhost obtains an admin session automatically while remote deployments supply their own cookie; it bypasses neither seat licensing nor play gates |
| Maintenance | Music-data export/restore, artwork capacity/missing/orphan reporting and cleanup; exports contain cover metadata only, so artwork files must travel with a whole-data-directory backup. This is not a complete backup of credentials, node identities or original audio files |

This describes source-code capabilities, not acceptance testing on every platform. Release 0.91 follows the CI verification pipeline (including a Windows host job and audio-build tests) and is continuously exercised on the local production server; there is still no claim that every format, DAC, NAS or synchronized multi-room configuration has been verified.

### Choosing an audio build

- **Management server:** the pure-Go build decodes FLAC (16/24/32-bit) and supported integer PCM WAV; the Linux CGO audio build uses libFLAC. MQA / MQA-CD is detected and passed through bit-perfectly to the DAC (no resampling, software volume locked); unfolding stays in the DAC. DSD defaults to PCM conversion; bit-perfect DoP requires explicit per-device selection, with an ffmpeg PCM fallback when DoP is rejected; native DSD transport is still planned.
- **Local Windows server audio:** `local::default` uses WinMM and the system default output without consuming a terminal seat. It supports S16LE, the existing sample-rate list and up to two channels; ffmpeg converts other PCM/DSD input. MQA/DoP bit-perfect passthrough is not supported.
- **Management Linux terminal:** no ALSA playback backend. It supports management and delivery, not audible ZAT playback. Install an audio terminal build to play music.
- **Audio Linux terminal:** CGO + ALSA. Preserving the original sample rate and bit depth depends on the DAC, device selection, volume and other settings; “bit-perfect” output is not an unconditional guarantee.
- **Linux terminal support matrix:** Ubuntu 22.04/24.04, Debian 12 and Raspberry Pi OS Bookworm are the initially supported releases; derivatives whose `ID_LIKE` points at Debian/Ubuntu (such as Armbian) install after a warning. Management and audio packages cover amd64, arm64 and armhf; Raspberry Pi OS does not support amd64. Terminals with a sound card prefer the audio package. The installer and terminal console both report compatibility checks.
- **Android:** AAudio requests exclusive mode first and may fall back to shared mode. Results depend on the device and system audio path.
- `ffmpeg`, `ffprobe` and GPG are optional external installations, not bundled with the Windows ZIP. See [INSTALL.md](INSTALL.md) for their function-specific uses and current decoding limits; installing tools does not automatically enable every playback format.

## Get 0.91

Choose `v0.91` in the [existing repository's Releases](https://github.com/Eyebright/Zephyr-HiFi-Kit/releases) and verify the published checksums. The naming table below does not assert that assets have already been uploaded.

| Purpose | Release asset |
|---|---|
| Multi-architecture Linux management server | `Zephyr-HiFi-Kit-server-0.91.tar.gz` |
| Linux audio server | `Zephyr-HiFi-Kit-server-0.91-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-server-0.91-audio-arm64.tar.gz` |
| Windows amd64 server | `Zephyr-HiFi-Kit-server-0.91-windows-amd64.zip` |
| Linux management terminal debs | `Zephyr-HiFi-Kit-terminal-0.91-linux-amd64.deb` / `Zephyr-HiFi-Kit-terminal-0.91-linux-arm64.deb` / `Zephyr-HiFi-Kit-terminal-0.91-linux-armhf.deb` |
| Linux management terminal collection | `Zephyr-HiFi-Kit-terminal-0.91-linux.tar.gz` |
| Linux audio terminal bundle | `Zephyr-HiFi-Kit-terminal-0.91-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-terminal-0.91-audio-arm64.tar.gz` / `Zephyr-HiFi-Kit-terminal-0.91-audio-armhf.tar.gz` |
| Android terminal | `Zephyr-HiFi-Kit-terminal-0.91.apk` |
| Agent plugin (MCP) | `Zephyr-HiFi-Kit-mcp-plugin-0.91-windows-amd64.zip` / `-linux-amd64.zip` / `-linux-arm64.zip` |
| Container image | `ghcr.io/eyebright/zephyr-hifi-kit-server:0.91` |

The public product name is Zephyr HiFi Kit. **Internal `hifihub` service names, paths, environment variables and APIs remain compatible.** Terminal debs still declare `Package: hifihub-agent`; `/dl/` uses `hifihub-agent_0.91_<arch>.deb` for management and `hifihub-agent_0.91_<arch>_audio.deb` for audio. Do not rename existing configuration just to match the new branding.

The agent plugin ships with the matching server release: unpack `Zephyr-HiFi-Kit-mcp-plugin-0.91-<platform>.zip` and place the `hifihub-player` folder inside it into your agent's plugin directory. The packaged `.mcp.json` already points at `bin/hifihub-mcp` for that platform. It connects to `http://127.0.0.1:8080` by default and picks up a local admin session; remote deployments must set `HIFIHUB_BASE_URL` and `HIFIHUB_SESSION_COOKIE`. See the [plugin guide](plugins/hifihub-player/README.md).

## Quick start

### Windows server

Extract the ZIP and enter its same-named directory in PowerShell:

```powershell
Expand-Archive -LiteralPath .\Zephyr-HiFi-Kit-server-0.91-windows-amd64.zip -DestinationPath .
Set-Location .\Zephyr-HiFi-Kit-server-0.91-windows-amd64
.\start.ps1
```

Open `http://localhost:8080/`. The launcher defaults to HTTP `127.0.0.1:8080`, ZAT `0.0.0.0:7800`, and `$env:LOCALAPPDATA\Zephyr-HiFi-Kit\data` for persistent data. Set `HIFIHUB_DATA_DIR` to the original data directory before starting a migrated installation. Server self-update, automatic update application and terminal version convergence default to disabled in this launcher. For direct audio, choose “Server local audio” under Settings → Audio Devices; see [INSTALL.md](INSTALL.md) section 2.6.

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

The Windows distribution set contains management terminal packages. For actual Linux-terminal playback, replace `dist/` with the matching 0.91 audio distribution set: update the installer, audio deb and `SHA256SUMS` together. Do this before enabling fleet convergence; otherwise management packages can replace audio-capable terminals. Keep unrelated architecture files and checksums consistent.

Windows upgrades are manual: stop playback and the server process, back up the complete data directory and configuration, replace the program and distribution files, then restart using the same data path. The package does not promise in-place self-update. Local source paths refer to the server, not the browser's computer; Windows SMB access uses the server account's network session and share permissions.

### Linux server

Install on a trusted network. The Linux template defaults to `0.0.0.0:8080`, so restrict access before startup.

```sh
sudo apt-get update
sudo apt-get install -y gnupg
tar -xzf Zephyr-HiFi-Kit-server-0.91.tar.gz
cd Zephyr-HiFi-Kit-server-0.91/server
sudo ./install.sh
curl -fsS http://127.0.0.1:8080/api/v1/health
```

For native FLAC decoding, use the audio server bundle for the host architecture and install its matching libFLAC runtime. Configuration remains in `/etc/hifihub/server.env`; state remains in `/var/lib/hifihub-server`. A headless server can be administered through an SSH local port forward and a localhost browser URL; see [INSTALL.md](INSTALL.md).

### Welcome and three-step setup

1. **Administrator and security:** create the administrator through localhost on the server. Supply a 1–40-character display name and a password of at least 12 characters. The name personalizes greetings; it is not another login account. Existing administrators sign in automatically on localhost and still enter their password for remote use.
2. **Add music sources:** under Settings → Music folders, add a local directory or NAS share, enable/mount it, test access and scan. This step may be deferred.
3. **Connect playback terminals:** issue a one-time token in the terminal center, install on the target device manually, confirm it is online, authorize it and select its audio output.

You can skip the welcome screen and resume from Settings → Administrator and preferences. Skipping only hides the guide; it does not mark configuration complete. Finishing the guide returns to the home page without starting playback. Legacy instances with an administrator are not forced to reset their password or repeat onboarding.

**Initial setup is stricter than login:** current code permits initialization only through a local localhost connection. Existing administrators receive a trusted session automatically on localhost. Administrator login is accepted in a secure context — TLS as seen by the server, or a strict loopback connection — and, with `HIFIHUB_ADMIN_ALLOW_HTTP=true` (the shipped default), also over plain HTTP from a private/LAN source address; public or non-private sources still need HTTPS or a connection on the server itself, and `HIFIHUB_ADMIN_ALLOW_HTTP=false` closes cleartext administration again. The server does not trust `Forwarded`/`X-Forwarded-*`, so merely terminating TLS at a proxy and adding `X-Forwarded-Proto` does not make administrator authentication work. Keep an eye on what the network can observe: on a shared network a cleartext login carries the password and session cookie in the open. Do not spoof headers or weaken authorization to work around this restriction.

### Enroll a terminal

Sign in as administrator and open Audio Devices → Add terminal to obtain the token and installation command. Use a server LAN address reachable from the terminal, not localhost. The Linux installer chooses the architecture automatically. On Android, install the APK and enter the server URL, 6–8 digit numeric code and optional alias. Enrollment, online status and authorization are separate states; the built-in three seats still require explicit per-terminal authorization.

Audio Devices shows each terminal's current version, the server target version and its build flavor (audio or management), with single and batch Agent upgrades. Upgrades verify SHA256, wait for playing terminals to become idle, and select the package matching the build flavor so an audio terminal is never replaced by a management build; see INSTALL.md 6.3 for importing audio packages.

## Upgrades and security

- **Upgrade from 0.4.3 to 0.91 manually once.** The old updater hard-codes the former asset names; the new release cannot repair asset selection in the old running process.
- Windows uses manual process replacement with data preservation. Containers are upgraded by replacing the image while retaining the data volume.
- Linux self-update and terminal convergence depend on enabled settings, suitable assets, verification, runtime permissions and playback gates; unattended upgrades are not guaranteed in every deployment.
- Keep `HIFIHUB_SIGNATURE_MODE=enforce` in production. Install GPG and import trusted public keys when signature verification is needed. Keep signing private keys offline or on a controlled signing host; release packages must not contain private keys, passwords or private music libraries. Locally supplied packages need no signature of their own: when a detached signature is missing the server signs the artifact with its own key and verifies it before storing it, and `HIFIHUB_SIGNING_KEY` pins the signing key.
- The built-in administrator is not a universal access barrier for all APIs. Restrict network access; do not expose HTTP, ZAT or terminal-local consoles directly to the public Internet.

## Development

`cmd/hifihub-server/` is the server entry point; `internal/` contains APIs, library services, decoders and the embedded console; `agent/` is a separate Go module; `zat/` holds the shared transport; `packaging/` and `scripts/` contain deployment/build tooling. `prototype/` is not evidence of implemented runtime functionality.

Use a Go toolchain satisfying `go.mod` (currently `go 1.27.4`). From the repository root:

```sh
VERSION=0.91 sh scripts/build-release.sh
go test ./...
go -C agent test ./...
node --test internal/web/*.test.cjs
```

Linux audio builds additionally require CGO and libFLAC/ALSA development libraries. Android builds require the SDK/NDK and Gradle. See [INSTALL.md](INSTALL.md) for details. These are reproduction commands, not a claim that they were executed during this documentation update.

[Website](https://www.zephyr.hk) · services@zephyr.hk · GNU AGPL-3.0 [LICENSE](LICENSE)
