#!/usr/bin/env bash
set -euo pipefail
umask 077
cd -- "$(dirname -- "${BASH_SOURCE[0]}")"
[[ $EUID -eq 0 ]] || { echo '请运行 sudo ./install.sh' >&2; exit 1; }
replace=0
case "${1:-}" in
  '') ;;
  --replace-override) replace=1 ;;
  *) echo '用法: sudo ./install.sh [--replace-override]' >&2; exit 2 ;;
esac
[[ $# -le 1 ]] || exit 2
for cmd in mihomo systemctl pacman; do
  command -v "$cmd" >/dev/null || { echo "缺少 $cmd；请先安装并配置 Mihomo。" >&2; exit 1; }
done
[[ -f /etc/mihomo/config.yaml && -d /var/lib/mihomo ]] || {
  echo '未找到当前部署的配置文件或数据目录，请先确认 systemctl cat mihomo。' >&2; exit 1;
}
[[ $(systemctl show mihomo.service -p LoadState --value) == loaded ]] || {
  echo '未找到 mihomo.service。' >&2; exit 1;
}
if ! /usr/bin/python3 -c 'from ruamel.yaml import YAML' >/dev/null 2>&1 || ! command -v curl >/dev/null; then
  pacman -S --needed python python-ruamel-yaml curl
fi
install -d -m 700 /etc/mihomo/backups
install -d -m 755 /usr/local/bin
if [[ -e /etc/mihomo/override.yaml ]]; then
  if cmp -s override.yaml /etc/mihomo/override.yaml; then
    echo 'override.yaml 已经是部署包中的内容。'
  elif (( replace )); then
    backup=$(mktemp /etc/mihomo/backups/override-XXXXXXXX.yaml)
    cp -- /etc/mihomo/override.yaml "$backup"
    install -m 600 override.yaml /etc/mihomo/override.yaml
    echo "已备份旧覆写：$backup"
  else
    echo '保留已有 override.yaml；如需使用本包中的四项覆写，请运行 sudo ./install.sh --replace-override。'
  fi
else
  install -m 600 override.yaml /etc/mihomo/override.yaml
fi
# 订阅 URL 只写入 root 可读文件，不进入命令行或 shell history。
if [[ ! -s /etc/mihomo/subscription.url ]]; then
  if [[ -s /etc/mihomo/subscription.curl ]]; then
    echo '检测到旧版 subscription.curl，仍请输入原订阅 URL，或按 Enter 稍后配置。'
  fi
  if [[ -t 0 ]]; then
    read -r -s -p '输入完整 HTTPS 订阅 URL（隐藏输入，回车可跳过）：' url
    printf '\n'
    if [[ -n $url ]]; then
      if [[ $url != https://* || $url =~ [[:space:]] || $url == *'"'* || $url == *'\'* ]]; then
        echo 'URL 格式无效，请通过 sudoedit /etc/mihomo/subscription.url 设置。' >&2
      else
        tmp=$(mktemp /etc/mihomo/.subscription.XXXXXXXX)
        printf '%s\n' "$url" > "$tmp"
        mv -f -- "$tmp" /etc/mihomo/subscription.url
      fi
    fi
    unset url
  fi
fi
if [[ ! -e /etc/mihomo/subscription.url ]]; then
  install -m 600 /dev/null /etc/mihomo/subscription.url
fi
chmod 600 /etc/mihomo/subscription.url /etc/mihomo/override.yaml
install -m 755 mihomo-update /usr/local/bin/mihomo-update
cat <<'MSG'
部署完成（未修改 config.yaml，未重启 Mihomo）。
检查候选配置: sudo mihomo-update --check
正式更新订阅: sudo mihomo-update
修改订阅地址: sudoedit /etc/mihomo/subscription.url
修改覆写配置: sudoedit /etc/mihomo/override.yaml
注意：0.0.0.0:9090 监听所有网卡；若最终配置没有 secret，更新脚本默认拒绝应用。
请在 override.yaml 添加强 secret，并通过防火墙限制 API 访问范围。
MSG
