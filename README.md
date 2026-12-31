# NaivePanel

Linux 服务器面板（Go 单二进制）：管理定制 Caddy（NaiveProxy forwardproxy）、多站点、
BypassCore 分流核心、AgentCore AI 服务、Cloudflare WARP 与 Geo 数据文件。

详细设计见 [DESIGN.md](DESIGN.md)。

## 功能

- **Caddy 运维**：服务控制（启动 / 停止 / 重启 / 自启 / 重载）+ 主 Caddyfile 与导入站点配置编辑；
  支持调用 `caddy fmt` 格式化、独立配置检查，以及检查 → 备份 → 原子保存
- **系统监控**：仪表盘实时展示 CPU、内存、磁盘容量与 I/O、网络实时带宽与按服务器本地自然月重置的累计流量
- **系统运维**：检测 APT 更新、核对并安装升级、按需重启服务或整机，支持断线后查看最近任务与日志
- **计划任务**：Web 管理 5 字段 Cron 任务，支持备份/日志清理模板、启停、立即运行与执行日志；
  用户脚本保存为 root 专用独立文件，Cron 条目不内联脚本内容
- **forward_proxy**：basic_auth 多账号、upstream 配置（可联动本机 BypassCore），
  hide_ip / hide_via / probe_resistance 固定注入
- **面板自更新**：设置页检查/安装新版本（GitHub release，SHA256SUMS 校验 + 安装前自检 +
  替换后自动重启），可开启每天自动更新
- **BypassCore**：一键安装/更新（GitHub release，amd64/arm64，SHA256SUMS 校验 + 安装后自检）、
  control / inbounds / outbounds / routing / dns 结构化配置与 Raw JSON 无损格式化、
  `-check-config` → 控制面事务热重载、
  服务控制、运行状态查看；存量配置未开启 control socket 时会给出明确诊断和一键启用入口
