#!/bin/sh
# Zephyr HiFi Kit installer — x86_64 / aarch64 Linux with systemd.
# Installs the single-file binary, a hardened systemd unit, an editable
# conffile and the GPG trust-root home used by enforce-mode verification.
set -eu

CONF_DIR="/etc/hifihub"
SVC_USER="hifihub-server"
UNIT="hifihub-server.service"
BIN_DST="/usr/bin/hifihub-server"

# 数据目录：环境里已有的值优先，其次是既有 conffile 里的 HIFIHUB_DATA_DIR，
# 最后才是默认值。之前这里写死 /var/lib/hifihub-server，于是把曲库搬到别处的
# 实例一旦重跑安装器（升级到新版本必然重跑），随包的 unit 会把 ReadWritePaths
# 指到那个默认路径，ProtectSystem=strict 便让真正的数据目录变回只读——服务端起
# 得来、health 也 ok，但满屏 attempt to write a readonly database，心跳与告警扫描
# 全在报错（zephyr.local 升级到 1.11 时就是这样，只能靠 drop-in 兜）。
pick_data_dir() {
  if [ -n "${HIFIHUB_DATA_DIR:-}" ]; then
    printf '%s\n' "$HIFIHUB_DATA_DIR"
    return
  fi
  if [ -f "$CONF_DIR/server.env" ]; then
    v=$(sed -n 's/^[[:space:]]*HIFIHUB_DATA_DIR[[:space:]]*=[[:space:]]*//p' "$CONF_DIR/server.env" | tail -n 1 | tr -d '\r"')
    if [ -n "$v" ]; then
      printf '%s\n' "$v"
      return
    fi
  fi
  printf '/var/lib/hifihub-server\n'
}
DATA_DIR=$(pick_data_dir)

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)

log() { printf '\033[1;36m[zephyr-server]\033[0m %s\n' "$*"; }
die() { printf '\033[1;31m[error]\033[0m %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" -eq 0 ] || die "请以 root 运行：sudo ./install.sh"

# --- pick the binary for this architecture ---
ARCH=$(uname -m)
case "$ARCH" in
  x86_64|amd64)  BIN="$SCRIPT_DIR/hifihub-server-linux-amd64" ;;
  aarch64|arm64) BIN="$SCRIPT_DIR/hifihub-server-linux-arm64" ;;
  *) die "不支持的架构：$ARCH（服务端支持 x86_64 / aarch64）" ;;
esac
[ -f "$BIN" ] || die "找不到服务端二进制：$BIN（请在解压后的 server/ 目录内运行）"

command -v systemctl >/dev/null 2>&1 || die "需要 systemd：未找到 systemctl"

if ! command -v gpg >/dev/null 2>&1; then
  log "警告：未找到 gpg。enforce 模式依赖 gpg 校验制品签名。"
  log "      安装：apt-get install -y gnupg   （或 dnf install -y gnupg2）"
fi

if ! command -v mount.cifs >/dev/null 2>&1; then
  log "警告：未找到 mount.cifs。SMB/CIFS 媒体库挂载依赖 cifs-utils。"
  log "      安装：apt-get install -y cifs-utils   （或 dnf install -y cifs-utils）"
fi

# --- ffmpeg：安装期依赖 ---
# 服务端所有 DSD→PCM 转换与网盘（WebDAV）在线播放都以 ffmpeg 为唯一解码器。
# 缺失时自动补装（apt 系）；非 apt 主机或安装失败只提示命令，不阻断安装：
# 管理与原生 S16LE 播放不依赖它，相关播放在运行时会明确报「需要 ffmpeg」。
# HIFIHUB_SKIP_FFMPEG=1 跳过自动安装；HIFIHUB_FFMPEG 可指向自备的可执行文件。
if ffmpeg_found="$(command -v ffmpeg 2>/dev/null)"; then
  log "ffmpeg 已就绪：$ffmpeg_found"
elif [ "${HIFIHUB_SKIP_FFMPEG:-0}" = "1" ]; then
  log "提示：HIFIHUB_SKIP_FFMPEG=1，跳过 ffmpeg 安装。DSD 转换与网盘在线播放需要 ffmpeg，缺失时这些播放会明确报错。"
