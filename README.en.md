# Zephyr HiFi Kit

**和风HiFi音乐播放套件 · Version 0.92 · Release tag `v0.92`**

[Language selection](README.md) · [繁體中文](README.zh-Hant.md) · [简体中文](README.cn.md) · [Installation guide](INSTALL.md) · [Changelog](CHANGELOG.md)

Zephyr HiFi Kit connects music files, a searchable library and local or network playback devices. The server reads local directories or NAS shares, provides an embedded web console, manages playback queues, plays through the Windows host's default output and streams audio through ZAT (Zephyr Audio Transport). It also provides terminal enrollment, software delivery, licensing and maintenance.

Servers target Linux amd64/arm64 and Windows amd64. Linux audio terminals use ALSA; Android terminals use AAudio. **The Windows server can play through the system default output directly and can also stream to remote terminals; it is not an automatically registered Windows system service.**

## What is new in 0.92

- Automatic incremental scan: the server re-walks every mounted music source on that source's own interval (30 minutes by default), so a copied-in album indexes itself without a manual trigger. It shares the single scan slot with manual scans; a due pass that finds the slot busy logs a skip instead of queueing, and the timer restarts only after a pass finishes.
- Files mid-copy no longer fail the whole round: a file that cannot be read right now is deferred and keeps its old rows for the next pass. A round that defers every file writes nothing and reports an error, and a failed round clears its own resume cursor.
- Tunable per source in the settings page: every music source carries an 自动扫描 switch and an interval in minutes (1–43200) on its own card under 音乐文件夹, administrator-only. A new source starts enabled on the 30-minute default, a switched-off source no longer asks for an interval, and manual 更新扫描 keeps working either way. A save re-times that source without a restart, and turning off the source being walked aborts the round. There is no global switch on the page any more; `HIFIHUB_AUTO_SCAN` / `HIFIHUB_AUTO_SCAN_INTERVAL` only supply the default interval and a process-level kill switch.
- The catalog can retire a bad build: deleting a version removes the stored package and its signature; when a published BOM or a terminal install record still references it the server answers 409 and names them, so the reference is detached first. A read-only visitor sees no write control in the catalog or the BOM table.
- Console tidy-up: third-party APT sources move from a card of their own to a button beside 添加组件, and the create form can register the distro-APT version (package name plus the codenames of the configured sources, falling back to the Debian codenames) in the same submit.
- Boot-window fix: the interrupted-scan resume claims the scan slot first, so a scheduled pass in that window logs a skip instead of queueing a second walk; the first scheduled pass honours its 2-minute start delay, and the resume is not followed by an immediate re-walk of the same source.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, MCP plugin and website downloads all use 0.92.
- Upgrading: moving from 0.91 is a binary swap — the database, administrator settings, library index and play grants need no migration; scan settings are stored on each source row (`auto_scan` and `scan_interval_min` in `mounts`), and the first start converts the legacy "follow the global card" values once using the global setting that was in force. On a LAN, prefer `http://<host>:8080`; 8443 uses the self-signed leaf whose SAN set does not contain a `.local` name, so a browser warns once. See the upgrade notes in [CHANGELOG.md](CHANGELOG.md).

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

This describes source-code capabilities, not acceptance testing on every platform. Release 0.92 follows the CI verification pipeline (including a Windows host job and audio-build tests) and is continuously exercised on the local production server; there is still no claim that every format, DAC, NAS or synchronized multi-room configuration has been verified.

### Choosing an audio build

- **Management server:** the pure-Go build decodes FLAC (16/24/32-bit) and supported integer PCM WAV; the Linux CGO audio build uses libFLAC. MQA / MQA-CD is detected and passed through bit-perfectly to the DAC (no resampling, software volume locked); unfolding stays in the DAC. DSD defaults to PCM conversion; bit-perfect DoP requires explicit per-device selection, with an ffmpeg PCM fallback when DoP is rejected; native DSD transport is still planned.
- **Local Windows server audio:** `local::default` uses WinMM and the system default output without consuming a terminal seat. It supports S16LE, the existing sample-rate list and up to two channels; ffmpeg converts other PCM/DSD input. MQA/DoP bit-perfect passthrough is not supported.
- **Management Linux terminal:** no ALSA playback backend. It supports management and delivery, not audible ZAT playback. Install an audio terminal build to play music.
- **Audio Linux terminal:** CGO + ALSA. Preserving the original sample rate and bit depth depends on the DAC, device selection, volume and other settings; “bit-perfect” output is not an unconditional guarantee.
- **Linux terminal support matrix:** Ubuntu 22.04/24.04, Debian 12 and Raspberry Pi OS Bookworm are the initially supported releases; derivatives whose `ID_LIKE` points at Debian/Ubuntu (such as Armbian) install after a warning. Management and audio packages cover amd64, arm64 and armhf; Raspberry Pi OS does not support amd64. Terminals with a sound card prefer the audio package. The installer and terminal console both report compatibility checks.
- **Android:** AAudio requests exclusive mode first and may fall back to shared mode. Results depend on the device and system audio path.
- `ffmpeg`, `ffprobe` and GPG are optional external installations, not bundled with the Windows ZIP. See [INSTALL.md](INSTALL.md) for their function-specific uses and current decoding limits; installing tools does not automatically enable every playback format.

## Get 0.92

