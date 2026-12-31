#!/usr/bin/env bash
# NaivePanel 安装脚本 — Debian 11+ / Ubuntu 20.04+ (amd64 / arm64)
# 用法: sudo bash install.sh
set -euo pipefail

# ============ 可调参数 ============
# Go 版本：跟随最新稳定版，避免旧版标准库漏洞（Caddy v2.11.7 要求 go >= 1.26.0）
GO_VERSION="${NAIVEPANEL_GO_VERSION:-1.27.5}"
# 实测 v2.11.7 + 下面的 forwardproxy naive 提交编译通过，含 http.handlers.forward_proxy。
# 升级前先本地试编译再改（可用环境变量 NAIVEPANEL_CADDY_VERSION 临时覆盖）。
CADDY_PIN="${NAIVEPANEL_CADDY_VERSION:-v2.11.7}"
# forwardproxy：源为 github.com/klzgrad/forwardproxy 的 naive 分支（NaiveProxy 服务端）。
# 固定到 naive 分支提交 c096d6a（= 该仓库 tag v2.11.7-naive）：
#   * 仓库 module path 无 /v2，Go modules 不接受 v2.x tag，故只能写伪版本号；
#   * naive 分支 HEAD（e747854）依赖 caddyhttp.IdleTimeoutsFromContext，
#     该 API 只存在于未发布的 caddy master（v2.11.8-dev），配合 v2.11.7 会编译失败，
#     因此这里钉在能与稳定版 Caddy 配套的最新提交上，而不是跟随分支 HEAD。
FORWARDPROXY_PIN="${NAIVEPANEL_FORWARDPROXY_PIN:-v0.0.0-20261006113151-c096d6a00cb2}"
# xcaddy 也钉版本，避免 @latest 引入未预期变更
XCADDY_VERSION="${NAIVEPANEL_XCADDY_VERSION:-v0.4.7}"
GOPROXY_DEFAULT="https://goproxy.cn,direct"
PANEL_BIN="/usr/local/bin/naivepanel"
# 定制 Caddy 直接覆盖官方二进制（官方包用 apt-mark hold 锁定防升级回覆盖）
CADDY_BIN="/usr/bin/caddy"
PANEL_CONFIG_DIR="/etc/naivepanel"
PANEL_CONFIG="${PANEL_CONFIG_DIR}/config.yaml"
CADDYFILE="/etc/caddy/Caddyfile"
CADDY_SITES_DIR="/etc/caddy/sites"
# ==================================

RED=$'\033[31m'; GREEN=$'\033[32m'; YELLOW=$'\033[33m'; BLUE=$'\033[34m'; NC=$'\033[0m'
info()  { echo "${BLUE}[*]${NC} $*"; }
ok()    { echo "${GREEN}[✓]${NC} $*"; }
warn()  { echo "${YELLOW}[!]${NC} $*"; }
die()   { echo "${RED}[✗]${NC} $*" >&2; exit 1; }