elif command -v apt-get >/dev/null 2>&1; then
  log "未找到 ffmpeg（安装期依赖），尝试 apt-get install -y ffmpeg …"
  if apt-get install -y ffmpeg >/dev/null 2>&1 ||
     { apt-get update -qq && apt-get install -y ffmpeg >/dev/null 2>&1; }; then
    log "ffmpeg 安装完成：$(command -v ffmpeg || echo '不在 PATH，请检查')"
  else
    log "警告：ffmpeg 自动安装失败。请手动执行：apt-get install -y ffmpeg"
    log "      或把自备的可执行文件路径写入 $CONF_DIR/server.env 的 HIFIHUB_FFMPEG，再 systemctl restart $UNIT"
  fi
else
  log "警告：未找到 ffmpeg，且本机无 apt-get，无法自动安装。"
  log "      请手动执行：dnf install -y ffmpeg   （或发行版等价命令）"
  log "      或把自备的可执行文件路径写入 $CONF_DIR/server.env 的 HIFIHUB_FFMPEG，再 systemctl restart $UNIT"
fi

# --- dedicated unprivileged service user ---
if ! id "$SVC_USER" >/dev/null 2>&1; then
  NOLOGIN=$(command -v nologin || echo /usr/sbin/nologin)
  log "创建系统用户 $SVC_USER"
  useradd --system --home-dir "$DATA_DIR" --no-create-home --shell "$NOLOGIN" "$SVC_USER"
fi

# --- binary ---
log "安装二进制 -> $BIN_DST"
install -m 0755 "$BIN" "$BIN_DST"

# --- audio runtime library (only the CGO server links libFLAC for FLAC decode) ---
if command -v ldd >/dev/null 2>&1 && ldd "$BIN_DST" 2>/dev/null | grep -qi 'libFLAC.*not found'; then
  log "警告：音频服务端需要 libFLAC 运行库，当前缺失，FLAC 解码将无法启动。"
  log "      安装：apt-get install -y libflac8   （Ubuntu 24.04+ 为 libflac12）"
fi

# --- server-local playback: a command-line player plus access to the sound card ---
# 本机播放把 PCM 灌给 aplay/pw-play/paplay 的标准输入，三者都没有就不出现本机设备。
if command -v aplay >/dev/null 2>&1 || command -v pw-play >/dev/null 2>&1 || command -v paplay >/dev/null 2>&1; then
  if getent group audio >/dev/null 2>&1 && ! id -nG "$SVC_USER" 2>/dev/null | tr ' ' '\n' | grep -qx audio; then
    log "提示：要让服务端本机出声，需让 $SVC_USER 能访问声卡设备。"
    log "      usermod -aG audio $SVC_USER && systemctl restart $UNIT"
    log "      （这一步会扩大服务账户的设备权限，安装脚本不代为执行。）"
  fi
else
  log "提示：未装 aplay/pw-play/paplay，控制台不会出现“服务端本机音频”设备，终端播放不受影响。"
  log "      需要本机输出：apt-get install -y alsa-utils"
fi

# --- AirPlay 输出 sidecar（cliairplay）---
# AirPlay 是 Linux 服务端独有的输出路径：服务端把 PCM 灌进 cliairplay 子进程，由它负责 AirPlay 2 与 RAOP。
# 发布包自带固定版本的二进制（scripts/fetch-cliairplay.sh 已按上游 SHA256SUMS 校验过），这里再校验一次：
# 校验不过就中止安装，因为那意味着装进去的已经不是我们发布的那个文件。文件本身缺失只提示不中止——
# DLNA 与终端播放都不依赖它，控制台的 AirPlay 卡片会给出「未找到可用的 cliairplay」这条可解释的原因。
# HIFIHUB_CLIAIRPLAY 可指向自备的可执行文件，与服务端同目录的二进制也会自动被找到。
SIDECAR_DIR="$SCRIPT_DIR/cliairplay"
SIDECAR=""
case "$ARCH" in
  x86_64|amd64)  SIDECAR="$SIDECAR_DIR/cliairplay-linux-x86_64" ;;
  aarch64|arm64) SIDECAR="$SIDECAR_DIR/cliairplay-linux-aarch64" ;;
