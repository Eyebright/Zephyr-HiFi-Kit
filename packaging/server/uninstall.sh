#!/bin/sh
# Zephyr HiFi Kit uninstaller. Removes the binary and systemd unit but
# PRESERVES configuration and data (artifacts/db) so reinstall is non-destructive.
set -eu

[ "$(id -u)" -eq 0 ] || { echo "请以 root 运行：sudo ./uninstall.sh" >&2; exit 1; }

systemctl stop hifihub-server.service 2>/dev/null || true
systemctl disable hifihub-server.service 2>/dev/null || true
rm -f /etc/systemd/system/hifihub-server.service
systemctl daemon-reload
rm -f /usr/bin/hifihub-server
# 电源授权跟着服务一起走：服务没了却留着一条给已删除账户的 logind 许可，
# 是纯粹的暴露面。重装时 install.sh 会再装回来。
if [ -f /etc/polkit-1/rules.d/90-hifihub-server-power.rules ]; then
  rm -f /etc/polkit-1/rules.d/90-hifihub-server-power.rules
  systemctl try-restart polkit 2>/dev/null || true
  echo "已移除主机电源授权规则（polkit）。"
fi

# USB 发现链路随服务端一起退场：服务没了，规则只会继续挂载并往没人听的
# socket 写事件。已在挂载的 U 盘不动（可能正被别处引用），拔盘或
# umount 由运维自行处理。
if [ -f /etc/udev/rules.d/99-music-usb.rules ] || [ -x /usr/local/libexec/music-usb-mount ]; then
  # 先停实例：ExecStop 会顺带卸载还挂着的卷，再删文件就找不到 helper 了。
  systemctl stop 'music-usb-mount@*' 2>/dev/null || true
  rm -f /etc/udev/rules.d/99-music-usb.rules
  rm -f /usr/local/libexec/music-usb-mount
  rm -f /etc/systemd/system/music-usb-mount@.service
  rm -f /usr/lib/tmpfiles.d/hifihub-usb.conf
  systemctl daemon-reload
  udevadm control --reload-rules 2>/dev/null || true
  echo "已移除 U 盘发现链路（udev 规则 / music-usb-mount / 模板单元）。"
fi

echo "已移除服务端二进制与 systemd 单元。"
# root 置换助手是服务端自升级链路的一部分，服务走了它就没有存在理由：留着等于
# 给一个已没人写的请求文件守着一条 root 执行路径。
if [ -x /usr/local/libexec/hifihub-apply-update ] || [ -f /etc/systemd/system/hifihub-apply-update.path ]; then
  systemctl disable --now hifihub-apply-update.path 2>/dev/null || true
  systemctl stop hifihub-apply-update.service 2>/dev/null || true
  rm -f /etc/systemd/system/hifihub-apply-update.path
  rm -f /etc/systemd/system/hifihub-apply-update.service
  rm -f /usr/local/libexec/hifihub-apply-update
  systemctl daemon-reload
  echo "已移除自升级 root 置换助手（hifihub-apply-update 三件套）。"
fi
# cliairplay 是上游通用二进制：可能被别的程序（如 Music Assistant）共用，卸载脚本不代删。
if [ -f /usr/bin/cliairplay ]; then
  rm -rf /usr/share/doc/cliairplay
  echo "保留 /usr/bin/cliairplay（AirPlay 输出 sidecar，上游通用二进制）；不需要时自行 rm -f /usr/bin/cliairplay。"
fi
echo "配置 /etc/hifihub/server.env 与数据 /var/lib/hifihub-server 已保留。"
echo "如需彻底清除（不可恢复）："
echo "  rm -rf /etc/hifihub/server.env /var/lib/hifihub-server && userdel hifihub-server"