- **AgentCore**：从 [AgentCoreGo](https://github.com/kinmeic/AgentCoreGo) release 安装/更新（Linux amd64/arm64、SHA256SUMS 校验与版本自检）；服务控制、YAML 基础配置（包括 loopback 专用的工作区外路径访问开关）、托管 Skill 文件增删改与单项启停、MCP 服务增删改与启停。保存前运行 AgentCore 配置校验，失败时回滚配置。
  **运行权限**：本面板安装/更新时生成的 AgentCore 服务使用 `root:root`，模型终端命令具有系统级权限，仅应向可信任务授权。仍保留 `NoNewPrivileges=true`、`ProtectSystem=strict`、`ProtectHome=true` 和私有临时目录；root 不等于可以绕过只读挂载或家目录隔离。已有服务需要在面板执行 AgentCore 安装/更新并重启后才会切换用户，仅更新面板或普通重启不会重写旧服务文件。切换 root 不会自动放宽 AgentCore 自身的工具权限或工作区路径策略。
- **WARP**：官方客户端安装、注册、连接/断开；固定 proxy 模式、本地代理端口设置、
  注册与连接状态、SOCKS5 出口验证、可选 WARP+ license 绑定/变更；后台操作进度与并发保护
- **Geo 数据**：geoip.dat / geosite.dat 下载（sha256 校验 + 原子替换）、手动更新、镜像源
- **日志**：查看面板操作审计记录，以及 Caddy / BypassCore / AgentCore 的 systemd journal（最近 100–1000 行）
- **面板安全**：经 Caddy 反代 HTTPS + 随机面板路径 + Argon2id 密码 + 登录锁定 + 可选 TOTP MFA（含恢复码）
- **fail2ban**：WARP 下方的独立菜单，通过 Debian/Ubuntu 软件源后台安装，支持启停、重启、自启、
  结构化 / Raw jail 规则编辑、校验与失败回滚，以及每页 20 条的最近封禁 IP 和封禁/实际解禁时间（IPv4 / IPv6）
- **服务器别名**：应用管理页设置或清除，保存后在概览系统信息的主机名下方显示

### 系统运维

适用于以 root 运行 NaivePanel 的 Debian / Ubuntu 主机，需要 APT、dpkg 和 systemd。
「初始化环境」按需安装 needrestart。运维逻辑内置在 Go 二进制中，随面板更新。
每次操作由 systemd-run 临时启动同一个二进制的 `maintenance-worker` 子命令，无需 Python 或额外常驻服务。

1. 在维护窗口内备份并确认备用登录方式。「检测更新」刷新索引并模拟升级，核对软件包与版本后，在一小时内选择「安装升级」。执行前再次核对计划。允许安装新依赖，禁止删除软件包，dpkg 保留本地修改过的配置。
2. 升级后自动扫描待重启服务，也可单独扫描。核对勾选项后确认重启。软件包自身的安装脚本仍可能立即重启服务。
3. 「重启系统」独立确认。页面通过启动 ID 变化确认重新上线，可能需要重新登录。请另行核查业务状态。

同一时刻只接受一个面板运维任务。`/var/lib/naivepanel-maintenance/` 保存最近任务和日志，页面显示最后 64 KiB。
新任务会替换旧计划和候选列表。若中断或状态待核查，请先检查 `dpkg --audit` 和 `/var/log/apt/term.log`。

### 其他功能说明

月流量状态保存在面板配置旁的 `config.yaml.monthly-traffic.json`。升级后首次采样作为本月起点，之后每 30 秒采样并持久化；跨月首次采样将累计值归零。短暂关机或采样间隔跨过月界时无法恢复未采样的流量。

Caddy 编辑器的 **sites** 页列出主文件内的站点，以及已保存的顶层 `import` 直接引用的
`caddy.sites_dir` 下的普通 `.caddy` 文件中的站点。例如 `import /etc/caddy/sites/*.caddy`
或 `import sites/*.caddy`。编辑已有站点时，修改会写回来源文件。新增站点写入主文件。
**Raw** 只显示主 Caddyfile。修改导入规则后，保存并重新打开编辑器即可刷新站点列表。

Fail2ban 页在刷新按钮左侧提供“编辑配置”，配置编辑页只维护 `/etc/fail2ban/jail.d/zz-naivepanel.local`，
不会改写现有 `jail.conf`、`jail.local` 或其他 jail 文件。首次显示的是未保存的示例：
确认 SSH 的实际 `port`，将 `[sshd]` 中的 `enabled` 改为 `true` 后保存；
可调整 `bantime`、`findtime`、`maxretry`、`ignoreip`，也可添加其他已有过滤器的 jail。
服务运行时保存会重新加载，未运行时下次启动生效。
配置语法参见 [Fail2ban 官方配置说明](https://github.com/fail2ban/fail2ban/blob/master/man/jail.conf.5)。
SSH jail 保护 SSH 登录；面板登录继续使用自身的登录锁定和 MFA。
封禁记录取自当前及上一份未压缩日志（各最多 1 MiB）和最近 2000 条 systemd journal，
在上述日志范围内按每页 20 条翻页，不再额外截断为 200 条，当前封禁优先。日期时间使用服务器本地时区，
不推算解禁时间；日志轮转丢失或恢复封禁导致时间不可得时显示“未记录”。
编辑页明确标示配置是否已保存，并独立显示运行中的 sshd jail 状态。
未保存示例中的 `enabled = false` 不代表服务器最终配置；已保存文件也会与其他文件合并，
关闭 jail 不会删除历史封禁/解禁记录。结构化编辑保留未修改的注释和自定义选项，
无法安全解析的语法保留在 Raw 中编辑。

## WARP

左侧 BypassCore 下方的 **WARP** 页面按「安装 → 注册 → 连接」使用。
模式固定为 `proxy`，默认端口 `40000`；端口通过官方 `warp-cli` 写入客户端配置，
面板读取客户端实际设置。修改端口会断开当前连接，原先已连接时会重新连接。
连接前会设置 MASQUE 协议并确认实际模式和端口，设置失败时保持断开。
连接状态卡片中的「出口验证」通过客户端当前 SOCKS5 端口请求
`https://www.cloudflare.com/cdn-cgi/trace`，显示出口 IP、地区、节点、WARP 状态及原始响应；
只有 `warp=on` 或 `warp=plus` 才判定为验证通过。

自动安装使用 [Cloudflare 官方软件源](https://pkg.cloudflareclient.com/)，支持 Linux + systemd
的 amd64/arm64：Debian 12/13、Ubuntu 22.04/24.04/26.04、RHEL 系列 9/10、Fedora 43/44；
RHEL 系列需具备可用的 EPEL 软件源。其他发行版可按官方说明先安装 `cloudflare-warp`，
面板通过系统 PATH 中的 `warp-cli` 管理客户端。
安装会启动并启用 `warp-svc` 自启，注册后才可连接；安装和注册不会主动建立连接。
注册即接受 Cloudflare 服务条款。WARP+ license 为可选项，使用方式参见
[Cloudflare Linux 客户端说明](https://developers.cloudflare.com/warp-client/get-started/linux/)。
面板不保存 license，也不会在页面或操作返回中显示密钥。

## 安装

### 方式一：一体化脚本（推荐，全新服务器）

在 Debian 11+ / Ubuntu 20.04+（amd64 / arm64）的**全新或已有 Caddy** 服务器上：

```bash
sudo bash install.sh
```

不克隆仓库也可以直接下载脚本，并自动选择 GitHub Release 预编译面板：

```bash
curl -fL https://raw.githubusercontent.com/kinmeic/NaivePanel/main/install.sh -o install.sh
sudo env NAIVEPANEL_INSTALL_METHOD=release NAIVEPANEL_CADDY_METHOD=release bash install.sh
```

脚本会下载最新 Release，并校验预编译包。若已克隆仓库并希望从源码构建，运行 `sudo bash install.sh`，在安装方式处选择 1。

需要安装定制 Caddy 时，默认下载 [kinmeic/forwardproxy 最新 Release](https://github.com/kinmeic/forwardproxy/releases)，校验 SHA256、Caddy 版本和 forward_proxy 模块。也可选本地编译（`NAIVEPANEL_CADDY_METHOD=source`）。已有定制 Caddy 默认保留。面板与 Caddy 都无需编译时跳过 Go 安装。

在「应用管理 → Caddy」可查看版本、检查更新或切换到最新预编译版。脚本和面板安装的版本以二进制哈希匹配发布标签。其他构建按 Go 模块信息显示，缺少版本信息时显示未知。更新前确认预编译版包含所需模块，服务重启会短暂中断连接。若校验配置失败会取消替换，若重启失败会尝试恢复旧版。配置镜像后仍需能直连 GitHub 获取发布信息和校验文件。

安装完成后访问 `https://<域名>/<面板路径>/` 登录（路径仅显示一次，请保存）。

### 方式二：预编译二进制（已有 Caddy / Caddy + forwardproxy 的服务器）

适用于 Caddy 已经在跑、不想动现有环境的机器。先确认你的 Caddy 属于哪种：

- **已含 `klzgrad/forwardproxy@naive` 插件**（自行 xcaddy 编译过，或按方式一装过）：全部功能可用
- **官方原版 Caddy**：静态站 / PHP 站 / 反向代理站均可用；站点一旦启用 forward_proxy，
  `caddy validate` 会失败并自动回滚。需要代理功能时重编译一个（版本与 install.sh 钉的一致）：

  ```bash
  xcaddy build v2.11.7 \
    --with github.com/caddyserver/forwardproxy=github.com/klzgrad/forwardproxy@v0.0.0-20261006113151-c096d6a00cb2
  ```

  > 以下说明适用于脚本固定的本地编译组合。
  > forwardproxy 源为 `klzgrad/forwardproxy` 的 **naive 分支**，钉在上述提交
  > （= 该仓库 tag `v2.11.7-naive`）：仓库 module path 无 `/v2`，Go 不接受 `@v2.11.7-naive`
  > 这类 tag，只能用伪版本号；而 naive 分支当前 HEAD 依赖未发布 caddy master 的
  > `caddyhttp.IdleTimeoutsFromContext`，配合 v2.11.7 会编译失败。
  > 需要跟随分支时改用 `@naive` 并同时换用 caddy master：
  > `xcaddy build master --with github.com/caddyserver/forwardproxy=github.com/klzgrad/forwardproxy@naive`。

以下以 Debian/Ubuntu + systemd + amd64 为例（arm64 把 `linux-amd64` 换成 `linux-arm64`），
把 `example.com`、管理员密码替换为你的实际值：

```bash
# 1. 下载 release 并校验完整性（版本号换成最新 tag）
VER=v0.5.6
cd /tmp
curl -fLO "https://github.com/kinmeic/NaivePanel/releases/download/${VER}/naivepanel-linux-amd64.tar.gz"
curl -fLO "https://github.com/kinmeic/NaivePanel/releases/download/${VER}/SHA256SUMS"
grep "linux-amd64.tar.gz" SHA256SUMS | sha256sum -c -
tar -xzf naivepanel-linux-amd64.tar.gz
sudo install -m 0755 naivepanel /usr/local/bin/naivepanel

# 2. 生成密码哈希、随机面板路径、反代共享密钥（密码经 stdin 输入，不留 ps/历史记录）
PASS_HASH="$(/usr/local/bin/naivepanel hash-password)"   # 回车后输入密码
BASE_PATH="$(/usr/local/bin/naivepanel gen-path)"
PROXY_TOKEN="$(openssl rand -hex 24)"
CADDY_BIN="$(command -v caddy)"
test -n "${CADDY_BIN}" && test "${CADDY_BIN#/}" != "${CADDY_BIN}" || {
  echo "未找到 Caddy 的绝对路径" >&2
  exit 1
}

# 3. 写面板配置
sudo mkdir -p /etc/naivepanel /etc/caddy/sites
sudo tee /etc/naivepanel/config.yaml >/dev/null <<EOF
listen: 127.0.0.1:9000
domain: example.com
base_path: ${BASE_PATH}
admin_user: admin
admin_pass_hash: '${PASS_HASH}'
totp_enabled: false
host_site: example.com
session_ttl_hours: 12
proxy_token: '${PROXY_TOKEN}'
caddy:
  bin: ${CADDY_BIN}
  main_file: /etc/caddy/Caddyfile
  sites_dir: /etc/caddy/sites
bypasscore:
  socks_port: 1080
  bin_path: /usr/local/bin/bypasscore
  config_path: /etc/bypasscore/config.json
  control_sock: /run/bypasscore/control.sock
  work_dir: /etc/bypasscore
agentcore:
  bin_path: /usr/local/bin/agent-core
  config_path: /etc/agent-core/agent-core.yaml
  work_dir: /var/lib/agent-core
geo:
  dir: /etc/bypasscore
backup_dir: /etc/naivepanel/backups
sites:
  - domain: example.com
    forward_proxy:
      enabled: false
      accounts: []
    web:
      type: static
      root: /var/www/example.com
EOF
sudo chmod 600 /etc/naivepanel/config.yaml
```

> - `caddy.bin` 取服务器上实际的 caddy 路径；`main_file` / `sites_dir` 按你的布局调整。
> - 仅在 `sites_dir` 内展开直接导入的站点文件，跳过符号链接和嵌套导入。

```bash
# 4. 主 Caddyfile 导入片段目录（已有 import 行则跳过，不要覆盖现有配置）
grep -q 'import /etc/caddy/sites' /etc/caddy/Caddyfile 2>/dev/null || \
  printf '{\n\temail admin@example.com\n}\n\nimport /etc/caddy/sites/*.caddy\n' | sudo tee /etc/caddy/Caddyfile

# 5. 面板寄宿站点的引导片段（面板上线后由它接管渲染，此处仅为首次拉起面板）
sudo tee "/etc/caddy/sites/example.com.caddy" >/dev/null <<EOF
example.com {
	handle ${BASE_PATH}/* {
		reverse_proxy 127.0.0.1:9000 {
			header_up X-NaivePanel-Key ${PROXY_TOKEN}
		}
	}
	redir ${BASE_PATH} ${BASE_PATH}/ 308

	root * /var/www/example.com
	encode gzip zstd
	file_server
}
EOF
sudo chmod 600 /etc/caddy/sites/example.com.caddy
sudo mkdir -p /var/www/example.com

# 6. 安装 Cron，校验并重载 Caddy，注册并启动面板服务
sudo apt-get install -y cron
sudo systemctl enable --now cron
sudo caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile
sudo systemctl reload caddy || sudo systemctl restart caddy
sudo /usr/local/bin/naivepanel install -config /etc/naivepanel/config.yaml -bin /usr/local/bin/naivepanel
```

完成后访问 `https://example.com${BASE_PATH}/`，建议立即到「设置」启用 MFA。

## 服务管理子命令

二进制内置跨平台服务安装/卸载（自动识别 systemd / procd (OpenWrt) / launchd (macOS)）：

```bash
# 安装为系统服务（需 root；默认注册开机启动并立即启动）
naivepanel install [-config /etc/naivepanel/config.yaml] [-bin /usr/local/bin/naivepanel] [-start=false] [-dry-run]

# 卸载服务（保留二进制与配置；-purge 一并删除 /usr/local/bin/naivepanel 与 /etc/naivepanel）
naivepanel uninstall [-purge] [-dry-run]
```

- Linux（systemd）：写 `/etc/systemd/system/naivepanel.service` + enable
- OpenWrt（procd）：写 `/etc/init.d/naivepanel`（USE_PROCD，respawn）+ enable，二进制默认装到 `/usr/bin/naivepanel`
- macOS（launchd）：写 `/Library/LaunchDaemons/com.naivepanel.plist` + `launchctl bootstrap`
- 其他子命令：`hash-password`（生成 Argon2id 哈希，install.sh 用）、`gen-path`（生成随机面板路径）、`version`

## 开发

```bash
make build       # 构建本机二进制到 bin/
make build-all   # 交叉编译 linux/amd64 + linux/arm64 到 dist/
make test vet
```

### 发布版本规则

版本号按逢 10 进位递增，例如 `v0.5.9` 的下一版为 `v0.6.0`，`v0.9.9` 的下一版为 `v1.0.0`。已发布的历史标签不改写；`v0.5.10` 后的下一版使用 `v0.6.0`。

## 目录结构

```
cmd/naivepanel/      二进制入口（hash-password / gen-path / install / uninstall / version 子命令）
internal/config/     面板配置模型与持久化
internal/auth/       Argon2id / session / CSRF / 登录锁定 / TOTP
internal/sites/      站点模型与 Caddyfile 渲染
internal/caddymgr/   Caddy 主配置格式化、校验、备份、原子保存与 reload
internal/bypasscore/ BypassCore 安装、配置管线、控制面客户端
internal/agentcore/  AgentCore release 安装、Skill 文件与配置管理
internal/geo/        Geo 数据下载与校验
internal/cronmgr/    计划任务状态、独立脚本与 /etc/cron.d 同步
internal/systemstats/ Linux /proc 与文件系统资源采样
internal/service/    跨平台服务安装（systemd / procd / launchd）
internal/sysd/       systemctl 封装
internal/web/        HTTP 服务与内嵌 UI
install.sh           一体化安装脚本
```
