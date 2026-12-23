#!/bin/sh
# Zephyr HiFi Kit — pure-Go Linux management + Windows release builder.
# Internal hifihub names are retained for the Linux installer and /dl/ clients.
#   sh scripts/build-release.sh              # default version 1.10
#   VERSION=1.10 sh scripts/build-release.sh
#   AUDIO=1 sh scripts/build-release.sh      # native Linux audio bundles
set -eu

VERSION="${VERSION:-1.10}"
case "$VERSION" in
  [0-9]*) ;;
  *) echo "version must start with a digit" >&2; exit 1 ;;
esac
case "$VERSION" in
  *[!A-Za-z0-9._-]*|*..*) echo "unsafe version: $VERSION" >&2; exit 1 ;;
esac
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"
RELEASE="$ROOT/release"

# Never remove or overwrite a prior (including partially built) release.
require_empty_dir() {
  [ ! -L "$1" ] || { echo "refusing symlink output: $1" >&2; exit 1; }
  if [ -e "$1" ]; then
    [ -d "$1" ] && [ -z "$(find "$1" -mindepth 1 -print -quit)" ] || {
      echo "refusing nonempty output: $1" >&2; exit 1;
    }
  fi
}
require_new_file() {
  [ ! -e "$1" ] && [ ! -L "$1" ] || { echo "refusing existing output: $1" >&2; exit 1; }
}
copy_docs() {
  cp "$ROOT/README.md" "$ROOT/README.cn.md" "$ROOT/README.zh-Hant.md" "$ROOT/README.en.md" "$ROOT/INSTALL.md" "$ROOT/LICENSE" "$ROOT/NOTICE" "$ROOT/THIRD_PARTY_NOTICES.md" "$1/"
}
checksums() {
  ( cd "$1" && find . -type f ! -name SHA256SUMS -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS )
}
server_files() {
  cp "$ROOT/packaging/server/install.sh" "$ROOT/packaging/server/uninstall.sh" \
    "$ROOT/packaging/server/server.env" "$ROOT/packaging/server/hifihub-server.service" \
    "$ROOT/packaging/server/90-hifihub-server-power.rules" \
    "$ROOT/packaging/server/hifihub-apply-update" \
    "$ROOT/packaging/server/hifihub-apply-update.path" \
    "$ROOT/packaging/server/hifihub-apply-update.service" \
    "$ROOT/packaging/server/tmpfiles-hifihub-usb.conf" "$1/"
  chmod +x "$1/install.sh" "$1/uninstall.sh" "$1/hifihub-apply-update"
  # USB volume discovery chain: install.sh needs the udev rule, the template
  # unit and the per-arch mount helper beside it (udev/music-usb-mount-linux-*.
  # binaries are built by the callers, the rule and unit ship verbatim).
  mkdir -p "$1/udev"
  cp "$ROOT/udev/99-music-usb.rules" "$ROOT/udev/music-usb-mount@.service" "$1/udev/"
}
# AirPlay output needs the upstream sidecar, so the Linux bundles carry it. fetch-cliairplay.sh
# verifies every file against packaging/cliairplay/SHA256SUMS and fails the build on a mismatch or a
# missing download: a release is never assembled around a binary nobody checked. The Windows bundle
# gets none — that platform refuses AirPlay and says so in the console.
sidecar_files() {
  sh "$ROOT/scripts/fetch-cliairplay.sh" "$1/cliairplay"
}

