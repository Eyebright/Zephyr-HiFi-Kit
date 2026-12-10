# Zephyr HiFi Kit

**和风HiFi音乐播放套件 · Version 0.96 · Release tag `v0.96`**

[Language selection](README.md) · [繁體中文](README.zh-Hant.md) · [简体中文](README.cn.md) · [Installation guide](INSTALL.md) · [Changelog](CHANGELOG.md)

Zephyr HiFi Kit connects music files, a searchable library and local or network playback devices. The server reads local directories or NAS shares, provides an embedded web console, manages playback queues, plays through the server host's own default output on Windows and Linux, and streams audio through ZAT (Zephyr Audio Transport). It also provides terminal enrollment, software delivery, licensing and maintenance.

Servers target Linux amd64/arm64 and Windows amd64. Linux audio terminals use ALSA; Android terminals use AAudio. **Both the Linux and Windows server can play through the system default output directly and can also stream to remote terminals; the Windows side is not an automatically registered system service.**

## What is new in 0.96

- Home page and console performance: the overview no longer pulls the whole `/tracks` dump. Two read-only endpoints serve it instead — `/api/v1/library/new-albums` pages a precomputed newest-first album list, and `/api/v1/library/stats` reads the statistic rows `rebuildTrackKeys` already writes (per-source counts land in `source_tracks:<id>`, so the mount cards need no browse walk at all); the settings page loads its sections in chunks behind one shared `/nodes` read. Those reads are pure and repeated, so they share a response cache keyed by request URI plus library generation (30s TTL, 4 MiB FIFO, weak ETag for 304s), and every path that changes catalog data advances the generation: index rebuild, favorites, cover-fill commits and the library-swap maintenance operations. One gzip layer sits in front of every console transport, with SSE, range reads and `/dl/` artifacts passing through. Measured on the production instance over the real 21k-track library: stats 1.6s cold and 8ms warm, new-albums steady at about 0.37s.
- DTS-in-WAV discs actually play. A DTS CD rips as a plain WAV whose header promises 44.1kHz/16-bit stereo PCM while the data chunk carries a surround bitstream; the server used to hand that to the DAC as PCM, which came out as hiss with nothing in the log. Detection rebuilds the stream from its 14-bit packing (on a real disc the sync word `0x7FFE8001` sits at bit offset 2 and recurs every 28,672 bits — exactly one 1024-sample DTS frame at 44.1kHz), demands one constant sync distance across a megabyte and frame headers that agree with the first frame, then lets the decoder that has to play the file settle the remaining candidates: ffmpeg answers `Audio: dts` for the disc and `pcm_s16le` for the rip, which measured clean across the whole library. A local confirmation is bounded to 3 seconds and fails open, because a surround disc mislabelled as PCM plays as noise while the opposite mistake only costs a transcode.
- The playback chain: ffmpeg decodes dca, downmixes with `-ac 2`, takes both the rate and the sample format from device capability (`s24le` by default; a terminal that only accepts 16-bit gets the same chain re-aimed at `s16le` rather than the generic converter that believes the disc's header), with the limiter named inside the filter graph. Both the order and the sample format are load bearing — a limiter ahead of the layout conversion only sees seven channels that are each below full scale and ignores their sum, and a layout-only `aformat` lets negotiation pick float, where ffmpeg 6.1's matrix carries +3dB of coherent gain. Measured on the same window: the float chain arrives with hundreds of pegged samples about 9dB hotter than the integer one, while the integer limiter is provably transparent (-24.84dBFS rms with it, -24.85 without) and still catches a hot sum (+6dB stress: 0 pegged samples against 10,739 without it).
- CUE segments now survive the conversion. `openConvertedWindow` seeks the input one frame behind the target, trims that margin with `atrim` in the source clock and cuts the tail by `end_sample` rather than a rounded `-t`; the track table persists `cue_start`/`cue_end` with the matching frame arithmetic. The library row can only say PCM because the header lies, so the badge reads the probe's confirmed layout instead and shows DTS with a one-line explanation, and a server without ffmpeg reports the new `dts_ffmpeg_missing` code (three-language strings added) rather than a generic decode failure.
- A first-time USB volume waits for an operator. It is filed as a pending discovery with a bell alert instead of being registered and scanned automatically; confirming it once turns it into a saved removable source and every later replug follows it silently. Ignore/re-inject, disappearance cleanup for unconfirmed rows and the fixed-disk boot guard are covered on both watchers, and the settings page gains a discovered-USB card. The cover-fill deadlock goes with it: `mountRoots` now drains its rows before `localDirectory` takes `sourceMu`, which circularized against `Mount` under the single-connection SQLite pool.
- The udev mount chain ships in the server release: `99-music-usb.rules`, `music-usb-mount@.service`, the tmpfiles.d entry and the `music-usb-mount` helper (amd64 and arm64) are in the bundle with symmetric install and uninstall, and CI asserts the contents. The helper runs as root, mounts read-only under `/run/music-usb` by UUID, refuses fixed disks loudly, and fires once because the rule only sets `SYSTEMD_WANTS` while removal rides the `BindsTo` dev-%i and `ExecStop`. Runtime directory ownership moved from `RuntimeDirectory=` — whose recursive chown hits a live read-only mount and crash-loops on EROFS — to a tmpfiles.d entry, with `/run/music-usb` listed in `ReadWritePaths` under `ProtectSystem=strict`.
- OAuth callbacks work from another device: the listener binds `:port` (falling back to `0.0.0.0`) and the redirect is `http://zephyr.local:18931/callback`, so authorization no longer has to happen on the server machine itself.
- Front-end cache: `CACHE_VERSION` in `sw.js` moves to v46.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, MCP plugin and website downloads all use 0.96.
- Upgrading: from 0.95 this is a binary swap — the schema, the library index and the grant files need no migration. DTS surround discs and the transcode path depend on ffmpeg (see [INSTALL.md](INSTALL.md)); on Linux, re-run the installer to lay down the udev rule, helper, unit and tmpfiles entry, and a volume still needs one confirmation before it enters the library. See the upgrade notes in [CHANGELOG.md](CHANGELOG.md).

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

This describes source-code capabilities, not acceptance testing on every platform. Release 0.96 follows the CI verification pipeline (including a Windows host job and audio-build tests) and is continuously exercised on the local production server; there is still no claim that every format, DAC, NAS or synchronized multi-room configuration has been verified.

### Choosing an audio build

- **Management server:** the pure-Go build decodes FLAC (16/24/32-bit) and supported integer PCM WAV; the Linux CGO audio build uses libFLAC. MQA / MQA-CD is detected and passed through bit-perfectly to the DAC (no resampling, software volume locked); unfolding stays in the DAC. DSD defaults to PCM conversion; bit-perfect DoP requires explicit per-device selection, with an ffmpeg PCM fallback when DoP is rejected; native DSD transport is still planned.
- **Local server audio:** the outputs enumerated on the server machine are offered and playback uses the one you pick, without consuming a terminal seat — WinMM on Windows, S16LE PCM piped into `aplay`, `pw-play` or `paplay` on Linux. Both support S16LE, the existing sample-rate list and up to two channels; ffmpeg converts other PCM/DSD input. MQA/DoP bit-perfect passthrough is not supported. Linux needs one of those three commands and an account in the `audio` group.
- **AirPlay output:** Linux servers only, because the upstream `cliairplay` publishes Linux binaries. Decoded S16LE PCM at 44.1 kHz/stereo is piped into the sidecar, which owns the RAOP and AirPlay 2 session; DSD and higher rates are converted to PCM first, and the release bundle carries the pinned binary. Nothing connects back to the server, so no firewall port opens — what matters is that the server can reach the speaker's subnet and that mDNS gets through. One speaker plays per session, with multi-room left for a later release.
- **Management Linux terminal:** no ALSA playback backend. It supports management and delivery, not audible ZAT playback. Install an audio terminal build to play music.
- **Audio Linux terminal:** CGO + ALSA. Preserving the original sample rate and bit depth depends on the DAC, device selection, volume and other settings; “bit-perfect” output is not an unconditional guarantee.
- **Linux terminal support matrix:** Ubuntu 22.04/24.04, Debian 12 and Raspberry Pi OS Bookworm are the initially supported releases; derivatives whose `ID_LIKE` points at Debian/Ubuntu (such as Armbian) install after a warning. Management and audio packages cover amd64, arm64 and armhf; Raspberry Pi OS does not support amd64. Terminals with a sound card prefer the audio package. The installer and terminal console both report compatibility checks.
- **Android:** AAudio requests exclusive mode first and may fall back to shared mode. Results depend on the device and system audio path.
- `ffmpeg` is an install-time dependency: the Linux installer installs it when missing (and the container image ships it), while the Windows start script detects its absence and prints a `winget install Gyan.FFmpeg` command — the ZIP still bundles no external tools. Set `HIFIHUB_FFMPEG` to point at a self-supplied binary. `ffprobe` and GPG remain optional per-feature installs; see [INSTALL.md](INSTALL.md) for their uses and current decoding limits — installing tools does not automatically enable every playback format.

## Get 0.96

Choose `v0.96` in the [existing repository's Releases](https://github.com/Eyebright/Zephyr-HiFi-Kit/releases) and verify the published checksums. The naming table below does not assert that assets have already been uploaded.

| Purpose | Release asset |
|---|---|
| Multi-architecture Linux management server | `Zephyr-HiFi-Kit-server-0.96.tar.gz` |
| Linux audio server | `Zephyr-HiFi-Kit-server-0.96-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-server-0.96-audio-arm64.tar.gz` |
| Windows amd64 server | `Zephyr-HiFi-Kit-server-0.96-windows-amd64.zip` |
| Windows amd64 server installer (optional, per-user) | `Zephyr-HiFi-Kit-server-0.96-windows-amd64-setup.exe` |
| Linux management terminal debs | `Zephyr-HiFi-Kit-terminal-0.96-linux-amd64.deb` / `Zephyr-HiFi-Kit-terminal-0.96-linux-arm64.deb` / `Zephyr-HiFi-Kit-terminal-0.96-linux-armhf.deb` |
| Linux management terminal collection | `Zephyr-HiFi-Kit-terminal-0.96-linux.tar.gz` |
| Linux audio terminal bundle | `Zephyr-HiFi-Kit-terminal-0.96-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-terminal-0.96-audio-arm64.tar.gz` / `Zephyr-HiFi-Kit-terminal-0.96-audio-armhf.tar.gz` |
| Android terminal | `Zephyr-HiFi-Kit-terminal-0.96.apk` |
| Agent plugin (MCP) | `Zephyr-HiFi-Kit-mcp-plugin-0.96-windows-amd64.zip` / `-linux-amd64.zip` / `-linux-arm64.zip` |
| Container image | `ghcr.io/eyebright/zephyr-hifi-kit-server:0.96` |

The public product name is Zephyr HiFi Kit. **Internal `hifihub` service names, paths, environment variables and APIs remain compatible.** Terminal debs still declare `Package: hifihub-agent`; `/dl/` uses `hifihub-agent_0.96_<arch>.deb` for management and `hifihub-agent_0.96_<arch>_audio.deb` for audio. Do not rename existing configuration just to match the new branding.

The agent plugin ships with the matching server release: unpack `Zephyr-HiFi-Kit-mcp-plugin-0.96-<platform>.zip` and place the `hifihub-player` folder inside it into your agent's plugin directory. The packaged `.mcp.json` already points at `bin/hifihub-mcp` for that platform. It connects to `http://127.0.0.1:8080` by default and picks up a local admin session; remote deployments must set `HIFIHUB_BASE_URL` and `HIFIHUB_SESSION_COOKIE`. See the [plugin guide](plugins/hifihub-player/README.md).

## Quick start

### Windows server

Extract the ZIP and enter its same-named directory in PowerShell:

```powershell
Expand-Archive -LiteralPath .\Zephyr-HiFi-Kit-server-0.96-windows-amd64.zip -DestinationPath .
Set-Location .\Zephyr-HiFi-Kit-server-0.96-windows-amd64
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

The same release also carries `Zephyr-HiFi-Kit-server-0.96-windows-amd64-setup.exe`. It installs exactly the directory above, per user, under `%LOCALAPPDATA%\Zephyr-HiFi-Kit\server`, with Start Menu entries and an optional start-at-sign-in task; it registers no Windows Service, changes no firewall rule or execution policy, and its uninstaller removes program files while leaving the data directory alone. See [INSTALL.md](INSTALL.md) section 2.10.

The Windows distribution set contains management terminal packages. For actual Linux-terminal playback, replace `dist/` with the matching 0.96 audio distribution set: update the installer, audio deb and `SHA256SUMS` together. Do this before enabling fleet convergence; otherwise management packages can replace audio-capable terminals. Keep unrelated architecture files and checksums consistent.

Windows upgrades are manual: stop playback and the server process, back up the complete data directory and configuration, replace the program and distribution files, then restart using the same data path. The package does not promise in-place self-update. Local source paths refer to the server, not the browser's computer; Windows SMB access uses the server account's network session and share permissions.

### Linux server

Install on a trusted network. The Linux template defaults to `0.0.0.0:8080`, so restrict access before startup.

```sh
sudo apt-get update
sudo apt-get install -y gnupg
tar -xzf Zephyr-HiFi-Kit-server-0.96.tar.gz
cd Zephyr-HiFi-Kit-server-0.96/server
sudo ./install.sh
curl -fsS http://127.0.0.1:8080/api/v1/health
```

For native FLAC decoding, use the audio server bundle for the host architecture and install its matching libFLAC runtime. Configuration remains in `/etc/hifihub/server.env`; state remains in `/var/lib/hifihub-server`. A headless server can be administered through an SSH local port forward and a localhost browser URL; see [INSTALL.md](INSTALL.md).

### Welcome and three-step setup

1. **Administrator and security:** create the administrator through localhost on the server. Supply a 1–40-character display name and a password of at least 12 characters. The name personalizes greetings; it is not another login account. Existing administrators sign in automatically on localhost and still enter their password for remote use.
2. **Add music sources:** under Settings → Music folders, add a local directory or NAS share, enable/mount it, test access and scan. This step may be deferred.
3. **Connect playback terminals:** issue a one-time token in the terminal center, install on the target device manually, confirm it is online, authorize it and select its audio output.

You can skip the welcome screen and resume from Settings → Administrator and preferences. Skipping only hides the guide; it does not mark configuration complete. Finishing the guide returns to the home page without starting playback. Legacy instances with an administrator are not forced to reset their password or repeat onboarding.

**Initial setup is stricter than login:** current code permits initialization only through a local localhost connection. Administrator login is accepted in a secure context — TLS as seen by the server, or a strict loopback connection — and, with `HIFIHUB_ADMIN_ALLOW_HTTP=true` (the shipped default), also over plain HTTP from a private/LAN source address; public or non-private sources still need HTTPS or a connection on the server itself, and `HIFIHUB_ADMIN_ALLOW_HTTP=false` closes cleartext administration again. Cleartext management, playback pairing and forced redirection are runtime switches: the console moves them in the remote-controller list's "How the server is reached" panel, the change is stored and takes effect on the next request, and the environment only seeds the first boot (see INSTALL.md 3.3). The local network needs no password at all: while `HIFIHUB_LAN_ADMIN=true` (the shipped default), a request whose real source is the server itself or a private address acts as the administrator, and setting it to `false` asks every device for the password once more (a browser on the server keeps getting its session automatically, as before). The decision uses the address the connection arrived from. `X-Forwarded-For` is read only when that address is itself the server or a machine inside the network, so a client out on the internet gains nothing by claiming a LAN address — a forwarded header can only move a request out of the grant, never into it. `Forwarded`/`X-Forwarded-Proto` are never trusted, so terminating TLS at a proxy does not make administrator authentication pass on its own. Same-origin, CSRF, JSON and cross-site checks apply to a local source exactly as they do anywhere else. Keep an eye on what the network can observe: on a shared network a cleartext login carries the password and session cookie in the open, and any device on that network is an administrator while the grant is on. Do not spoof headers or weaken authorization to work around this restriction.

### Enroll a terminal

Sign in as administrator and open Audio Devices → Add terminal to obtain the token and installation command. Use a server LAN address reachable from the terminal, not localhost. The Linux installer chooses the architecture automatically. On Android, install the APK and enter the server URL, 6–8 digit numeric code and optional alias. Enrollment, online status and authorization are separate states; the built-in three seats still require explicit per-terminal authorization.

Audio Devices shows each terminal's current version, the server target version and its build flavor (audio or management), with single and batch Agent upgrades. Upgrades verify SHA256, wait for playing terminals to become idle, and select the package matching the build flavor so an audio terminal is never replaced by a management build; see INSTALL.md 6.3 for importing audio packages.

## Upgrades and security

- **Upgrade from 0.4.3 to 0.96 manually once.** The old updater hard-codes the former asset names; the new release cannot repair asset selection in the old running process.
- Windows uses manual process replacement with data preservation. Containers are upgraded by replacing the image while retaining the data volume.
- Linux self-update and terminal convergence depend on enabled settings, suitable assets, verification, runtime permissions and playback gates; unattended upgrades are not guaranteed in every deployment.
- Keep `HIFIHUB_SIGNATURE_MODE=enforce` in production. Install GPG and import trusted public keys when signature verification is needed. Keep signing private keys offline or on a controlled signing host; release packages must not contain private keys, passwords or private music libraries. Locally supplied packages need no signature of their own: when a detached signature is missing the server signs the artifact with its own key and verifies it before storing it, and `HIFIHUB_SIGNING_KEY` pins the signing key.
- The built-in administrator is not a universal access barrier for all APIs. Restrict network access; do not expose HTTP, ZAT or terminal-local consoles directly to the public Internet.

## Development

`cmd/hifihub-server/` is the server entry point; `internal/` contains APIs, library services, decoders and the embedded console; `agent/` is a separate Go module; `zat/` holds the shared transport; `packaging/` and `scripts/` contain deployment/build tooling. `prototype/` is not evidence of implemented runtime functionality.

Use a Go toolchain satisfying `go.mod` (currently `go 1.27.4`). From the repository root:

```sh
VERSION=0.96 sh scripts/build-release.sh
go test ./...
go -C agent test ./...
node --test internal/web/*.test.cjs
```

Linux audio builds additionally require CGO and libFLAC/ALSA development libraries. Android builds require the SDK/NDK and Gradle. See [INSTALL.md](INSTALL.md) for details. These are reproduction commands, not a claim that they were executed during this documentation update.

[Website](https://zephyr.hk) · services@zephyr.hk · GNU AGPL-3.0 [LICENSE](LICENSE) · [NOTICE](NOTICE) · [Third-party notices](THIRD_PARTY_NOTICES.md)