esac
SIDECAR_DST="/usr/bin/cliairplay"
if [ -z "$SIDECAR" ] || [ ! -f "$SIDECAR" ]; then
  log "提示：安装包未自带 cliairplay，AirPlay 输出不可用（DLNA 与终端播放不受影响）。"
  log "      自备方式：安装到 $SIDECAR_DST，或在 $CONF_DIR/server.env 写 HIFIHUB_CLIAIRPLAY=/path/to/cliairplay。"
elif ! command -v sha256sum >/dev/null 2>&1; then
  die "缺少 sha256sum，无法校验安装包自带的 cliairplay。装好 coreutils 再运行，或先删除 $SIDECAR 以跳过 AirPlay 输出。"
elif ! ( cd "$SIDECAR_DIR" && sha256sum --check --status SHA256SUMS ); then
  die "cliairplay 校验失败：与 $SIDECAR_DIR/SHA256SUMS 不符，已中止安装（请重新解压发布包）。"
else
  log "安装 AirPlay sidecar -> $SIDECAR_DST"
  install -m 0755 "$SIDECAR" "$SIDECAR_DST"
  install -d -m 0755 /usr/share/doc/cliairplay
  install -m 0644 "$SIDECAR_DIR/LICENSE" /usr/share/doc/cliairplay/LICENSE
  install -m 0644 "$SIDECAR_DIR/THIRD_PARTY_NOTICES.md" /usr/share/doc/cliairplay/THIRD_PARTY_NOTICES.md
  if sidecar_out="$("$SIDECAR_DST" --check 2>&1)"; then
    sidecar_line=$(printf '%s\n' "$sidecar_out" | head -n1)
    log "cliairplay 自检：${sidecar_line:-无输出}"
  else
    log "警告：$SIDECAR_DST --check 没能运行（glibc 或架构不匹配？）。"
    log "      服务端会把 AirPlay 输出标为不可用并说明原因，其他播放路径不受影响。"
  fi
fi

# --- 主机电源控制授权 ---
# 服务端进程不跑 root：重启/关机/挂起交给 systemctl，也就是交给 logind，
# 能不能执行由这条 polkit 规则决定。规则只针对 $SVC_USER 与三个动词，
# 卸载脚本会删除它；单独删文件 + systemctl try-restart polkit 即可回滚。
POLKIT_DIR="/etc/polkit-1/rules.d"
POLKIT_RULE="$POLKIT_DIR/90-hifihub-server-power.rules"
if [ ! -d "$POLKIT_DIR" ]; then
  log "提示：本机没有 polkit rules.d，logind 会拒绝服务账号的电源动作，主机按钮不出现；终端电源不受影响。"
elif [ ! -f "$SCRIPT_DIR/90-hifihub-server-power.rules" ]; then
  log "提示：安装包里缺少 90-hifihub-server-power.rules，未改动 $POLKIT_DIR。"
elif [ -f "$POLKIT_RULE" ]; then
  log "保留已有电源授权规则 $POLKIT_RULE（未覆盖）"
else
  install -m 0644 -o root -g root "$SCRIPT_DIR/90-hifihub-server-power.rules" "$POLKIT_RULE"
  log "安装主机电源授权规则 -> $POLKIT_RULE"
fi