# Windows version resources. goversioninfo is a build tool, not a distributed component (the same
# stance as Inno Setup): it compiles the brand icon and the release version into a .syso the Go
# linker picks up automatically, so Explorer shows ProductName/FileVersion/CompanyName and the
# brand icon instead of Go's blank defaults. The version comes from the release's VERSION, so the
# resource can never disagree with the binary it is embedded in. The .syso is named for
# windows/amd64 so a cross build of another platform cannot pick it up, and each one is removed
# again right after its own exe is linked, because a left-behind resource would silently ride
# along with the next build of the same package. -skip-versioninfo is the tool's flags-only
# mode: without it the CLI insists on reading a versioninfo.json that this tree does not keep,
# and every field below is supplied on the command line instead.
GOVERSIONINFO=github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.4.0
embed_windows_version_info() {
  # embed_windows_version_info <package dir> <file description>
  major=${VERSION%%.*}; minor=${VERSION#*.}; minor=${minor%%.*}
  # goversioninfo parses its numeric flags with strconv base 0, so a zero-padded release part
  # such as "08" reads as an invalid octal literal and the flag rejects it; 1.07 slipped
  # through only because "07" happens to be a legal octal for 7. Strip the padding for the
  # numeric -ver-* flags and leave the dotted FileVersion string in the written form of
  # the release, so Explorer keeps showing 1.10.0.0 the way it showed 1.08.0.0.
  ver_major=$(printf %s "$major" | sed "s/^0*//"); ver_major=${ver_major:-0}
  ver_minor=$(printf %s "$minor" | sed "s/^0*//"); ver_minor=${ver_minor:-0}
  ( cd "$ROOT" && go run "$GOVERSIONINFO" -64 -skip-versioninfo \
      -icon packaging/brand/app.ico \
      -product-name "Zephyr HiFi Kit" \
      -company "Zephyr HiFi Kit contributors" \
      -copyright "Copyright (c) 2026 Zephyr HiFi Kit contributors" \
      -description "$2" \
      -ver-major "$ver_major" -ver-minor "$ver_minor" -ver-patch 0 -ver-build 0 \
      -file-version "$major.$minor.0.0" -product-version "$VERSION" \
      -o "$1/resource_windows_amd64.syso" )
}

if [ -x "$HOME/sdk/go/bin/go" ]; then
  export GOROOT="$HOME/sdk/go"
  export PATH="$GOROOT/bin:$PATH"
fi
export CGO_ENABLED=0 GO111MODULE=on GOFLAGS=-mod=mod
command -v go >/dev/null 2>&1 || { echo "go toolchain not found on PATH" >&2; exit 1; }
echo "== toolchain =="; go version

# build-audio.sh also emits the separate terminal audio tarball. No audio deb
# is published under the management deb's external name.
if [ "${AUDIO:-0}" = "1" ]; then
  case "$(uname -s)" in
    Linux) ;;
    *) echo "AUDIO=1 requires Linux (CGO + libFLAC + ALSA)." >&2; exit 1 ;;
  esac
  case "$(uname -m)" in
    x86_64|amd64) NATIVE=amd64 ;;
    aarch64|arm64) NATIVE=arm64 ;;
    *) echo "AUDIO=1 server bundles target amd64/arm64; use build-audio-cross.sh for armhf terminals." >&2; exit 1 ;;
  esac
  NAME="Zephyr-HiFi-Kit-server-$VERSION-audio-$NATIVE"
  OUT="$RELEASE/$NAME"
  TARBALL="$RELEASE/$NAME.tar.gz"
  require_empty_dir "$OUT"
  require_new_file "$TARBALL"
  VERSION="$VERSION" TEST="${TEST:-0}" sh "$ROOT/scripts/build-audio.sh"
  mkdir -p "$OUT/server/dist"
  cp "$ROOT/bin/audio/$VERSION/hifihub-server" "$OUT/server/hifihub-server-linux-$NATIVE"
  server_files "$OUT/server"
  # USB mount helper: pure Go, no CGO, same cross build as everything else.
  go build -trimpath -ldflags "-s -w" \
    -o "$OUT/server/udev/music-usb-mount-linux-$NATIVE" ./cmd/music-usb-mount
  sidecar_files "$OUT/server"
  cp -R "$RELEASE/Zephyr-HiFi-Kit-terminal-$VERSION-audio-$NATIVE/agent" "$OUT/agent"
  cp "$OUT/agent/hifihub-agent_${VERSION}_${NATIVE}.deb" \
    "$OUT/agent/hifihub-agent_${VERSION}_linux_${NATIVE}_audio.tar.gz" \
    "$OUT/agent/agent-install.sh" "$OUT/agent/SHA256SUMS" "$OUT/server/dist/"
  copy_docs "$OUT"
  checksums "$OUT"
  ( cd "$RELEASE" && tar -czf "$TARBALL" "$NAME" )
  echo "== done: $TARBALL =="
  exit 0
fi

