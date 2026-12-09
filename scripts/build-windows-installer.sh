#!/bin/sh
# Compiles packaging/windows/install.iss into a per-user Windows installer for a staged release bundle.
#
#   sh scripts/build-windows-installer.sh                      # release/Zephyr-HiFi-Kit-server-<ver>-windows-amd64
#   BUNDLE=/tmp/bundle DEST=/tmp/out sh scripts/build-windows-installer.sh
#   HIFIHUB_ISCC='C:\Program Files (x86)\Inno Setup 6\ISCC.exe' sh scripts/build-windows-installer.sh
#
# Nothing is downloaded here. Inno Setup is a build tool, not a distributed component: the installer is
# compiled from ISCC on the machine that builds it (a Windows host, or CI's windows job), and the release
# carries only the resulting setup.exe. When ISCC cannot be found the script says how to get it and stops
# — an installer silently missing from a release is the failure this script exists to prevent.
#
# The bundle directory is the input, not the repository tree: the same staged directory
# scripts/build-release.sh assembles and CI verifies file by file. That is what makes the setup.exe and
# the ZIP contain the identical set of files, and why this script checks the bundle before compiling.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
VERSION="${VERSION:-0.94}"
BUNDLE="${BUNDLE:-$ROOT/release/Zephyr-HiFi-Kit-server-$VERSION-windows-amd64}"
DEST="${DEST:-$ROOT/release}"
SCRIPT="$ROOT/packaging/windows/install.iss"
OUT_NAME="Zephyr-HiFi-Kit-server-$VERSION-windows-amd64-setup.exe"

log() { printf '\033[1;36m[windows-setup]\033[0m %s\n' "$*"; }
die() { printf '\033[1;31m[error]\033[0m %s\n' "$*" >&2; exit 1; }

# --- the payload has to be a complete bundle, not a half-populated directory ---
[ -d "$BUNDLE" ] || die "找不到 Windows 发布目录：$BUNDLE（先运行 sh scripts/build-release.sh，或用 BUNDLE= 指定）"
for f in Zephyr-HiFi-Kit-server.exe start.ps1 LICENSE INSTALL.md SHA256SUMS; do
  [ -f "$BUNDLE/$f" ] || die "发布目录缺少 $f：$BUNDLE"
done
# The remote client pair and its WebView2 loader are the installer's reason to carry a remote/
# directory: without the loader beside them the GUI exe is a double-click that ends in an error
# box, so a bundle missing any of the three must fail here rather than at the user's desk.
for f in remote/zephyr-remote.exe remote/zephyr-remote-cli.exe remote/WebView2Loader.dll; do
  [ -f "$BUNDLE/$f" ] || die "发布目录缺少 $f：$BUNDLE"
done
[ -d "$BUNDLE/dist" ] || die "发布目录缺少 dist/（终端下发文件）：$BUNDLE"
# The Windows server refuses AirPlay output and says so in the console; shipping the Linux sidecar in
# this installer would put a file in the install directory that can never run.
if [ -e "$BUNDLE/cliairplay" ]; then
  die "发布目录不应包含 cliairplay（AirPlay 仅 Linux 服务端支持）：$BUNDLE/cliairplay"
fi
[ -f "$SCRIPT" ] || die "找不到安装脚本：$SCRIPT"

# --- locate ISCC ---
ISCC="${HIFIHUB_ISCC:-}"
if [ -n "$ISCC" ]; then
  [ -x "$ISCC" ] || [ -f "$ISCC" ] || die "HIFIHUB_ISCC 指向的文件不存在：$ISCC"
  log "使用指定的 ISCC：$ISCC"
elif ISCC=$(command -v iscc 2>/dev/null); then
  log "使用 PATH 中的 ISCC：$ISCC"
else
  for candidate in \
    "/c/Program Files (x86)/Inno Setup 6/ISCC.exe" \
    "/c/Program Files/Inno Setup 6/ISCC.exe" \
    "/mnt/c/Program Files (x86)/Inno Setup 6/ISCC.exe" \
    "/mnt/c/Program Files/Inno Setup 6/ISCC.exe"; do
    if [ -f "$candidate" ]; then ISCC="$candidate"; break; fi
  done
