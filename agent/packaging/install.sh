#!/usr/bin/env bash
# Zephyr HiFi Kit terminal agent installer (Debian/Ubuntu, systemd).
#
#   sudo bash install.sh --server https://music.example.com --token <one-time-token>
#
# Options:
#   --server URL   management server base URL (required)
#   --token TOKEN  one-time registration token from the server console (required)
#   --bind ADDR    local console bind address (default 0.0.0.0, port 8080)
#   --deb PATH     install a local .deb instead of downloading from the server
#
# The release build bakes the package version into @VERSION@ below.
# Re-running this script is safe: unrelated keys in /etc/hifihub/agent.env are
# preserved and the service is simply re-enabled and restarted.
set -euo pipefail

VERSION="@VERSION@"
SERVER=""
TOKEN=""
BIND="0.0.0.0"
DEB=""

usage() {
  cat <<'EOF'
Usage: install.sh --server URL --token TOKEN [--bind ADDR] [--deb PATH]
  --server URL   Zephyr HiFi Kit management server base URL (required)
  --token TOKEN  one-time registration token (required)
  --bind ADDR    local console bind address (default 0.0.0.0; port 8080)
  --deb PATH     install this local .deb instead of downloading
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --server|--token|--bind|--deb)
      if [ $# -lt 2 ]; then
        echo "Missing value for $1" >&2
        exit 2
      fi
      case "$1" in
        --server) SERVER="$2" ;;
        --token)  TOKEN="$2" ;;
        --bind)   BIND="$2" ;;
        --deb)    DEB="$2" ;;
      esac
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [ "$(id -u)" -ne 0 ]; then
  echo "Please run as root, e.g. sudo bash install.sh ..." >&2
  exit 1
fi
if [ -z "$SERVER" ] || [ -z "$TOKEN" ]; then
  echo "--server and --token are required." >&2
  usage >&2
  exit 2
fi
SERVER="${SERVER%/}"

warn() { echo "WARNING: $*" >&2; }
fail() { echo "ERROR: $*" >&2; exit 1; }

for cmd in dpkg dpkg-deb apt-get systemctl uname mktemp aplay; do
  command -v "$cmd" >/dev/null 2>&1 || fail "缺少必需命令：$cmd"
done
systemctl --version >/dev/null 2>&1 || fail "systemd 不可用，当前终端安装包要求 systemd。"

[ -r /etc/os-release ] || fail "无法读取 /etc/os-release，无法识别发行版。"
OS_FIELDS="$(. /etc/os-release; printf '%s|%s|%s' "${ID:-}" "${VERSION_ID:-}" "${PRETTY_NAME:-}")"
IFS='|' read -r DISTRO_ID DISTRO_VERSION DISTRO_NAME <<< "$OS_FIELDS"
case "$DISTRO_ID:$DISTRO_VERSION" in
  ubuntu:22.04|ubuntu:24.04|debian:12|raspbian:12) ;;
  ubuntu:*|debian:*|raspbian:*)
    warn "发行版 ${DISTRO_NAME:-$DISTRO_ID $DISTRO_VERSION} 尚未列入正式支持矩阵，将继续但无法保证兼容性。"
    ;;
  *)
    fail "不支持的发行版：${DISTRO_NAME:-$DISTRO_ID $DISTRO_VERSION}。需要 Ubuntu 22.04/24.04、Debian 12 或 Raspberry Pi OS Bookworm。"
    ;;
esac

case "$(uname -m)" in
  x86_64)  ARCH="amd64" ;;
  aarch64) ARCH="arm64" ;;
  armv7l)  ARCH="armhf" ;;
  *)
    echo "Unsupported architecture: $(uname -m) (need x86_64, aarch64 or armv7l)." >&2
    exit 1
    ;;
esac
[ "$DISTRO_ID" != "raspbian" ] || [ "$ARCH" != "amd64" ] || fail "Raspberry Pi OS 仅支持 arm64 与 armhf。"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

if [ -n "$DEB" ]; then
  if [ ! -f "$DEB" ]; then
    echo "--deb file not found: $DEB" >&2
    exit 1
  fi
  PKG="$DEB"
