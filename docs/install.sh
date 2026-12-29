#!/bin/sh
# Zephyr HiFi Kit Linux server bootstrap.
#
#   curl -fsSL https://zephyr.hk/install.sh | sudo bash
#   curl -fsSL https://zephyr.hk/install.sh | sudo bash -s -- --audio
#   curl -fsSL https://zephyr.hk/install.sh | sudo bash -s -- --version 1.21.22
#
# Downloads a published GitHub Release asset, verifies it against the release
# SHA256SUMS, unpacks it and runs the server/install.sh shipped inside the bundle.
set -eu

REPO="Eyebright/Zephyr-HiFi-Kit"
RELEASES="https://github.com/$REPO/releases"
API_RELEASE="https://api.github.com/repos/$REPO/releases/latest"
REQUESTED_VERSION=""
AUDIO=0
DRY_RUN=0
HTTP_TOOL=""
TMP=""

log() { printf '[zephyr-install] %s\n' "$*"; }
die() { printf '[zephyr-install] 错误：%s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
用法：curl -fsSL https://zephyr.hk/install.sh | sudo bash [-s -- 选项]

选项：
  --version <版本>   指定 Release 版本，例如 1.21.22 或 v1.21.22（默认：最新 Release）
  --audio            Linux 服务端音频版（amd64 / arm64；默认安装管理版）
  --dry-run          只解析并打印版本、资产和下载地址，不下载、不安装
  -h, --help         显示本帮助

要求：Linux amd64/arm64、root、systemd，以及 curl 或 wget、tar、sha256sum。
EOF
}

cleanup() {
  if [ -n "$TMP" ] && [ -d "$TMP" ]; then
    rm -rf "$TMP"
  fi
}

while [ $# -gt 0 ]; do
  case "$1" in
    --version)
      [ $# -ge 2 ] && [ -n "$2" ] || die "--version 缺少版本号"
      REQUESTED_VERSION="$2"
      shift 2
      ;;
    --version=*)
      REQUESTED_VERSION="${1#--version=}"
      [ -n "$REQUESTED_VERSION" ] || die "--version 缺少版本号"
      shift
      ;;
    --audio)
      AUDIO=1
      shift
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      die "未知参数：$1（使用 --help 查看用法）"
      ;;
  esac
done

[ "$(uname -s)" = "Linux" ] || die "仅支持 Linux。Windows 请使用 https://zephyr.hk/install.ps1"

case "$(uname -m)" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) die "不支持的架构：$(uname -m)（服务端仅支持 Linux amd64 / arm64）" ;;
esac

if command -v curl >/dev/null 2>&1; then
  HTTP_TOOL="curl"
elif command -v wget >/dev/null 2>&1; then
  HTTP_TOOL="wget"
fi

http_get() {
  url="$1"
  dest="$2"
  if [ "$HTTP_TOOL" = "curl" ]; then
    curl -fsSL --retry 3 --connect-timeout 15 -o "$dest" "$url"
  else
    wget -q --tries=3 --timeout=15 -O "$dest" "$url"
  fi
}

resolve_latest_tag() {
  tag=""
  if [ "$HTTP_TOOL" = "curl" ]; then
    effective="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$RELEASES/latest" 2>/dev/null || true)"
    case "$effective" in
      */releases/tag/*) tag="${effective##*/releases/tag/}" ;;
    esac
  fi
  case "$tag" in
    ''|*[!A-Za-z0-9._-]*|*..*) tag="" ;;
  esac
  if [ -z "$tag" ]; then
    if [ "$HTTP_TOOL" = "curl" ]; then
      body="$(curl -fsSL --retry 3 --connect-timeout 15 \
        -H 'User-Agent: zephyr-hifi-install' \
        -H 'Accept: application/vnd.github+json' \
        "$API_RELEASE" 2>/dev/null || true)"
    else
      body="$(wget -q --tries=3 --timeout=15 -O - \
        --header='User-Agent: zephyr-hifi-install' \
        --header='Accept: application/vnd.github+json' \
        "$API_RELEASE" 2>/dev/null || true)"
    fi
    tag="$(printf '%s\n' "$body" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
    case "$tag" in
      ''|*[!A-Za-z0-9._-]*|*..*) tag="" ;;
    esac
  fi
  [ -n "$tag" ] || return 1
  printf '%s\n' "$tag"
}