# polkitd 自己监听 rules.d，无需重启；这里只是把结果读回来给你看。
# 判定来自 logind 的 Can* 方法，服务端探测的正是同一个调用；systemctl 没有 can-* 子命令。
if command -v runuser >/dev/null 2>&1 && command -v busctl >/dev/null 2>&1; then
  any_yes=""
  for pair in "reboot:CanReboot" "poweroff:CanPowerOff" "suspend:CanSuspend"; do
    verb=${pair%%:*}
    method=${pair#*:}
    verdict=$(runuser -u "$SVC_USER" -- busctl call org.freedesktop.login1 \
      /org/freedesktop/login1 org.freedesktop.login1.Manager "$method" 2>/dev/null) || verdict=""
    case "$verdict" in
      *yes*) verdict=yes; any_yes=1 ;;
      "") verdict="无法探测" ;;
    esac
    log "  $SVC_USER $verb = $verdict（只有 yes 才在控制台出现该按钮）"
  done
  # 规则装了却一个 yes 都没有，几乎都不是策略写错，而是 polkitd 压根没在跑：
  # Arch 的 polkit 128 用 sysusers 的 "u!" 建用户，systemd 256 解析不了就悄悄跳过，
  # 单元停在 status=217/USER；换成 dbus-broker，策略里的用户名是在 broker 启动时
  # 换成 uid 的，事后补建的用户它不认，polkitd 会报 Lost the name 后退出。
  if [ -z "$any_yes" ] && [ -d "$POLKIT_DIR" ]; then
    log "提示：三个动作都不是 yes。若 polkitd 没在运行（systemctl is-active polkit），按顺序试："
    log "      id polkitd 若报无此用户：写 /etc/sysusers.d/polkit.conf（g polkitd 102 / u polkitd 102）再 systemd-sysusers"
    log "      总线是 dbus-broker 时：systemctl reload dbus-broker"
    log "      systemctl start polkit，然后 systemctl restart $UNIT —— 主机的能力在服务启动时读一次"
  fi
fi

# --- USB 卷发现链路：udev 规则 + 挂载 helper + 模板单元 ---
# 插盘时 udev 以 root 拉起 music-usb-mount@<dev>.service：helper 把分区只读挂到
# /run/music-usb/<UUID>，再向服务端 socket 写一条 appeared 事件；服务端只登记
# 「待确认」，注册音乐源仍需用户在控制台点确认。整条链路要写 /etc/udev 与
# /etc/systemd，root 权限，uninstall.sh 对称移除。
# 发布包自带 udev/（规则、模板单元、按架构编译的 helper）；缺件只提示不中止——
# 网络源与终端播放不依赖它，表现回退为「插入 U 盘不会自动出现发现卡片」。
UDEV_SRC="$SCRIPT_DIR/udev"
USB_BIN=""
case "$ARCH" in
  x86_64|amd64)  USB_BIN="$UDEV_SRC/music-usb-mount-linux-amd64" ;;
  aarch64|arm64) USB_BIN="$UDEV_SRC/music-usb-mount-linux-arm64" ;;
esac
if [ ! -f "$UDEV_SRC/99-music-usb.rules" ] || [ ! -f "$UDEV_SRC/music-usb-mount@.service" ] || [ ! -f "$USB_BIN" ]; then
  log "提示：安装包未包含 udev/ 组件（规则、模板单元或本机架构的 helper），U 盘自动发现未安装。"
  log "      手动方式见 INSTALL.md 第 4.3 节；其余功能不受影响。"
else
  mkdir -p /usr/local/libexec
  install -m 0644 -o root -g root "$UDEV_SRC/99-music-usb.rules" /etc/udev/rules.d/99-music-usb.rules
  install -m 0755 -o root -g root "$USB_BIN" /usr/local/libexec/music-usb-mount
  install -m 0644 -o root -g root "$UDEV_SRC/music-usb-mount@.service" /etc/systemd/system/music-usb-mount@.service
  # 服务账户要能在 /run/music-usb 里绑 socket，目录属主必须是它；用 tmpfiles 而不是
  # 单元的 RuntimeDirectory=（挂载点就在该目录下，systemd 的递归 chown/删除会 EROFS）。
  if [ -f "$SCRIPT_DIR/tmpfiles-hifihub-usb.conf" ] && command -v systemd-tmpfiles >/dev/null 2>&1; then
    install -m 0644 -o root -g root "$SCRIPT_DIR/tmpfiles-hifihub-usb.conf" /usr/lib/tmpfiles.d/hifihub-usb.conf
    systemd-tmpfiles --create /usr/lib/tmpfiles.d/hifihub-usb.conf 2>/dev/null || true
    log "已安装 /usr/lib/tmpfiles.d/hifihub-usb.conf（/run/music-usb 属主 $SVC_USER）"
  else
    log "警告：缺少 systemd-tmpfiles 或 tmpfiles-hifihub-usb.conf，/run/music-usb 属主未自动保证。"
    log "      helper 会以 root 建目录，但服务端可能无法绑定 events.sock（见 INSTALL.md 4.3）。"
  fi
  systemctl daemon-reload
  if udevadm control --reload-rules && udevadm trigger; then
    log "已安装 U 盘发现链路：/etc/udev/rules.d/99-music-usb.rules + /usr/local/libexec/music-usb-mount"
  else
    log "警告：udevadm 重载失败（systemd-udev 未运行？），插入 U 盘可能不会触发发现。"
    log "      排查：systemctl status systemd-udev，然后重跑 udevadm control --reload-rules"
  fi
