# Mihomo 配置更新工具（Arch Linux）

适用于已经安装的 Mihomo + systemd + MetaCubeXD。不会安装/替换 Mihomo 内核或 UI，不会改动 systemd unit。

## 1. 首次安装

```bash
sudo ./install.sh
```

安装脚本必要时使用 pacman 安装 `python`、`python-ruamel-yaml` 和 `curl`，并提示输入完整 HTTPS 订阅链接（隐藏输入）。不包含你的真实订阅 URL。已有订阅链接及覆写文件默认保留；如果要替换已有覆写，使用 `sudo ./install.sh --replace-override`，会备份旧覆写文件。

本包假设：`mihomo.service` 使用 `/etc/mihomo/config.yaml` 和 `/var/lib/mihomo`。如有自定义 unit，请先核对 `systemctl cat mihomo`。不支持其他路径或符号链接形式的主配置。

## 2. 默认 override.yaml

```yaml
mixed-port: 7890
external-controller: 0.0.0.0:9090
external-ui: ui
external-ui-url: "https://github.com/MetaCubeX/metacubexd/archive/refs/heads/gh-pages.zip"
```

**安全注意：** `0.0.0.0:9090` 监听所有网卡。建议在 `/etc/mihomo/override.yaml` 增加 `secret: "自己的强随机密码"`（例如用 `openssl rand -hex 32` 生成），并限制防火墙的 9090 访问范围。如果仅本机使用，改为 `127.0.0.1:9090` 即可。脚本不会自动修改你的四项覆写；若生成的配置非回环监听且无 secret，默认拒绝更新，可在明确接受风险后使用 `--allow-insecure-controller`。远程订阅自身含有非空 secret 时则可以通过该项检查。请在 MetaCubeXD 中填写对应的 API 密码。

订阅 URL 修改：`sudoedit /etc/mihomo/subscription.url`（单行完整 URL，无引号）。不要将订阅 URL、原始订阅、最终配置或 secret 提交到 Git。

## 3. 日常更新

```bash
sudo mihomo-update --check
sudo mihomo-update
```

默认通过当前 config.yaml 的 mixed-port（或 port，均无时默认 7890）下载订阅，保留订阅全部字段并应用本地覆写。校验完成后才替换配置并重启服务。若服务未稳定启动，则恢复备份。已有 UI 不会被本工具删除或更新。

其他用法：

```bash
sudo mihomo-update --direct                # 直连拉取
sudo mihomo-update --proxy http://127.0.0.1:7890
sudo mihomo-update --from-file ~/Downloads/subscription.yaml  # 已下载的完整 YAML
sudo mihomo-update --cached                # 重新应用覆写，不重新拉取
sudo mihomo-update --help
```

`--check` 只是不替换主配置、不重启服务；Mihomo 的配置校验仍使用现有数据目录，可能访问网络或更新其依赖资源。网络正常与否需另行测试：

```bash
curl -x http://127.0.0.1:7890 -I --max-time 15 https://github.com
journalctl -u mihomo -n 50 --no-pager
```

## 4. 覆写规则

- 远程订阅作为基础，不从旧 config.yaml 提取或保留其他字段。
- 同名映射递归合并；列表、标量和 null 整体替换；新增字段追加。
- 使用 ruamel.yaml 的 round-trip 方式，尽可能保留原订阅键顺序、注释、引号和 YAML 样式。不是逐字节复制；缩进、空行、折行及复杂 YAML 锚点可能变化。拒绝重复键和非字典格式；必须为包含代理节点/提供器和规则的完整订阅 YAML。
- 如果之前手动配置过 DNS、TUN、profile、secret、额外端口或规则，但没有加入 override.yaml，那么更新后以远程订阅为准。
- `subscription.yaml` 保存上次成功应用的原始订阅；直接修改生成的 config.yaml 会在下次更新时被覆盖。

## 5. 目录结构

```
/etc/mihomo/
  config.yaml       # 最终配置，自动生成
  override.yaml     # 本地覆写
  subscription.url  # 订阅链接，root 0600
  subscription.yaml # 最后一次成功应用的原始订阅，root 0600
  backups/          # 主配置历史备份，目录 0700，备份文件 0600
/var/lib/mihomo/    # 原有数据（包括 ui）
/usr/local/bin/mihomo-update
```

## 6. 手动回滚

```bash
sudo ls -lht /etc/mihomo/backups/
sudo sh -c 'cp -- /etc/mihomo/backups/所选config备份.yaml /etc/mihomo/config.yaml'
sudo systemctl restart mihomo
```

上面的 cp 覆盖已有普通文件，保留目标现有所有者和权限。备份只包含主配置，不回滚 Mihomo 数据目录中的缓存、规则或 provider 文件。自动回滚仅判断 systemd 进程是否稳定运行，不能保证全部节点正常或验证业务连通性。若 systemd restart 本身失败，请查看日志并检查实际 unit。

## 7. 依赖与参考

- https://archlinux.org/packages/extra/any/python-ruamel-yaml/
- https://wiki.metacubex.one/en/config/general/
- https://wiki.metacubex.one/en/startup/service/

本包是已有部署的配置更新工具，不是 Mihomo 完整安装包。默认不配置定时任务；不需要启用新的 systemd 服务。