else
  if [ "$VERSION" = "@VERSION@" ]; then
    echo "This copy of install.sh has no baked-in version." >&2
    echo "Use a release copy, or pass --deb PATH to install a local package." >&2
    exit 1
  fi
  PKG="$TMP/hifihub-agent_${VERSION}_${ARCH}.deb"
  echo "Downloading $SERVER/dl/hifihub-agent_${VERSION}_${ARCH}.deb ..."
  curl -fsSL "$SERVER/dl/hifihub-agent_${VERSION}_${ARCH}.deb" -o "$PKG"
fi

PKG_ARCH="$(dpkg-deb -f "$PKG" Architecture 2>/dev/null || true)"
PKG_DEPS="$(dpkg-deb -f "$PKG" Depends 2>/dev/null || true)"
[ -n "$PKG_ARCH" ] || fail "无法读取 deb 包架构，文件可能不是有效的 Debian 安装包：$PKG"
[ "$PKG_ARCH" = "$ARCH" ] || fail "安装包架构 $PKG_ARCH 与本机 $ARCH 不符。"
FLAVOR="management"
case "$PKG_DEPS" in
  *libasound2*) FLAVOR="audio" ;;
esac
if [ "$FLAVOR" = "audio" ]; then
  [ "$ARCH" != "armhf" ] || fail "armhf 仅支持管理包，不提供 ZAT 音频播放包。"
  if ! ldconfig -p 2>/dev/null | grep -q 'libasound\.so\.2'; then
    if ! dpkg-query -W -f='${db:Status-Abbrev}' libasound2 libasound2t64 2>/dev/null | grep -q 'ii'; then
      fail "音频包需要 libasound2 或 libasound2t64，请先安装系统依赖后再重试。"
    fi
  fi
  [ -d /dev/snd ] || fail "音频包无法访问 /dev/snd，请检查 ALSA 与声卡驱动。"
  aplay -l >/dev/null 2>&1 || fail "aplay -l 检测失败，音频包无法确认输出设备。"
  aplay -l 2>/dev/null | grep -q '^card ' || warn "未发现 ALSA 输出设备；安装后可接入 DAC 并重新检测。"
else
  [ -d /dev/snd ] || warn "未发现 /dev/snd；将安装管理包，不能进行 ZAT 音频播放。"
fi

echo "Installing hifihub-agent ${VERSION} (${ARCH}, ${FLAVOR}) ..."
# dpkg may fail on missing dependencies; apt-get -f completes the install.
# --force-confold keeps the operator's agent.env: this script rewrites the
# managed keys below, and a conffile prompt would hang a noninteractive install.
dpkg -i --force-confold "$PKG" ||
  apt-get -f install -y -o Dpkg::Options::="--force-confold"
if ! dpkg -s hifihub-agent 2>/dev/null | grep -q '^Status: install ok installed'; then
  echo "hifihub-agent installation failed; see the output above." >&2
  exit 1
fi

# Write the managed keys while preserving every unrelated key the operator
# added. LISTEN_ADDR is also managed because it would override LOCAL_BIND.
# The token is written to a 0600 root-owned file and never printed.
ENV_FILE="/etc/hifihub/agent.env"
mkdir -p /etc/hifihub
if [ -f "$ENV_FILE" ]; then
  grep -vE '^[[:space:]]*(HIFIHUB_AGENT_)?(SERVER_URL|TOKEN|LOCAL_BIND|LISTEN_ADDR)[[:space:]]*=' \
    "$ENV_FILE" > "$TMP/agent.env" || true
else
  : > "$TMP/agent.env"
fi
{
  echo "HIFIHUB_AGENT_SERVER_URL=$SERVER"
  echo "HIFIHUB_AGENT_TOKEN=$TOKEN"
  echo "HIFIHUB_AGENT_LOCAL_BIND=$BIND"
} >> "$TMP/agent.env"
install -m 0600 -o root -g root "$TMP/agent.env" "$ENV_FILE"

systemctl daemon-reload
systemctl enable --now hifihub-agent.service
systemctl restart hifihub-agent.service

IP="$(hostname -I 2>/dev/null | awk '{print $1}')"
if [ -z "$IP" ]; then
  IP="<terminal-ip>"
fi
echo
echo "hifihub-agent is installed and running."
echo "  Local console : http://${IP}:8080  (bind ${BIND}:8080)"
echo "  Service state : systemctl status hifihub-agent"
echo "  Live logs     : journalctl -u hifihub-agent -f"
echo "Next: open the server console, confirm this terminal registered and is"
echo "online, then install the audio services you need from its catalog."