Choose `v0.92` in the [existing repository's Releases](https://github.com/Eyebright/Zephyr-HiFi-Kit/releases) and verify the published checksums. The naming table below does not assert that assets have already been uploaded.

| Purpose | Release asset |
|---|---|
| Multi-architecture Linux management server | `Zephyr-HiFi-Kit-server-0.92.tar.gz` |
| Linux audio server | `Zephyr-HiFi-Kit-server-0.92-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-server-0.92-audio-arm64.tar.gz` |
| Windows amd64 server | `Zephyr-HiFi-Kit-server-0.92-windows-amd64.zip` |
| Linux management terminal debs | `Zephyr-HiFi-Kit-terminal-0.92-linux-amd64.deb` / `Zephyr-HiFi-Kit-terminal-0.92-linux-arm64.deb` / `Zephyr-HiFi-Kit-terminal-0.92-linux-armhf.deb` |
| Linux management terminal collection | `Zephyr-HiFi-Kit-terminal-0.92-linux.tar.gz` |
| Linux audio terminal bundle | `Zephyr-HiFi-Kit-terminal-0.92-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-terminal-0.92-audio-arm64.tar.gz` / `Zephyr-HiFi-Kit-terminal-0.92-audio-armhf.tar.gz` |
| Android terminal | `Zephyr-HiFi-Kit-terminal-0.92.apk` |
| Agent plugin (MCP) | `Zephyr-HiFi-Kit-mcp-plugin-0.92-windows-amd64.zip` / `-linux-amd64.zip` / `-linux-arm64.zip` |
| Container image | `ghcr.io/eyebright/zephyr-hifi-kit-server:0.92` |

The public product name is Zephyr HiFi Kit. **Internal `hifihub` service names, paths, environment variables and APIs remain compatible.** Terminal debs still declare `Package: hifihub-agent`; `/dl/` uses `hifihub-agent_0.92_<arch>.deb` for management and `hifihub-agent_0.92_<arch>_audio.deb` for audio. Do not rename existing configuration just to match the new branding.

The agent plugin ships with the matching server release: unpack `Zephyr-HiFi-Kit-mcp-plugin-0.92-<platform>.zip` and place the `hifihub-player` folder inside it into your agent's plugin directory. The packaged `.mcp.json` already points at `bin/hifihub-mcp` for that platform. It connects to `http://127.0.0.1:8080` by default and picks up a local admin session; remote deployments must set `HIFIHUB_BASE_URL` and `HIFIHUB_SESSION_COOKIE`. See the [plugin guide](plugins/hifihub-player/README.md).

## Quick start

### Windows server

Extract the ZIP and enter its same-named directory in PowerShell:

```powershell
Expand-Archive -LiteralPath .\Zephyr-HiFi-Kit-server-0.92-windows-amd64.zip -DestinationPath .
Set-Location .\Zephyr-HiFi-Kit-server-0.92-windows-amd64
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

The Windows distribution set contains management terminal packages. For actual Linux-terminal playback, replace `dist/` with the matching 0.92 audio distribution set: update the installer, audio deb and `SHA256SUMS` together. Do this before enabling fleet convergence; otherwise management packages can replace audio-capable terminals. Keep unrelated architecture files and checksums consistent.

Windows upgrades are manual: stop playback and the server process, back up the complete data directory and configuration, replace the program and distribution files, then restart using the same data path. The package does not promise in-place self-update. Local source paths refer to the server, not the browser's computer; Windows SMB access uses the server account's network session and share permissions.

### Linux server

Install on a trusted network. The Linux template defaults to `0.0.0.0:8080`, so restrict access before startup.

```sh
sudo apt-get update
sudo apt-get install -y gnupg
tar -xzf Zephyr-HiFi-Kit-server-0.92.tar.gz
cd Zephyr-HiFi-Kit-server-0.92/server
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

- **Upgrade from 0.4.3 to 0.92 manually once.** The old updater hard-codes the former asset names; the new release cannot repair asset selection in the old running process.
- Windows uses manual process replacement with data preservation. Containers are upgraded by replacing the image while retaining the data volume.
- Linux self-update and terminal convergence depend on enabled settings, suitable assets, verification, runtime permissions and playback gates; unattended upgrades are not guaranteed in every deployment.
- Keep `HIFIHUB_SIGNATURE_MODE=enforce` in production. Install GPG and import trusted public keys when signature verification is needed. Keep signing private keys offline or on a controlled signing host; release packages must not contain private keys, passwords or private music libraries. Locally supplied packages need no signature of their own: when a detached signature is missing the server signs the artifact with its own key and verifies it before storing it, and `HIFIHUB_SIGNING_KEY` pins the signing key.
- The built-in administrator is not a universal access barrier for all APIs. Restrict network access; do not expose HTTP, ZAT or terminal-local consoles directly to the public Internet.

## Development

`cmd/hifihub-server/` is the server entry point; `internal/` contains APIs, library services, decoders and the embedded console; `agent/` is a separate Go module; `zat/` holds the shared transport; `packaging/` and `scripts/` contain deployment/build tooling. `prototype/` is not evidence of implemented runtime functionality.

Use a Go toolchain satisfying `go.mod` (currently `go 1.27.4`). From the repository root:

```sh
VERSION=0.92 sh scripts/build-release.sh
go test ./...
go -C agent test ./...
node --test internal/web/*.test.cjs
```

Linux audio builds additionally require CGO and libFLAC/ALSA development libraries. Android builds require the SDK/NDK and Gradle. See [INSTALL.md](INSTALL.md) for details. These are reproduction commands, not a claim that they were executed during this documentation update.

[Website](https://zephyr.hk) · services@zephyr.hk · GNU AGPL-3.0 [LICENSE](LICENSE)