fi

# --- conffile (preserve any existing edits) ---
mkdir -p "$CONF_DIR"
if [ ! -f "$CONF_DIR/server.env" ]; then
  install -m 0644 "$SCRIPT_DIR/server.env" "$CONF_DIR/server.env"
  log "写入默认配置 $CONF_DIR/server.env"
else
  log "保留已有配置 $CONF_DIR/server.env（未覆盖）"
fi

# --- state dirs + GPG trust-root home + distribution dir ---
mkdir -p "$DATA_DIR/artifacts" "$DATA_DIR/gnupg" "$DATA_DIR/dist"
chmod 700 "$DATA_DIR/gnupg"
chown -R "$SVC_USER:$SVC_USER" "$DATA_DIR"

# Install the agent distribution set (debs + agent-install.sh + SHA256SUMS)
# served by the server at /dl/. Ships beside this script in the release bundle.
if [ -d "$SCRIPT_DIR/dist" ]; then
  log "安装终端分发文件 -> $DATA_DIR/dist"
  cp -a "$SCRIPT_DIR/dist/." "$DATA_DIR/dist/"
  chown -R "$SVC_USER:$SVC_USER" "$DATA_DIR/dist"
else
  log "未发现 dist/：请将终端安装包放入 $DATA_DIR/dist（通过 /dl/ 下发）。"
fi

# Import the signing trust root if it ships beside this script.
if [ -f "$SCRIPT_DIR/trust-root.asc" ]; then
  log "导入签名信任根公钥 trust-root.asc"
  GNUPGHOME="$DATA_DIR/gnupg" gpg --batch --import "$SCRIPT_DIR/trust-root.asc" \
    || die "公钥导入失败，请检查 trust-root.asc"
  chown -R "$SVC_USER:$SVC_USER" "$DATA_DIR/gnupg"
else
  log "未发现 trust-root.asc：enforce 模式下需先导入签名公钥（见 INSTALL.md 第 3 节）。"
fi

# --- systemd unit ---
# Same substitution as hifihub-apply-update.path: systemd does not expand
# variables in unit paths, so the data directory is baked in at install time.
log "安装 systemd 单元 $UNIT（数据目录 $DATA_DIR）"
sed "s|@DATA_DIR@|$DATA_DIR|g" "$SCRIPT_DIR/$UNIT" >/etc/systemd/system/"$UNIT"
# A leftover marker means an old bundle met a new installer (or the reverse):
# better to stop than to hand out a unit whose state path is a literal @DATA_DIR@.
if grep -q '@DATA_DIR@' /etc/systemd/system/"$UNIT"; then
  rm -f /etc/systemd/system/"$UNIT"
  die "$UNIT 里仍有未替换的 @DATA_DIR@，请把发布包与 install.sh 一起更新"
fi
chmod 644 /etc/systemd/system/"$UNIT"
systemctl daemon-reload
systemctl enable "$UNIT"
systemctl restart "$UNIT"