if [ -n "$REQUESTED_VERSION" ]; then
  RAW_VERSION="$REQUESTED_VERSION"
  case "$RAW_VERSION" in
    v*|V*) RAW_VERSION="${RAW_VERSION#?}" ;;
  esac
  case "$RAW_VERSION" in
    ''|*[!A-Za-z0-9._-]*|*..*) die "无效的版本号：$REQUESTED_VERSION" ;;
  esac
  VERSION="$RAW_VERSION"
  TAG="v$VERSION"
else
  [ -n "$HTTP_TOOL" ] || die "缺少 curl 或 wget，无法定位最新 Release；可安装其一后重试"
  TAG="$(resolve_latest_tag)" || die "无法定位最新 Release；请用 --version 指定版本，例如 --version 1.21.22"
  VERSION="${TAG#v}"
  case "$VERSION" in
    ''|*[!A-Za-z0-9._-]*|*..*) die "最新 Release 标签无效：$TAG" ;;
  esac
fi

if [ "$AUDIO" = "1" ]; then
  ASSET="Zephyr-HiFi-Kit-server-$VERSION-audio-$ARCH.tar.gz"
  FLAVOR="音频版"
else
  ASSET="Zephyr-HiFi-Kit-server-$VERSION.tar.gz"
  FLAVOR="管理版"
fi
BASE_URL="$RELEASES/download/$TAG"
ASSET_URL="$BASE_URL/$ASSET"
SUMS_URL="$BASE_URL/SHA256SUMS"

if [ "$DRY_RUN" = "1" ]; then
  log "版本：$VERSION（标签 $TAG，$FLAVOR，$ARCH）"
  log "资产：$ASSET"
  log "下载：$ASSET_URL"
  log "校验：$SUMS_URL"
  log "安装：解压后执行包内 server/install.sh"
  log "预演完成：未下载、未修改系统。"
  exit 0
fi

[ "$(id -u)" -eq 0 ] || die "请以 root 运行：curl -fsSL https://zephyr.hk/install.sh | sudo bash"
[ -n "$HTTP_TOOL" ] || die "缺少 curl 或 wget，无法下载 Release 资产"
command -v tar >/dev/null 2>&1 || die "缺少必需命令：tar"
command -v sha256sum >/dev/null 2>&1 || die "缺少必需命令：sha256sum"
command -v systemctl >/dev/null 2>&1 || die "需要 systemd：未找到 systemctl"

TMP="$(mktemp -d)" || die "无法创建临时目录"
trap cleanup 0
trap 'exit 1' HUP INT TERM

log "安装 Zephyr HiFi Kit 服务端 $VERSION（$FLAVOR，$ARCH）"
http_get "$SUMS_URL" "$TMP/SHA256SUMS" || die "下载 SHA256SUMS 失败：$SUMS_URL"
http_get "$ASSET_URL" "$TMP/$ASSET" || die "下载安装包失败：$ASSET_URL"

EXPECTED="$(awk -v want="$ASSET" '
  {
    name = $2
    sub(/^\*/, "", name)
    sub(/^\.\//, "", name)
    if (name == want) { print tolower($1); exit }
  }
' "$TMP/SHA256SUMS")"
[ -n "$EXPECTED" ] || die "发布 SHA256SUMS 未列出 $ASSET"
case "$EXPECTED" in
  *[!0-9a-f]*|'') die "发布 SHA256SUMS 中 $ASSET 的校验值格式无效" ;;
esac
[ "${#EXPECTED}" -eq 64 ] || die "发布 SHA256SUMS 中 $ASSET 的校验值长度无效"

ACTUAL="$(sha256sum "$TMP/$ASSET" | awk '{print $1}')"
[ "$ACTUAL" = "$EXPECTED" ] || die "SHA256 校验失败：$ASSET"
log "SHA256 校验通过：$ASSET"

mkdir -p "$TMP/unpack"
tar -xzf "$TMP/$ASSET" -C "$TMP/unpack" || die "解压安装包失败：$ASSET"
TOP="${ASSET%.tar.gz}"
INSTALLER="$TMP/unpack/$TOP/server/install.sh"
[ -f "$INSTALLER" ] || die "安装包结构不符合预期：缺少 $TOP/server/install.sh"

log "开始执行包内 server/install.sh"
sh "$INSTALLER"