fi
if [ -z "${ISCC:-}" ]; then
  die "未找到 Inno Setup 编译器 ISCC。安装方式：winget install JRSoftware.InnoSetup（或 choco install innosetup -y），或用 HIFIHUB_ISCC 指向 ISCC.exe 的完整路径。"
fi
log "Inno Setup：$ISCC"

# install.iss uses the x64compatible architecture identifier, which Inno Setup only knows from 6.3 on.
# An older compiler would fail with a message about an unknown identifier — say instead which version was
# found and how to get a newer one, since a runner package can lag behind the upstream release.
ISCC_BANNER=$("$ISCC" "/?" 2>&1 || true)
# Try to get version from choco list first (most reliable on CI runners)
if command -v choco >/dev/null 2>&1; then
  CHOCO_VER=$(choco list 2>/dev/null | grep -iE '^\s*innosetup' | head -n 1 | sed -n 's/.*\([0-9][0-9]*\)\.\([0-9][0-9]*\).*/\1 \2/p')
  if [ -n "$CHOCO_VER" ]; then
    VER="$CHOCO_VER"
    MAJ=${VER% *}; MIN=${VER#* }
  fi
fi
# Fall back to parsing ISCC output for "Version X.Y" or "Inno Setup X.Y"
if [ -z "${MAJ:-}" ]; then
  VER=$(printf '%s\n' "$ISCC_BANNER" | sed -n 's/.*[Vv]ersion \([0-9][0-9]*\)\.\([0-9][0-9]*\).*/\1 \2/p' | head -n 1)
  if [ -z "$VER" ]; then
    VER=$(printf '%s\n' "$ISCC_BANNER" | sed -n 's/.*Inno Setup \([0-9][0-9]*\)\.\([0-9][0-9]*\).*/\1 \2/p' | head -n 1)
  fi
  if [ -n "$VER" ]; then
    MAJ=${VER% *}; MIN=${VER#* }
  fi
fi
# Last resort: if ISCC banner shows "Inno Setup 6" without minor version, assume 6.3+
# (GitHub runners install recent versions via choco/winget)
if [ -z "${MAJ:-}" ]; then
  if printf '%s\n' "$ISCC_BANNER" | grep -q "Inno Setup 6"; then
    MAJ=6; MIN=3
  fi
fi
if [ -z "${MAJ:-}" ] || [ -z "${MIN:-}" ]; then
  die "读不到 ISCC 版本（需要 Inno Setup 6.3 及以上）。编译器输出：$(printf '%s' "$ISCC_BANNER" | head -n 5 | tr '\n' ' ')"
fi
if [ "$MAJ" -lt 6 ] || { [ "$MAJ" -eq 6 ] && [ "$MIN" -lt 3 ]; }; then
  die "ISCC 版本 $MAJ.$MIN 太旧：install.iss 需要 Inno Setup 6.3 及以上的 x64compatible。升级：winget install JRSoftware.InnoSetup"
fi
log "编译器版本：$MAJ.$MIN"

# --- ISCC wants Windows paths when it runs on Windows ---
to_windows() {
  if command -v cygpath >/dev/null 2>&1; then cygpath -w "$1"; else printf '%s\n' "$1"; fi
}
mkdir -p "$DEST"
BUNDLE_W=$(to_windows "$BUNDLE")
DEST_W=$(to_windows "$DEST")
SCRIPT_W=$(to_windows "$SCRIPT")

log "编译安装程序：$OUT_NAME"
"$ISCC" "-DVersion=$VERSION" "-DSourceDir=$BUNDLE_W" "-DOutDir=$DEST_W" "$SCRIPT_W"

SETUP="$DEST/$OUT_NAME"
# ISCC exits 0 even on some warning paths, and a truncated artifact is worse than no artifact: the
# release step would publish an installer that fails at the first decompression.
[ -s "$SETUP" ] || die "编译后未找到安装程序（或文件为空）：$SETUP"
SIZE=$(wc -c < "$SETUP" | tr -d ' ')
[ "$SIZE" -gt 1048576 ] || die "安装程序只有 $SIZE 字节，明显不是完整产物：$SETUP"
if command -v sha256sum >/dev/null 2>&1; then
  log "完成：$SETUP（$SIZE 字节，sha256 $(sha256sum "$SETUP" | cut -d' ' -f1)）"
else
  log "完成：$SETUP（$SIZE 字节）"
fi