# --- 自升级的 root 置换助手 ---
# 加固单元里服务端账户写不了 /usr/bin（ProtectSystem=strict + root 属主文件），
# 置换只能交给 root 侧的一次性助手：服务把校验过的发布包暂存到
# $DATA_DIR/update 并留下 pending.upgrade，hifihub-apply-update.path 看到该文件就
# 以 root 运行助手完成置换与重启。装了这一套，控制台的「升级」按钮在加固安装上
# 才真正可用；没装也安全——服务端会报「只读安装，未装 root 助手」并给出 root 手工
# 命令，而不是含糊的 read-only file system。
mkdir -p "$DATA_DIR/update"
chown "$SVC_USER:$SVC_USER" "$DATA_DIR/update"
APU_SRC="$SCRIPT_DIR/hifihub-apply-update"
if [ -f "$APU_SRC" ] && [ -f "$SCRIPT_DIR/hifihub-apply-update.path" ]; then
  log "安装 root 置换助手 /usr/local/libexec/hifihub-apply-update"
  install -m 0755 -o root -g root "$APU_SRC" /usr/local/libexec/hifihub-apply-update
  install -m 0644 -o root -g root "$SCRIPT_DIR/hifihub-apply-update.service" \
    /etc/systemd/system/hifihub-apply-update.service
  # systemd 不展开单元路径里的变量，装的时候把状态目录写死进去。
  sed "s|@DATA_DIR@|$DATA_DIR|g" "$SCRIPT_DIR/hifihub-apply-update.path" \
    >/etc/systemd/system/hifihub-apply-update.path
  systemctl daemon-reload
  systemctl enable --now hifihub-apply-update.path
  log "已启用 hifihub-apply-update.path（监听 $DATA_DIR/update/pending.upgrade）。"
else
  log "提示：发布包里缺少 hifihub-apply-update 三件套（旧包），服务端自升级在加固安装下仍需 root 手工置换。"
fi

sleep 1
systemctl --no-pager --full status "$UNIT" 2>/dev/null || true

log "完成。服务端监听 :8080，管理控制台 https :8443（跟随 HIFIHUB_LISTEN 的绑定地址），签名模式 enforce。"
log "播放到 UPnP/DLNA 音箱时另开音频拉流端口 :7900（HIFIHUB_DLNA_STREAM_ADDR），音箱需能访问该端口；它只服务本进程签发的一次性播放令牌，不指向任何文件路径。"
log "健康检查：curl -s http://127.0.0.1:8080/api/v1/health"
log "有浏览器的主机：本机打开 http://localhost:8080/ 完成管理员初始化。"
log "无浏览器的主机：hifihub-server admin init 走本机控制套接字，admin cert show 打印需要核对的证书指纹。"

# --- 接入信息打印 ---
# 与控制台 consoleEndpoints 同源：解析 server.env 的 HTTPS 开关与端口，再列出
# 本机可到达的局域网 IPv4（最多两条），供手机浏览器直接输入。
env_get() { sed -n "s/^[[:space:]]*$1[[:space:]]*=[[:space:]]*//p" "$CONF_DIR/server.env" 2>/dev/null | tail -n 1 | tr -d '\r' || true; }
https_on=true
case "$(env_get HIFIHUB_HTTPS | tr 'A-Z' 'a-z')" in
  false|0|no|off) https_on=false ;;
esac
if [ "$https_on" = true ]; then
  https_port=8443
  https_addr="$(env_get HIFIHUB_HTTPS_ADDR)"
  [ -n "$https_addr" ] || https_addr="$(env_get HIFIHUB_LISTEN)"
  case "$https_addr" in
    *:*) https_port="${https_addr##*:}" ;;
  esac
  [ -n "$https_port" ] || https_port=8443
  log "接入信息（管理控制台，手机浏览器直接输入即可）："
  lan_ips="$(ip -4 -o addr show scope global 2>/dev/null | awk '{split($4,a,"/"); print a[1]}' || true)"
  [ -n "$lan_ips" ] || lan_ips="$(hostname -I 2>/dev/null || true)"
  shown=0
  for lan_ip in $lan_ips; do
    if [ "$shown" -ge 2 ]; then break; fi
    log "  https://${lan_ip}:${https_port}"
    shown=$((shown+1))
  done
  host_name="$(hostname 2>/dev/null || true)"
  if [ -n "$host_name" ]; then
    log "  https://${host_name}:${https_port}"
  fi
  log "  完整地址列表、复制按钮与配对二维码：控制台 设置 → 关于我们 → 「怎么连接」卡。"
fi

log "下一步：导入签名公钥 -> 上传已签名制品 -> 签发终端注册令牌（见 INSTALL.md）。"