NAME="Zephyr-HiFi-Kit-server-$VERSION"
TERMINAL_NAME="Zephyr-HiFi-Kit-terminal-$VERSION-linux"
WINDOWS_NAME="Zephyr-HiFi-Kit-server-$VERSION-windows-amd64"
OUT="$RELEASE/$NAME"
TERMINAL="$RELEASE/$TERMINAL_NAME"
WINDOWS="$RELEASE/$WINDOWS_NAME"
TARBALL="$RELEASE/$NAME.tar.gz"
TERMINAL_TAR="$RELEASE/$TERMINAL_NAME.tar.gz"
WINDOWS_ZIP="$RELEASE/$WINDOWS_NAME.zip"
for dir in "$OUT" "$TERMINAL" "$WINDOWS"; do require_empty_dir "$dir"; done
for file in "$TARBALL" "$TERMINAL_TAR" "$WINDOWS_ZIP"; do require_new_file "$file"; done
for arch in amd64 arm64 armhf; do
  require_new_file "$RELEASE/$TERMINAL_NAME-$arch.deb"
done
case "$(uname -s)" in
  MINGW*|MSYS*|CYGWIN*)
    command -v powershell.exe >/dev/null 2>&1
    command -v cygpath >/dev/null 2>&1
    ZIP_TOOL=powershell ;;
  *) command -v zip >/dev/null 2>&1 || { echo "install zip to build the Windows archive" >&2; exit 1; }
     ZIP_TOOL=zip ;;
esac
mkdir -p "$OUT/server/dist" "$OUT/server/udev" "$OUT/agent" "$TERMINAL" "$WINDOWS"

# Embedded console; only the public verifier is part of these binaries.
echo "== building servers =="
LDFLAGS="-s -w -X hifihub/server/internal/metrics.Version=$VERSION"
for arch in amd64 arm64; do
  GOOS=linux GOARCH="$arch" go build -trimpath -ldflags "$LDFLAGS" \
    -o "$OUT/server/hifihub-server-linux-$arch" ./cmd/hifihub-server
  # The USB mount helper is pure Go (no CGO): udev runs it as root before the
  # server is necessarily up, so it must be a static single file like the rest.
  GOOS=linux GOARCH="$arch" go build -trimpath -ldflags "-s -w" \
    -o "$OUT/server/udev/music-usb-mount-linux-$arch" ./cmd/music-usb-mount
done
embed_windows_version_info cmd/hifihub-server "Zephyr HiFi Kit music server"
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS" \
  -o "$WINDOWS/Zephyr-HiFi-Kit-server.exe" ./cmd/hifihub-server
rm "$ROOT/cmd/hifihub-server/resource_windows_amd64.syso"

# The remote client rides in the Windows bundle under remote/: one CLI exe for scripts and cron,
# one GUI exe for double-click, and the WebView2 loader the GUI resolves beside itself
# (packaging/webview2/ records the provenance and the pinned hash). The GUI build is a
# windowsgui-subsystem binary so double-click opens the window, not a console, and stamps
# defaultMode=gui so the window is the entry point rather than a verb; both exes carry the same
# brand icon and version resource.
echo "== building windows remote =="
mkdir -p "$WINDOWS/remote"
REMOTE_LDFLAGS="-s -w -X main.version=$VERSION"
embed_windows_version_info cmd/zephyr-remote "Zephyr HiFi Kit remote (command line)"
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$REMOTE_LDFLAGS" \
  -o "$WINDOWS/remote/zephyr-remote-cli.exe" ./cmd/zephyr-remote
rm "$ROOT/cmd/zephyr-remote/resource_windows_amd64.syso"
embed_windows_version_info cmd/zephyr-remote "Zephyr HiFi Kit remote"
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-H windowsgui $REMOTE_LDFLAGS -X main.defaultMode=gui" \
  -o "$WINDOWS/remote/zephyr-remote.exe" ./cmd/zephyr-remote
rm "$ROOT/cmd/zephyr-remote/resource_windows_amd64.syso"
cp "$ROOT/packaging/webview2/WebView2Loader.dll" "$WINDOWS/remote/"
server_files "$OUT/server"
sidecar_files "$OUT/server"
cp "$ROOT/packaging/server/start.ps1" "$WINDOWS/start.ps1"

