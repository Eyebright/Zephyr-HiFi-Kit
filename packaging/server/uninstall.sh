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

echo "已移除服务端二进制与 systemd 单元。"
echo "配置 /etc/hifihub/server.env 与数据 /var/lib/hifihub-server 已保留。"
echo "如需彻底清除（不可恢复）："
echo "  rm -rf /etc/hifihub/server.env /var/lib/hifihub-server && userdel hifihub-server"