# Print one top-level Caddy site block whose address contains the exact domain.
caddy_site_block() {
  local file="$1" domain="$2" output="$3"
  awk -v wanted="$domain" '
    function trim(s) {
      sub(/^[[:space:]]+/, "", s)
      sub(/[[:space:]]+$/, "", s)
      return s
    }
    function strip_comment(s,    i, ch, quote, escaped, out) {
      out = ""; quote = 0; escaped = 0
      for (i = 1; i <= length(s); i++) {
        ch = substr(s, i, 1)
        if (escaped) { out = out ch; escaped = 0; continue }
        if (ch == "\\" && quote) { out = out ch; escaped = 1; continue }
        if (ch == "\"") { quote = !quote; out = out ch; continue }
        if (ch == "#" && !quote && (i == 1 || substr(s, i - 1, 1) ~ /[[:space:]]/)) break
        out = out ch
      }
      return out
    }
    function brace_delta(s,    i, ch, quote, escaped, n) {
      s = strip_comment(s); quote = 0; escaped = 0; n = 0
      for (i = 1; i <= length(s); i++) {
        ch = substr(s, i, 1)
        if (escaped) { escaped = 0; continue }
        if (ch == "\\" && quote) { escaped = 1; continue }
        if (ch == "\"") { quote = !quote; continue }
        if (!quote && ch == "{") n++
        if (!quote && ch == "}") n--
      }
      return n
    }
    function block_domain(s,    n, a, i, addr) {
      s = trim(strip_comment(s))
      if (s !~ /\{[[:space:]]*$/) return ""
      sub(/[[:space:]]*\{[[:space:]]*$/, "", s)
      n = split(s, a, ",")
      for (i = 1; i <= n; i++) {
        addr = trim(a[i])
        sub(/^\"/, "", addr); sub(/\"$/, "", addr)
        sub(/^https?:\/\//, "", addr)
        if (addr == "" || addr ~ /^:/ || addr ~ /^\(/) continue
        sub(/:[0-9]+$/, "", addr)
        if (addr == wanted) return addr
      }
      return ""
    }
    { lines[NR] = $0 }
    END {
      depth = 0; start = 0
      for (i = 1; i <= NR; i++) {
        if (depth == 0 && block_domain(lines[i]) == wanted) {
          start = i
          depth = brace_delta(lines[i])
          if (depth == 0) { print lines[i]; exit 0 }
          continue
        }
        depth += brace_delta(lines[i])
        if (start && depth == 0) {
          for (j = start; j <= i; j++) print lines[j]
          exit 0
        }
      }
      exit 1
    }
  ' "$file" > "$output"
}

# Add the panel route at the start of the matching site's existing route block.
caddy_add_panel_route() {
  local file="$1" output="$2" domain="$3" base_path="$4" proxy_token="$5"
  awk -v wanted="$domain" -v base="$base_path" -v token="$proxy_token" '
    function trim(s) {
      sub(/^[[:space:]]+/, "", s)
      sub(/[[:space:]]+$/, "", s)
      return s
    }
    function strip_comment(s,    i, ch, quote, escaped, out) {
      out = ""; quote = 0; escaped = 0
      for (i = 1; i <= length(s); i++) {
        ch = substr(s, i, 1)
        if (escaped) { out = out ch; escaped = 0; continue }
        if (ch == "\\" && quote) { out = out ch; escaped = 1; continue }
        if (ch == "\"") { quote = !quote; out = out ch; continue }
        if (ch == "#" && !quote && (i == 1 || substr(s, i - 1, 1) ~ /[[:space:]]/)) break
        out = out ch
      }
      return out
    }
    function brace_delta(s,    i, ch, quote, escaped, n) {
      s = strip_comment(s); quote = 0; escaped = 0; n = 0
      for (i = 1; i <= length(s); i++) {
        ch = substr(s, i, 1)
        if (escaped) { escaped = 0; continue }
        if (ch == "\\" && quote) { escaped = 1; continue }
        if (ch == "\"") { quote = !quote; continue }
        if (!quote && ch == "{") n++
        if (!quote && ch == "}") n--
      }
      return n
    }
    function block_domain(s,    n, a, i, addr) {
      s = trim(strip_comment(s))
      if (s !~ /\{[[:space:]]*$/) return ""
      sub(/[[:space:]]*\{[[:space:]]*$/, "", s)
      n = split(s, a, ",")
      for (i = 1; i <= n; i++) {
        addr = trim(a[i])
        sub(/^\"/, "", addr); sub(/\"$/, "", addr)
        sub(/^https?:\/\//, "", addr)
        if (addr == "" || addr ~ /^:/ || addr ~ /^\(/) continue
        sub(/:[0-9]+$/, "", addr)
        if (addr == wanted) return addr
      }
      return ""
    }
    { lines[NR] = $0 }
    END {
      depth = 0; in_site = 0; matches = 0; route_open = 0; route_close = 0
      for (i = 1; i <= NR; i++) {
        code = strip_comment(lines[i]); trimmed = trim(code)
        if (depth == 0 && !in_site && block_domain(lines[i]) == wanted) {
          in_site = 1; matches++
        }
        if (in_site && depth == 1 && trimmed ~ /^route[[:space:]]*\{[[:space:]]*$/) route_open = i
        depth += brace_delta(lines[i])
        if (in_site && depth == 0) in_site = 0
      }
      if (matches != 1 || route_open == 0) exit 1

      nested = 0
      for (i = route_open; i <= NR; i++) {
        nested += brace_delta(lines[i])
        if (nested == 0) { route_close = i; break }
      }
      if (route_close == 0) exit 1

      panel_exists = 0
      for (i = route_open + 1; i < route_close; i++) {
        if (index(trim(strip_comment(lines[i])), "handle " base "/* {") == 1) panel_exists = 1
      }

      for (i = 1; i <= NR; i++) {
        print lines[i]
        if (i == route_open && !panel_exists) {
          indent = lines[i]
          sub(/[^ \t].*$/, "", indent)
          print indent "\thandle " base "/* {"
          print indent "\t\treverse_proxy 127.0.0.1:9000 {"
          print indent "\t\t\theader_up X-NaivePanel-Key " token
          print indent "\t\t}"
          print indent "\t}"
          print indent "\tredir " base " " base "/ 308"
        }
      }
    }
  ' "$file" > "$output"
}

[[ $EUID -eq 0 ]] || die "请用 root 运行: sudo bash install.sh"
command -v apt-get >/dev/null || die "仅支持 apt 系发行版（Debian / Ubuntu）"

ARCH="$(dpkg --print-architecture)"
case "$ARCH" in
  amd64|arm64) ;;
  *) die "不支持的架构: $ARCH（仅支持 amd64 / arm64）" ;;
esac
GO_ARCH="$ARCH"
ok "系统架构: $ARCH"

export DEBIAN_FRONTEND=noninteractive

# ---------- 0. 临时 swap（仅在实际需要编译 Caddy 时创建） ----------
# 跳过 Caddy 编译时不需要 swap，因此这里只定义函数，真正的创建推迟到编译前调用。
SWAP_CREATED=0
ensure_build_swap() {
  local total_mb
  total_mb=$(awk '/MemTotal/ {printf "%d", $2/1024}' /proc/meminfo)
  [[ "$total_mb" -lt 1500 ]] || return 0
  warn "内存 ${total_mb}MB，编译 Caddy 可能 OOM，创建 2G 临时 swap"
  if [[ ! -f /swapfile.naivepanel ]]; then
    fallocate -l 2G /swapfile.naivepanel || dd if=/dev/zero of=/swapfile.naivepanel bs=1M count=2048
    chmod 600 /swapfile.naivepanel
    mkswap /swapfile.naivepanel >/dev/null
    swapon /swapfile.naivepanel
    SWAP_CREATED=1
  fi
}

# ---------- 1. 交互询问 ----------
echo
echo "========== NaivePanel 安装配置 =========="
read -rp "服务器域名（首个站点 & 面板寄宿域名）: " DOMAIN
[[ -n "$DOMAIN" ]] || die "域名不能为空"
[[ "$DOMAIN" =~ ^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$ ]] || die "域名含非法字符（仅允许字母、数字、点、连字符）"

EXISTING_BASE_PATH=""
if [[ -f "$PANEL_CONFIG" ]]; then
  EXISTING_BASE_PATH="$(sed -n 's/^base_path:[[:space:]]*//p' "$PANEL_CONFIG" | head -n1 | tr -d "'\"")"
fi
if [[ "$EXISTING_BASE_PATH" =~ ^/[A-Za-z0-9/_-]+$ ]]; then
  DEFAULT_PATH="$EXISTING_BASE_PATH"
else
  DEFAULT_PATH="/manage-$(head -c4 /dev/urandom | od -An -tx1 | tr -d ' \n')"
fi
read -rp "面板访问路径 [${DEFAULT_PATH}]: " BASE_PATH
BASE_PATH="${BASE_PATH:-$DEFAULT_PATH}"
[[ "$BASE_PATH" == /* ]] || BASE_PATH="/$BASE_PATH"
[[ "$BASE_PATH" =~ ^/[A-Za-z0-9/_-]+$ ]] || die "面板路径含非法字符（仅允许字母、数字、/、_、-）"

read -rp "管理员账号 [admin]: " ADMIN_USER
ADMIN_USER="${ADMIN_USER:-admin}"
[[ "$ADMIN_USER" =~ ^[A-Za-z0-9_-]+$ ]] || die "管理员账号含非法字符（仅允许字母、数字、_、-）"

while true; do
  read -rsp "管理员密码（至少 10 位）: " ADMIN_PASS; echo
  read -rsp "再次输入密码: " ADMIN_PASS2; echo
  [[ "$ADMIN_PASS" == "$ADMIN_PASS2" ]] || { warn "两次输入不一致"; continue; }
  [[ ${#ADMIN_PASS} -ge 10 ]] || { warn "密码至少 10 位"; continue; }
  break
done

ok "配置确认: 域名=$DOMAIN 路径=$BASE_PATH 账号=$ADMIN_USER"

# ---------- 2. 基础依赖 ----------
info "安装基础依赖..."
apt-get update -qq
apt-get install -y -qq curl wget tar cron gnupg lsb-release ca-certificates debian-keyring debian-archive-keyring apt-transport-https >/dev/null
# landscape-sysinfo is run by PAM as part of the post-login MOTD. Repair its
# missing system Python dependency when Landscape is present; otherwise login
# succeeds but prints a traceback before the shell prompt.
if command -v landscape-sysinfo >/dev/null 2>&1 \
  && ! /usr/bin/python3 -c 'import netifaces' >/dev/null 2>&1; then
  info "检测到 landscape-sysinfo 无法导入 netifaces，修复系统 Python 与依赖包..."
  # Reinstall python3-minimal as well: on a host whose /usr/bin/python3 was
  # redirected to a non-distro interpreter, reinstalling only the extension
  # leaves its ABI incompatible with the interpreter used by PAM.
  if apt-get install -y -qq --reinstall python3-minimal python3-netifaces >/dev/null \
    && /usr/bin/python3 -c 'import netifaces' >/dev/null 2>&1; then
    ok "landscape-sysinfo 依赖已修复"
  else
    warn "landscape-sysinfo 仍无法导入 netifaces；检查 /usr/bin/python3 是否指向发行版默认 Python：readlink -f /usr/bin/python3；/usr/bin/python3 --version"
  fi
fi
systemctl enable --now cron >/dev/null 2>&1 || true
ok "基础依赖就绪"

# ---------- 3. Go 安装辅助函数 ----------
fetch_go_sha256() {
  # 取 Go 官方发布包的 SHA256。
  # 注意：https://go.dev/dl/<file>.sha256 会返回 HTTP 200 的 HTML（go-import 重定向页），
  # curl -f 不会报错，必须校验格式；真正的 .sha256 文件由 dl.google.com 提供。
  local tarball="$1" sha json
  if sha="$(curl --proto '=https' -fsSL --retry 3 --retry-delay 2 "https://dl.google.com/go/${tarball}.sha256" 2>/dev/null)"; then
    sha="$(printf '%s' "$sha" | tr -d '[:space:]')"
    [[ "$sha" =~ ^[0-9a-fA-F]{64}$ ]] && { printf '%s' "$sha"; return 0; }
  fi
  # 兜底：解析官方 JSON 清单（不依赖 python3 / jq）：先压平换行，再按对象 "{" 切分，
  # 使同一发布包的 filename 与 sha256 落在同一行
  if json="$(curl --proto '=https' -fsSL --retry 3 --retry-delay 2 "https://go.dev/dl/?mode=json&include=all" 2>/dev/null)"; then
    sha="$(printf '%s' "$json" | tr -d '\n\r' | tr '{' '\n' \
      | grep -F "\"filename\": \"${tarball}\"" \
      | grep -o '"sha256"[[:space:]]*:[[:space:]]*"[0-9a-fA-F]\{64\}"' | head -n1 | cut -d'"' -f4)"
    [[ "$sha" =~ ^[0-9a-fA-F]{64}$ ]] && { printf '%s' "$sha"; return 0; }
  fi
  return 1
}

install_go() {
  info "下载并安装 Go ${GO_VERSION} (${GO_ARCH})..."
  local tarball="go${GO_VERSION}.linux-${GO_ARCH}.tar.gz"
  local tmp_tar="$INSTALL_TMP_DIR/go.tar.gz"
  local go_sha
  # 先取校验值再下载，避免白下载；取不到就中止（不跳过校验）
  go_sha="$(fetch_go_sha256 "$tarball")" \
    || die "无法获取 Go ${GO_VERSION} 官方 SHA256（网络受限？请检查出网 DNS/代理后重试）"
  curl --proto '=https' -fsSL --retry 3 --retry-delay 2 "https://dl.google.com/go/${tarball}" -o "$tmp_tar" \
    || curl --proto '=https' -fsSL --retry 3 --retry-delay 2 "https://go.dev/dl/${tarball}" -o "$tmp_tar" \
    || die "Go 安装包下载失败: ${tarball}"
  [[ -s "$tmp_tar" ]] || die "Go 安装包为空: ${tmp_tar}"
  echo "${go_sha}  ${tmp_tar}" | sha256sum -c - >/dev/null \
    || { rm -f "$tmp_tar"; die "Go 下载包 SHA256 校验失败（下载被劫持/镜像不一致？）"; }
  tar -tzf "$tmp_tar" >/dev/null 2>&1 \
    || { rm -f "$tmp_tar"; die "Go 安装包已损坏（gzip 校验失败）"; }
  rm -rf /usr/local/go
  tar -C /usr/local -xzf "$tmp_tar"
  rm -f "$tmp_tar"
  ln -sf /usr/local/go/bin/go /usr/local/bin/go
  ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt
}
# ---------- 4. Caddy 检测与安装 ----------
# CADDY_FOUND: 是否已装 caddy；CADDY_HAS_FP: 其是否已含 forward_proxy 模块
CADDY_FOUND=0
CADDY_HAS_FP=0
CADDY_PATH=""
CADDY_DECISION="install"
if command -v caddy >/dev/null || dpkg -l caddy 2>/dev/null | grep -q '^ii'; then
  CADDY_FOUND=1
  CADDY_PATH="$(command -v caddy || true)"
  if [[ -n "$CADDY_PATH" ]] \
    && "$CADDY_PATH" list-modules 2>/dev/null | grep -x 'http.handlers.forward_proxy' >/dev/null; then
    CADDY_HAS_FP=1
  fi
fi

if [[ "$CADDY_HAS_FP" -eq 1 ]]; then
  # 已装 caddy + forwardproxy：新增"跳过"选项，避免为了装面板白编译一次
  warn "检测到已安装 Caddy + forward_proxy: $CADDY_PATH"
  CADDY_CUR_VER="$("$CADDY_PATH" version 2>/dev/null | awk '{print $1}')"
  info "现有版本: ${CADDY_CUR_VER:-未知}（脚本钉住: ${CADDY_PIN}）"
  [[ "$CADDY_CUR_VER" == "$CADDY_PIN" ]] \
    || warn "版本与脚本钉住的不一致；如需对齐，请选 1 安装定制版"
  echo "  1) 安装定制 Caddy（覆盖现有二进制，可选）"
  echo "  2) 跳过 Caddy 安装，直接部署面板（默认，保留现有二进制）"
  echo "  3) 中止安装"
  read -rp "请选择 [2]: " CADDY_DECISION
  CADDY_DECISION="${CADDY_DECISION:-2}"
  case "$CADDY_DECISION" in
    1|rebuild) CADDY_DECISION=1 ;;
    2|skip) CADDY_DECISION=skip ;;
    3) CADDY_DECISION=3 ;;
    *) die "无效选择" ;;
  esac
elif [[ "$CADDY_FOUND" -eq 1 ]]; then
  warn "检测到已安装 Caddy: ${CADDY_PATH:-（包已装,二进制未知）}，但缺少 http.handlers.forward_proxy 模块"
  echo "  1) 使用现有安装（推荐，仅替换二进制为定制版）"
  echo "  2) 重新安装官方 Caddy"
  echo "  3) 中止安装"
  read -rp "请选择 [1]: " CADDY_DECISION
  CADDY_DECISION="${CADDY_DECISION:-1}"
  # 缺 forward_proxy 时不存在"跳过"：只能编译/重装或中止
  case "$CADDY_DECISION" in
    1|install|skip) CADDY_DECISION=1 ;;
    2|3) ;;
    *) die "无效选择" ;;
  esac
fi

# 未安装 Caddy：不询问，直接走官方仓库安装 + 编译（与旧行为一致）
if [[ "$CADDY_FOUND" -eq 0 ]]; then
  CADDY_DECISION=install
fi

# 跳过编译的前提：现有 caddy 必须由 systemd 托管，否则后续 reload/restart 无从谈起
if [[ "$CADDY_DECISION" == "skip" ]] && ! systemctl cat caddy >/dev/null 2>&1; then
  warn "现有 caddy 没有 systemd 服务单元（systemctl cat caddy 为空）"
  echo "  1) 改为安装定制 Caddy（按官方 unit 注册服务）"
  echo "  2) 中止安装"
  read -rp "请选择 [1]: " NO_UNIT_DECISION
  case "${NO_UNIT_DECISION:-1}" in
    1) CADDY_DECISION=1 ;;
    *) die "现有 Caddy 无 systemd 服务单元，无法继续" ;;
  esac
fi

# ---------- 安装选项：面板二进制来源与 Go 环境 ----------
PANEL_INSTALL_METHOD="${NAIVEPANEL_INSTALL_METHOD:-}"
if [[ -z "$PANEL_INSTALL_METHOD" ]]; then
  echo "NaivePanel 安装方式："
  echo "  1) 从当前仓库源码构建（默认）"
  echo "  2) 下载 GitHub 最新 Release 的预编译二进制"
  read -rp "请选择 [1]: " PANEL_INSTALL_METHOD
  PANEL_INSTALL_METHOD="${PANEL_INSTALL_METHOD:-1}"
fi
case "$PANEL_INSTALL_METHOD" in
  1|source) PANEL_INSTALL_METHOD=source ;;
  2|release) PANEL_INSTALL_METHOD=release ;;
  *) die "无效的面板安装方式: $PANEL_INSTALL_METHOD（请选 source 或 release）" ;;
esac
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [[ "$PANEL_INSTALL_METHOD" == "source" && ! -f "${SCRIPT_DIR}/go.mod" ]]; then
  die "未找到面板源码（请在 NaivePanel 仓库根目录运行脚本，或选择下载 GitHub Release）"
fi

# 只有源码构建面板或编译定制 Caddy 时才需要 Go。
INSTALL_TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$INSTALL_TMP_DIR"' EXIT

download_caddy_release() {
  local repo="https://github.com/kinmeic/forwardproxy/releases"
  local latest tag asset="caddy-linux-${ARCH}.tar.gz" base checksum
  local dir="$INSTALL_TMP_DIR"
  latest="$(curl --proto '=https' -fsSL --retry 3 -o /dev/null -w '%{url_effective}' "$repo/latest")"
  tag="${latest##*/}"
  [[ "$latest" == "$repo/tag/$tag" && "$tag" =~ ^v2\.[0-9]+\.[0-9]+-naive\.[0-9]+$ ]] || die "无法识别 forwardproxy Release 版本"
  CADDY_RELEASE_TAG="$tag"
  CADDY_PIN="${tag%-naive.*}"
  base="$repo/download/$tag"
  info "下载 kinmeic/forwardproxy $tag ($ARCH)..."
  curl --proto '=https' -fsSL --retry 3 --max-filesize 4194304 "$base/SHA256SUMS" -o "$dir/SHA256SUMS"
  checksum="$(awk -v asset="$asset" '$2 == asset || $2 == "*" asset { print $1 }' "$dir/SHA256SUMS")"
  [[ "$checksum" =~ ^[a-fA-F0-9]{64}$ ]] || die "缺少唯一有效的 Caddy SHA256"
  curl --proto '=https' -fsSL --retry 3 --max-filesize 268435456 "$base/$asset" -o "$dir/$asset"
  printf '%s  %s\n' "$checksum" "$dir/$asset" | sha256sum -c - || die "Caddy SHA256 校验失败"
  [[ "$(tar -tzf "$dir/$asset")" == caddy ]] || die "Caddy 压缩包内容异常"
  TMP_CADDY="$dir/caddy"
  tar -xOzf "$dir/$asset" caddy > "$TMP_CADDY"
  chmod 0755 "$TMP_CADDY"
  verify_caddy
}

verify_caddy() {
  local version
  version="$("$TMP_CADDY" version | awk '{print $1}')"
  [[ "$version" == "$CADDY_PIN" ]] || die "Caddy 版本与 $CADDY_PIN 不符"
  "$TMP_CADDY" list-modules | grep -x 'http.handlers.forward_proxy' >/dev/null || die "缺少 forward_proxy 模块"
  ok "已验证 $version + http.handlers.forward_proxy"
}

[[ "$CADDY_DECISION" != 3 ]] || die "用户中止安装"
CADDY_METHOD=skip
if [[ "$CADDY_DECISION" != skip ]]; then
  CADDY_METHOD="${NAIVEPANEL_CADDY_METHOD:-}"
  if [[ -z "$CADDY_METHOD" ]]; then
    echo "定制 Caddy 来源："
    echo "  1) 下载 kinmeic/forwardproxy 最新预编译版（默认）"
    echo "  2) 本地 xcaddy 编译"
    read -rp "请选择 [1]: " CADDY_METHOD
  fi
  case "${CADDY_METHOD:-1}" in
    1|release) CADDY_METHOD=release; download_caddy_release ;;
    2|source) CADDY_METHOD=source ;;
    *) die "无效的 Caddy 来源" ;;
  esac
fi

if [[ "$PANEL_INSTALL_METHOD" == "source" || "$CADDY_METHOD" == source ]]; then
  read -rp "Go 模块代理 [${GOPROXY_DEFAULT}]: " GOPROXY
  GOPROXY="${GOPROXY:-$GOPROXY_DEFAULT}"
  CURRENT_GO=""
  if command -v go >/dev/null; then
    CURRENT_GO="$(go env GOVERSION 2>/dev/null | sed 's/^go//')"
  fi
  if [[ -n "$CURRENT_GO" && "$(printf '%s\n' "$GO_VERSION" "$CURRENT_GO" | sort -V | head -n1)" == "$GO_VERSION" ]]; then
    ok "Go 已安装: $(go version | awk '{print $3}')"
  else
    install_go
    ok "Go 安装完成: $(go version | awk '{print $3}')"
  fi
  export GOPROXY
  export PATH="$PATH:/usr/local/go/bin:/root/go/bin"
else
  info "无需本地编译，跳过 Go 安装"
fi

case "$CADDY_DECISION" in
  1|2|install)
    # 1 = 用现有/新装官方包后编译定制二进制；2 = 重装官方包后再编译
    CADDY_NEWLY_INSTALLED=0
    if [[ "$CADDY_DECISION" == "2" ]]; then
      info "重新安装官方 Caddy..."
      curl --proto '=https' -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' \
        | gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
      curl --proto '=https' -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' \
        > /etc/apt/sources.list.d/caddy-stable.list
      apt-get update -qq
      apt-get install -y -qq --reinstall caddy >/dev/null
    elif ! command -v caddy >/dev/null; then
      info "通过官方仓库安装 Caddy..."
      curl --proto '=https' -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' \
        | gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
      curl --proto '=https' -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' \
        > /etc/apt/sources.list.d/caddy-stable.list
      apt-get update -qq
      apt-get install -y -qq caddy >/dev/null
      CADDY_NEWLY_INSTALLED=1
    fi
    ;;
  3) die "用户中止安装" ;;
  skip) ;;
  *) die "无效选择" ;;
esac

# 走编译流程时会覆盖现有二进制，先停服务避免 "text file busy"；跳过时不动正在服务的 Caddy
[[ "$CADDY_DECISION" == "skip" ]] || systemctl stop caddy >/dev/null 2>&1 || true

# 只有本次才装的官方包需要"启动一次生成默认配置与目录结构"；
# 已有安装在跑时不动它，配置交接留给面板首次 Apply（它自带校验/备份/回滚）
if [[ "${CADDY_NEWLY_INSTALLED:-0}" -eq 1 ]]; then
  info "初始化 Caddy 默认配置..."
  systemctl enable caddy >/dev/null 2>&1 || true
  systemctl start caddy 2>/dev/null || true
  sleep 2
  systemctl stop caddy 2>/dev/null || true
  ok "Caddy 官方安装完成"
fi

# 以实际安装路径为准（通常为 /usr/bin/caddy）
CADDY_BIN="$(command -v caddy)"
[[ -n "$CADDY_BIN" && -x "$CADDY_BIN" ]] || die "未找到 caddy 可执行文件（官方包安装失败？请检查上一步输出）"
if [[ "$CADDY_DECISION" == "skip" ]]; then
  # 跳过编译时对外服务中的 Caddy 不能动；没有 systemd 单元则后续 reload 无从谈起
  if ! systemctl cat caddy >/dev/null 2>&1; then
    die "现有 caddy 没有 systemd 服务单元（systemctl cat caddy 为空），请先把 Caddy 配成服务，或重新运行并选择重新编译"
  fi
  systemctl is-active --quiet caddy || warn "caddy 服务当前未运行，安装完成后会被启动"
fi

# ---------- 5. xcaddy 编译定制 Caddy（选择 2 跳过时整段略过） ----------
if [[ "$CADDY_DECISION" == "skip" ]]; then
  ok "跳过 Caddy 编译与二进制覆盖，沿用现有 Caddy: $CADDY_BIN（$(cd / && "$CADDY_BIN" version 2>/dev/null | awk '{print $1, $2}')）"
else
  if [[ "$CADDY_METHOD" == source ]]; then
    ensure_build_swap
    info "安装 xcaddy ${XCADDY_VERSION}..."
    go install "github.com/caddyserver/xcaddy/cmd/xcaddy@${XCADDY_VERSION}"
    XCADDY="$(go env GOPATH)/bin/xcaddy"
    [[ -x "$XCADDY" ]] || XCADDY="/root/go/bin/xcaddy"
    [[ -x "$XCADDY" ]] || die "xcaddy 安装失败"

    info "编译定制 Caddy: ${CADDY_PIN} + forwardproxy(naive) ${FORWARDPROXY_PIN}（约 3-8 分钟）..."
    BUILD_ARGS=(build "$CADDY_PIN" --with "github.com/caddyserver/forwardproxy=github.com/klzgrad/forwardproxy@${FORWARDPROXY_PIN}")
    TMP_CADDY="$INSTALL_TMP_DIR/caddy"
    (cd "$(dirname "$TMP_CADDY")" && "$XCADDY" "${BUILD_ARGS[@]}") \
      || die "Caddy 编译失败。若刚改了版本组合，请先在本地试编译；也可用 NAIVEPANEL_FORWARDPROXY_PIN=naive 跟随分支 HEAD（需配合未发布的 caddy master）"
    [[ -x "$TMP_CADDY" ]] || die "编译产物缺失: $TMP_CADDY"

    verify_caddy
  fi

  # 备份官方二进制（仅首次），然后用定制构建直接覆盖官方路径
  CADDY_BIN="$(readlink -f "$CADDY_BIN")"
  [[ -f "${CADDY_BIN}.official" ]] || cp -a "$CADDY_BIN" "${CADDY_BIN}.official"
  staged_caddy="$(mktemp "$CADDY_BIN.tmp.XXXXXX")"
  install -m 0755 "$TMP_CADDY" "$staged_caddy"
  mv -f "$staged_caddy" "$CADDY_BIN"
  if [[ "$CADDY_METHOD" == release ]]; then
    record="$(mktemp "$CADDY_BIN.naivepanel.XXXXXX")"
    printf '%s %s\n' "$CADDY_RELEASE_TAG" "$(sha256sum "$CADDY_BIN" | awk '{print $1}')" > "$record"
    mv -f "$record" "$CADDY_BIN.naivepanel"
  fi
  ok "定制 Caddy 已覆盖官方二进制 $CADDY_BIN（原版备份于 ${CADDY_BIN}.official）"

  # 锁定官方包，防止 apt 升级把定制二进制覆盖回去（caddy 若为二进制自装、非 apt 包则跳过）；清理旧方案的 drop-in（如有）
  apt-mark hold caddy >/dev/null 2>&1 || warn "apt-mark hold 失败（caddy 可能不是 apt 包），请自行确保持续使用定制二进制"
  rm -f /etc/systemd/system/caddy.service.d/naivepanel.conf
  systemctl daemon-reload >/dev/null 2>&1 || true
  ok "caddy.service 沿用官方 unit，二进制已是定制版（apt-mark hold 已锁定官方包）"
fi

# ---------- 6. 部署面板 ----------
# Release 下载和后续配置编辑共用临时目录，退出时自动清理。


install_release_binary() {
  local tag="${NAIVEPANEL_RELEASE_TAG:-}" latest_url asset base_url release_dir archive checksum archive_listing binary_version staged_bin
  if [[ -z "$tag" ]]; then
    latest_url="$(curl --proto '=https' -fsSL --retry 3 --retry-delay 2 -o /dev/null -w '%{url_effective}' \
      "https://github.com/kinmeic/NaivePanel/releases/latest")" \
      || die "无法查询 GitHub 最新 Release（请检查网络或设置 NAIVEPANEL_RELEASE_TAG）"
    [[ "$latest_url" =~ ^https://github\.com/kinmeic/NaivePanel/releases/tag/(v[0-9]+\.[0-9]+\.[0-9]+([.-][A-Za-z0-9][A-Za-z0-9.-]*)?)$ ]] \
      || die "无法从 GitHub 最新 Release 地址解析版本号: $latest_url"
    tag="${BASH_REMATCH[1]}"
  fi
  [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([.-][A-Za-z0-9][A-Za-z0-9.-]*)?$ ]] \
    || die "Release tag 格式无效: $tag"

  asset="naivepanel-linux-${ARCH}.tar.gz"
  base_url="https://github.com/kinmeic/NaivePanel/releases/download/${tag}"
  release_dir="${INSTALL_TMP_DIR}/release"
  mkdir -p "$release_dir"
  archive="${release_dir}/${asset}"

  info "下载 NaivePanel ${tag} 预编译包 (${ARCH})..."
  curl --proto '=https' -fsSL --retry 3 --retry-delay 2 "${base_url}/${asset}" -o "$archive" \
    || die "Release 预编译包下载失败: ${asset}"
  curl --proto '=https' -fsSL --retry 3 --retry-delay 2 "${base_url}/SHA256SUMS" -o "${release_dir}/SHA256SUMS" \
    || die "Release SHA256SUMS 下载失败"
  checksum="$(awk -v asset="$asset" '$2 == asset || $2 == "*" asset { print $1 }' "${release_dir}/SHA256SUMS")"
  [[ "$checksum" =~ ^[a-fA-F0-9]{64}$ ]] || die "SHA256SUMS 中缺少 ${asset} 的唯一有效校验值"
  printf '%s  %s\n' "$checksum" "$archive" | sha256sum -c - \
    || die "Release 预编译包 SHA256 校验失败"

  archive_listing="${release_dir}/archive.list"
  tar -tvzf "$archive" > "$archive_listing" \
    || die "Release 预编译包无法读取"
  [[ "$(wc -l < "$archive_listing")" -eq 1 \
    && "$(cut -c1 "$archive_listing")" == "-" \
    && "$(awk '{print $NF}' "$archive_listing")" == "naivepanel" ]] \
    || die "Release 压缩包内容异常（只接受 naivepanel 单一普通文件）"
  tar -xzf "$archive" -C "$release_dir" \
    || die "Release 预编译包解压失败"
  [[ -f "${release_dir}/naivepanel" && ! -L "${release_dir}/naivepanel" ]] \
    || die "Release 压缩包中没有 naivepanel 普通文件"
  chmod 0755 "${release_dir}/naivepanel"
  binary_version="$("${release_dir}/naivepanel" version 2>/dev/null)" \
    || die "Release 面板二进制自检失败"
  [[ "$binary_version" == "naivepanel ${tag}" ]] \
    || die "Release 面板版本自检不匹配：期望 naivepanel ${tag}，实际 ${binary_version}"

  staged_bin="$(mktemp "${PANEL_BIN}.tmp.XXXXXX")" \
    || die "无法在 ${PANEL_BIN} 所在目录创建临时安装文件"
  install -m 0755 "${release_dir}/naivepanel" "$staged_bin"
  mv -f "$staged_bin" "$PANEL_BIN"
  ok "已安装 GitHub Release 面板: ${binary_version}（SHA256 校验通过）"
}

if [[ "$PANEL_INSTALL_METHOD" == "source" ]]; then
  if [[ -f "${SCRIPT_DIR}/go.mod" ]]; then
    info "从源码构建面板..."
    (cd "$SCRIPT_DIR" && go build -trimpath -ldflags="-s -w -X main.version=$(date +%Y%m%d)" -o "$PANEL_BIN" ./cmd/naivepanel)
  else
    die "未找到面板源码（请在 NaivePanel 仓库根目录运行脚本，或选择下载 GitHub Release）"
  fi
  ok "面板二进制: $PANEL_BIN"
else
  install_release_binary
fi

# ---------- 7. 生成面板配置 ----------
mkdir -p "$PANEL_CONFIG_DIR" "$CADDY_SITES_DIR"
chmod 700 "$PANEL_CONFIG_DIR"
PASS_HASH="$(printf '%s\n' "$ADMIN_PASS" | "$PANEL_BIN" hash-password 2>/dev/null)"
unset ADMIN_PASS ADMIN_PASS2
# 面板 HTTPS 门禁共享密钥：Caddy 反代注入 header_up，面板拒绝无此头的请求。
# 重跑安装时沿用现有值，避免已存在的面板路由因 token 轮换而失效。
EXISTING_PROXY_TOKEN=""
if [[ -f "$PANEL_CONFIG" ]]; then
  EXISTING_PROXY_TOKEN="$(sed -n "s/^proxy_token:[[:space:]]*['\"]\?//p" "$PANEL_CONFIG" | head -n1 | sed "s/['\"].*$//")"
fi
if [[ "$EXISTING_PROXY_TOKEN" =~ ^[a-fA-F0-9]{48}$ ]]; then
  PROXY_TOKEN="$EXISTING_PROXY_TOKEN"
else
  PROXY_TOKEN="$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')"
fi

# If the panel host already has a site block, preserve it and prepare the
# merged block for raw_mode so a later panel Apply keeps the operator's routes.
PANEL_SITE_SOURCE=""
PANEL_SITE_RAW_FILE=""
PANEL_SITE_MERGED_FILE=""
if [[ -f "$CADDYFILE" ]]; then
  PANEL_SITE_RAW_FILE="$INSTALL_TMP_DIR/site.raw"
  PANEL_SITE_MERGED_FILE="$INSTALL_TMP_DIR/Caddyfile.merged"
  if caddy_site_block "$CADDYFILE" "$DOMAIN" "$INSTALL_TMP_DIR/site.original"; then
    PANEL_SITE_SOURCE="$CADDYFILE"
    caddy_add_panel_route "$CADDYFILE" "$PANEL_SITE_MERGED_FILE" "$DOMAIN" "$BASE_PATH" "$PROXY_TOKEN" \
      || die "在 $CADDYFILE 中找到了 $DOMAIN，但没有唯一的 route 区块，无法安全插入面板反代配置"
    caddy_site_block "$PANEL_SITE_MERGED_FILE" "$DOMAIN" "$PANEL_SITE_RAW_FILE" \
      || die "无法从合并后的 $CADDYFILE 读取 $DOMAIN 站点块"
    info "检测到现有 $DOMAIN 站点，将只在其 route 区块中插入面板反代配置"
  else
    PANEL_SITE_RAW_FILE=""
    PANEL_SITE_MERGED_FILE=""
  fi
fi

if [[ -n "$PANEL_SITE_RAW_FILE" ]]; then
  SITE_CONFIG_YAML="$(cat <<EOF
    raw_mode: true
    raw: |
$(sed 's/^/      /' "$PANEL_SITE_RAW_FILE")
EOF
)"
else
  SITE_CONFIG_YAML="$(cat <<EOF
    forward_proxy:
      enabled: false
      accounts: []
    web:
      type: static
      root: /var/www/$DOMAIN
EOF
)"
fi

if [[ -f "$PANEL_CONFIG" ]]; then
  warn "面板配置已存在，备份为 ${PANEL_CONFIG}.bak.$(date +%s)"
  cp "$PANEL_CONFIG" "${PANEL_CONFIG}.bak.$(date +%s)"
fi
cat > "$PANEL_CONFIG" <<EOF
listen: 127.0.0.1:9000
domain: $DOMAIN
base_path: $BASE_PATH
admin_user: $ADMIN_USER
admin_pass_hash: '$PASS_HASH'
totp_enabled: false
host_site: $DOMAIN
session_ttl_hours: 12
proxy_token: '$PROXY_TOKEN'
caddy:
  bin: $CADDY_BIN
  main_file: /etc/caddy/Caddyfile
  sites_dir: $CADDY_SITES_DIR
bypasscore:
  socks_port: 1080
  bin_path: /usr/local/bin/bypasscore
  config_path: /etc/bypasscore/config.json
  control_sock: /run/bypasscore/control.sock
  work_dir: /etc/bypasscore
geo:
  dir: /etc/bypasscore
backup_dir: $PANEL_CONFIG_DIR/backups
sites:
  - domain: $DOMAIN
$SITE_CONFIG_YAML
EOF
chmod 600 "$PANEL_CONFIG"
ok "面板配置: $PANEL_CONFIG"

mkdir -p "/var/www/$DOMAIN"
cat > "/var/www/$DOMAIN/index.html" <<EOF
<!DOCTYPE html><html><head><meta charset="utf-8"><title>Welcome</title></head>
<body><h1>It works.</h1></body></html>
EOF

# ---------- 8. systemd 服务 ----------
# 服务单元内容由二进制内置（naivepanel install），此处仅注册并设为开机启动；
# 首次启动留到 Caddy 配置渲染完成后统一 restart。
"$PANEL_BIN" install -config "$PANEL_CONFIG" -bin "$PANEL_BIN" -start=false

# ---------- 9. 渲染初始 Caddy 配置并启动 ----------
info "生成初始 Caddy 配置..."
# 主配置处理策略：
#   - 文件不存在 / 只有空白：直接写 NaivePanel 骨架；
#   - 已是 NaivePanel 布局（上次安装留下的）：保留，下方只做增量补齐；
#   - apt 刚装的官方包自带示例配置（:80 提供 /usr/share/caddy，未承载业务）：可安全替换；
#   - 机器上本来就在跑的配置（含跳过编译的情形）：默认只增量修改 + 备份，绝不覆盖。
CADDYFILE_BAK=""
CADDYFILE_ORIGINALLY_EXISTED=0
[[ -e "$CADDYFILE" ]] && CADDYFILE_ORIGINALLY_EXISTED=1
write_caddyfile_skeleton() {
  cat > "$CADDYFILE" <<EOF
{
	email admin@$DOMAIN
	order forward_proxy before file_server
}

import $CADDY_SITES_DIR/*.caddy
EOF
}
backup_caddyfile() {
  CADDYFILE_BAK="${CADDYFILE}.bak.$(date +%Y%m%d%H%M%S)"
  cp -a "$CADDYFILE" "$CADDYFILE_BAK"
}
# 官方 deb 包自带的示例配置只有这一句注释 + :80 静态站，没有真实业务
is_stock_caddyfile() {
  grep -q 'Caddyfile for Caddy web server' "$CADDYFILE" 2>/dev/null \
    && grep -q 'root \* /usr/share/caddy' "$CADDYFILE" 2>/dev/null
}

if [[ ! -e "$CADDYFILE" ]] || ! grep -qE '[^[:space:]]' "$CADDYFILE"; then
  # 文件不存在或只有空白：直接写骨架
  write_caddyfile_skeleton
elif [[ -n "$PANEL_SITE_SOURCE" ]]; then
  # A matching host site must be kept so the panel route can be merged into it.
  backup_caddyfile
  ok "保留现有 $DOMAIN 站点及其他配置（备份 $CADDYFILE_BAK）"
elif is_stock_caddyfile && [[ "$CADDY_DECISION" != "skip" ]]; then
  # 未改动过的官方示例配置：替换成骨架，无需询问
  backup_caddyfile
  write_caddyfile_skeleton
  ok "已用 NaivePanel 骨架替换官方示例配置（备份 $CADDYFILE_BAK）"
elif grep -qE 'order\s+forward_proxy' "$CADDYFILE" \
  || grep -qE "import\s+${CADDY_SITES_DIR}/\*\.caddy" "$CADDYFILE"; then
  # NaivePanel 布局（可能是上次安装留下的）：保留，只做增量补齐
  backup_caddyfile
  ok "沿用现有 NaivePanel 主配置（备份 $CADDYFILE_BAK），下方只做增量补齐"
else
  # 机器上本来就在跑的配置：默认只增量修改，绝不覆盖
  backup_caddyfile
  warn "检测到已有的、非 NaivePanel 生成的 $CADDYFILE，已备份为 $CADDYFILE_BAK"
  echo "  1) 保留现有配置，仅追加 import / order（推荐，已有站点继续服务）"
  echo "  2) 替换为 NaivePanel 骨架（现有内容只留在备份里）"
  read -rp "请选择 [1]: " CADDYFILE_DECISION
  if [[ "${CADDYFILE_DECISION:-1}" == "2" ]]; then
    write_caddyfile_skeleton
    warn "主配置已替换为 NaivePanel 骨架，原配置见 $CADDYFILE_BAK"
  fi
fi

# 主配置里没有 import 我们的片段目录时，追加一行（只加不改）
if grep -qE "^\s*import\b.*sites/\*\.caddy\s*$" "$CADDYFILE"; then
  ok "主配置已导入站点片段目录"
else
  [[ "$CADDY_DECISION" == "skip" ]] && warn "现有主配置没有导入 ${CADDY_SITES_DIR}/*.caddy，追加一行"
  # 补换行，避免与文件末尾的既有内容粘在同一行
  [[ -z "$(tail -c1 "$CADDYFILE")" ]] || echo >>"$CADDYFILE"
  printf '\nimport %s/*.caddy\n' "$CADDY_SITES_DIR" >>"$CADDYFILE"
fi

# 全局块里缺少 forward_proxy 指令顺序声明时补一条（已有任何 order forward_proxy 则不动）
if ! grep -qE "^\s*order\s+forward_proxy\b" "$CADDYFILE"; then
  if grep -qE '^\{\s*$' "$CADDYFILE"; then
    # 有全局块：在块首行后插入，保持 tab 缩进（与面板渲染一致）
    sed -i '0,/^{[[:space:]]*$/s//{\n\torder forward_proxy before file_server/' "$CADDYFILE"
    ok "已在全局块补 order forward_proxy before file_server"
  else
    # 没有全局块：在文件开头新增一个最小全局块（纯增量，不影响既有站点块）
    printf '{\n\torder forward_proxy before file_server\n}\n\n' | cat - "$CADDYFILE" >"${CADDYFILE}.tmp" \
      && mv "${CADDYFILE}.tmp" "$CADDYFILE"
    ok "已在文件开头新增全局块并声明 order forward_proxy before file_server"
  fi
fi

# 同名站点片段已存在时先备份，避免覆盖运营者或上一次安装的配置
SNIPPET="${CADDY_SITES_DIR}/${DOMAIN}.caddy"
SNIPPET_BAK=""
if [[ -f "$SNIPPET" ]]; then
  SNIPPET_BAK="${SNIPPET}.bak.$(date +%Y%m%d%H%M%S)"
  cp -a "$SNIPPET" "$SNIPPET_BAK"
fi

PANEL_SITE_TARGET="$SNIPPET"
if [[ "$PANEL_SITE_SOURCE" == "$CADDYFILE" ]]; then
  # Insert only the panel route inside the existing site's route block.
  caddy_add_panel_route "$CADDYFILE" "$INSTALL_TMP_DIR/Caddyfile.merged" "$DOMAIN" "$BASE_PATH" "$PROXY_TOKEN" \
    || die "无法在 $CADDYFILE 的 $DOMAIN route 区块中插入面板反代配置"
  cat "$INSTALL_TMP_DIR/Caddyfile.merged" > "$CADDYFILE"
  PANEL_SITE_TARGET="$CADDYFILE"
  # A previous failed install may have left a second host block in the import
  # directory. It is backed up above and removed because the main block owns it.
  rm -f "$SNIPPET"
  ok "已将 NaivePanel 反代配置插入 $DOMAIN 的现有 route 区块"
else
  cat > "$SNIPPET" <<EOF
$DOMAIN {
	handle $BASE_PATH/* {
		reverse_proxy 127.0.0.1:9000 {
			header_up X-NaivePanel-Key $PROXY_TOKEN
		}
	}
	redir $BASE_PATH $BASE_PATH/ 308

	root * /var/www/$DOMAIN
	encode gzip zstd
	file_server
}
EOF
fi
chmod 644 "$CADDYFILE"
chmod 755 "$CADDY_SITES_DIR"

# 站点片段权限要和 caddy 服务进程的运行身份匹配（Debian/Ubuntu 官方 unit 是 User=caddy）：
# 0600 root:root 会让 caddy 在 import 时 permission denied 直接启动失败，
# 而下面以 root 跑的 validate 却依然通过，所以这里显式给 root:caddy 0640。
CADDY_SVC_USER="$(systemctl show caddy -p User --value 2>/dev/null || true)"
if [[ "$PANEL_SITE_TARGET" == "$CADDYFILE" ]]; then
  chmod 644 "$PANEL_SITE_TARGET"
elif [[ -z "$CADDY_SVC_USER" || "$CADDY_SVC_USER" == "root" ]]; then
  chmod 644 "$SNIPPET"
else
  chown root:"$CADDY_SVC_USER" "$SNIPPET" 2>/dev/null \
    && chmod 640 "$SNIPPET" \
    || chmod 644 "$SNIPPET"
fi
ok "站点配置权限: $(stat -c '%U:%G %a' "$PANEL_SITE_TARGET")（caddy 服务用户: ${CADDY_SVC_USER:-root}）"

# 关键：以 caddy 服务用户身份再校验一次。root 能读不代表 caddy 能读，
# 只以 root 校验会漏掉权限问题，直到 systemd 启动失败才暴露。
validate_as_caddy_user() {
  local user="${CADDY_SVC_USER:-root}"
  [[ "$user" == "root" ]] && return 0
  command -v runuser >/dev/null || command -v su >/dev/null || return 0
  if command -v runuser >/dev/null; then
    runuser -u "$user" -- "$CADDY_BIN" validate --config "$CADDYFILE" --adapter caddyfile
  else
    su -s /bin/sh "$user" -c "'$CADDY_BIN' validate --config '$CADDYFILE' --adapter caddyfile"
  fi
}

restore_caddy_files_after_validation_failure() {
  if [[ -n "${CADDYFILE_BAK:-}" && -f "$CADDYFILE_BAK" ]]; then
    cp -a "$CADDYFILE_BAK" "$CADDYFILE"
  elif [[ "${CADDYFILE_ORIGINALLY_EXISTED:-0}" -eq 0 ]]; then
    rm -f "$CADDYFILE"
  fi
  # The old canonical snippet is intentionally left backed up, not restored,
  # when its domain was moved into the existing main-file site block.
  if [[ "$PANEL_SITE_SOURCE" != "$CADDYFILE" ]]; then
    if [[ -n "${SNIPPET_BAK:-}" && -f "$SNIPPET_BAK" ]]; then
      cp -a "$SNIPPET_BAK" "$SNIPPET"
    elif [[ "$PANEL_SITE_TARGET" == "$SNIPPET" ]]; then
      rm -f "$SNIPPET"
    fi
  fi
}

if ! "$CADDY_BIN" validate --config "$CADDYFILE" --adapter caddyfile; then
  restore_caddy_files_after_validation_failure
  die "初始 Caddy 配置校验失败，已恢复安装前主配置；请检查 $CADDYFILE 与 $PANEL_SITE_TARGET"
fi
if ! validate_as_caddy_user; then
  restore_caddy_files_after_validation_failure
  die "以 caddy 服务用户（${CADDY_SVC_USER}）校验失败，已恢复安装前配置；检查 $CADDY_SITES_DIR 下片段/目录权限"
fi

# 先 reload：跳过编译时 Caddy 正在对外服务，reload 不中断现有连接；不可用再 restart 兜底
if ! systemctl reload caddy 2>/dev/null; then
  systemctl restart caddy
fi
systemctl restart naivepanel
sleep 2
if ! systemctl is-active --quiet caddy; then
  journalctl -u caddy --no-pager -n 20 || true
  # 回退到安装前的配置，避免面板装好了却把在跑的站点搞挂
  if [[ -n "${CADDYFILE_BAK:-}" && -f "$CADDYFILE_BAK" ]]; then
    warn "回退主配置到安装前版本: $CADDYFILE_BAK"
    cp -a "$CADDYFILE_BAK" "$CADDYFILE"
  fi
  if [[ "$PANEL_SITE_SOURCE" != "$CADDYFILE" && -n "${SNIPPET_BAK:-}" && -f "$SNIPPET_BAK" ]]; then
    warn "回退站点片段到安装前版本: $SNIPPET_BAK"
    cp -a "$SNIPPET_BAK" "$SNIPPET"
  fi
  if systemctl restart caddy 2>/dev/null; then
    die "新配置导致 caddy 启动失败，已回退到安装前配置并恢复服务"
  fi
  die "caddy 启动失败且回退未恢复服务: journalctl -xeu caddy"
fi
systemctl is-active --quiet naivepanel || die "naivepanel 启动失败: journalctl -u naivepanel"

# ---------- 10. 清理临时 swap ----------
if [[ "$SWAP_CREATED" -eq 1 ]]; then
  read -rp "编译用的临时 swap 已完成使命，是否删除？[Y/n]: " DEL_SWAP
  if [[ "${DEL_SWAP:-Y}" =~ ^[Yy]$ ]]; then
    swapoff /swapfile.naivepanel && rm -f /swapfile.naivepanel
    ok "临时 swap 已删除"
  fi
fi

# ---------- 完成 ----------
echo
echo "=================================================="
ok "NaivePanel 安装完成！"
echo
echo "  面板地址: ${GREEN}https://${DOMAIN}${BASE_PATH}/${NC}"
echo "  账号:     $ADMIN_USER"
echo "  密码:     （安装时输入的密码）"
echo
warn "面板路径只显示这一次，请立即保存！"
warn "建议登录后立刻到「设置」启用 MFA 两步验证。"
echo "=================================================="