# Stage intermediate binaries in the guarded version directory, not a shared
# agent/bin output. debpack runs on the host, never with a cross GOOS/GOARCH.
echo "== building agents =="
build_agent() {
  arch="$1"; goarch="$2"; goarm="$3"
  bin="$OUT/agent/hifihub-agent-linux-$arch"
  ( cd "$ROOT/agent" && GOOS=linux GOARCH="$goarch" GOARM="$goarm" \
      go build -trimpath -ldflags "-s -w -X hifihub/agent/internal/config.BuildVersion=$VERSION" -o "$bin" ./cmd/hifihub-agent )
  ( cd "$ROOT/agent" && go run ./cmd/debpack \
      -bin "$bin" -arch "$arch" -version "$VERSION" \
      -pkgdir packaging -out "$OUT/agent/hifihub-agent_${VERSION}_${arch}.deb" )
  stage="$OUT/.agent-tar-$arch"
  mkdir -p "$stage"
  cp "$bin" "$stage/hifihub-agent"
  cp "$ROOT/agent/packaging/hifihub-agent-nondeb.service" "$stage/hifihub-agent.service"
  chmod 0755 "$stage/hifihub-agent"
  chmod 0644 "$stage/hifihub-agent.service"
  tar -czf "$OUT/agent/hifihub-agent_${VERSION}_linux_${arch}.tar.gz" \
    -C "$stage" hifihub-agent hifihub-agent.service
  rm -rf "$stage"
  rm "$bin"
  # External release name only: Package and /dl/ filenames stay compatible.
  cp "$OUT/agent/hifihub-agent_${VERSION}_${arch}.deb" "$RELEASE/$TERMINAL_NAME-$arch.deb"
}
build_agent amd64 amd64 ""
build_agent arm64 arm64 ""
build_agent armhf arm 7

# debpack already bakes the installer version without replacing its sentinel.
cp "$OUT/agent/install.sh" "$OUT/agent/agent-install.sh"
cp "$OUT"/agent/hifihub-agent_"$VERSION"_*.deb \
  "$OUT"/agent/hifihub-agent_"$VERSION"_linux_*.tar.gz \
  "$OUT/agent/agent-install.sh" "$OUT/server/dist/"
( cd "$OUT/server/dist" && sha256sum hifihub-agent_"$VERSION"_*.deb \
    hifihub-agent_"$VERSION"_linux_*.tar.gz agent-install.sh > SHA256SUMS )
cp "$OUT/server/dist/SHA256SUMS" "$OUT/agent/SHA256SUMS"
cp -R "$OUT/agent" "$TERMINAL/agent"
cp -R "$OUT/server/dist" "$WINDOWS/dist"
for dir in "$OUT" "$TERMINAL" "$WINDOWS"; do
  copy_docs "$dir"
  checksums "$dir"
done

( cd "$RELEASE" && tar -czf "$TARBALL" "$NAME" )
( cd "$RELEASE" && tar -czf "$TERMINAL_TAR" "$TERMINAL_NAME" )
if [ "$ZIP_TOOL" = zip ]; then
  ( cd "$RELEASE" && zip -q -r "$WINDOWS_ZIP" "$WINDOWS_NAME" )
else
  # Pass paths as data, not interpolated PowerShell code; LiteralPath also
  # protects spaces, non-ASCII characters and wildcard characters in paths.
  ZEPHYR_ZIP_SOURCE="$(cygpath -w "$WINDOWS")" \
  ZEPHYR_ZIP_DEST="$(cygpath -w "$WINDOWS_ZIP")" \
    powershell.exe -NoProfile -NonInteractive -Command '
      $ErrorActionPreference = "Stop"
      if (Test-Path -LiteralPath $env:ZEPHYR_ZIP_DEST) { throw "Archive already exists" }
      Compress-Archive -LiteralPath $env:ZEPHYR_ZIP_SOURCE -DestinationPath $env:ZEPHYR_ZIP_DEST
    '
fi
echo "== done =="
ls -la "$TARBALL" "$TERMINAL_TAR" "$WINDOWS_ZIP" "$RELEASE"/"$TERMINAL_NAME"-*.deb
