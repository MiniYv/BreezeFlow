#!/bin/bash
set -Eeuo pipefail

SCRIPT_NAME=${0##*/}
ERR_LINE=0
trap 'ERR_LINE=$LINENO; printf "\\033[91m  [x] %s:%s 执行失败\\033[0m\\n" "$SCRIPT_NAME" "$ERR_LINE" >&2' ERR

BL=$'\033[96m'
YL=$'\033[93m'
RD=$'\033[91m'
GR=$'\033[92m'
NC=$'\033[0m'

BASE=${BASE:-https://bf.loyan.me}
# Leave PKG_VER empty to resolve the server's latest release; set it to pin a version.
PKG_VER=${PKG_VER:-}
# QQ 官方同时提供 deb / rpm / AppImage：三者同目录并存，且可直连分段下载。
# x86_64 使用 x86_64/amd64；ARM64 使用 arm64。URL 需要 QQ UrlSign 签名，不能裸猜地址。
# QQ_DEPLOY_SCRIPT_VERSION is printed in status output so a remote script update is visible.
QQ_DEPLOY_SCRIPT_VERSION=2026.12.04.1
QQ_VER=3.2.36-55123
QQ_BASE=https://qqdl.gtimg.cn/qqfile/QQNT/9.9.38/beta/c5991759
# 旧的安装器路径只提供 deb，保留为兜底。
QQ_TAG=3.2.35_261103
QQ_LEGACY_BASE=https://qqdl.gtimg.cn/qqfile/QQNTV2/9.9.37/release/816b3c79
# 额外镜像根（可选）与完整直链覆盖（可选）。
QQ_MIRROR_EXTRA=${QQ_MIRROR_EXTRA:-}
QQ_URL=${QQ_URL:-}
ROOT=/opt/breezeflow
ASTROOT=/opt/astrbot
ASTPORT=6199

# Copy a staged source tree while preserving operator-owned state. A manifest
# limits stale-file deletion to paths this script installed in a prior run.
sync_managed_tree() {
  local stage="$1" root="$2" manifest="$3" mode="$4"
  local next="${manifest}.next.$$" old="${manifest}.old.$$" rel dest
  : >"$next"
  while IFS= read -r rel; do
    [ -n "$rel" ] || continue
    case "$rel" in /*|../*|*/../*|*/..) die "不安全的归档路径：$rel" ;; esac
    case "$mode:$rel" in
      bf:data|bf:data/*|bf:obrt.json.*|bf:.runtime|bf:.runtime/*) continue ;;
      bf:obrt.json)
        if [ -e "$root/obrt.json" ]; then continue; fi
        ;;
      astrbot:data|astrbot:data/*|astrbot:config|astrbot:config/*|astrbot:.venv|astrbot:.venv/*|astrbot:logs|astrbot:logs/*|astrbot:*.db|astrbot:*.db-*) continue ;;
    esac
    dest="$root/$rel"
    mkdir -p "$(dirname "$dest")"
    cp -a "$stage/$rel" "$dest"
    printf '%s\n' "$rel" >>"$next"
  done < <(cd "$stage" && find . -type f -printf '%P\n' | LC_ALL=C sort)

  if [ -f "$manifest" ]; then
    cp -f "$manifest" "$old"
    while IFS= read -r rel; do
      [ -n "$rel" ] || continue
      if ! grep -Fqx -- "$rel" "$next"; then
            case "$mode:$rel" in
          bf:data|bf:data/*|bf:obrt.json|bf:obrt.json.*|bf:.runtime|bf:.runtime/*|astrbot:data|astrbot:data/*|astrbot:config|astrbot:config/*|astrbot:.venv|astrbot:.venv/*|astrbot:logs|astrbot:logs/*|astrbot:*.db|astrbot:*.db-*) continue ;;
        esac
        case "$rel" in /*|../*|*/../*|*/..) die "manifest 含不安全路径：$rel" ;; esac
        rm -f -- "$root/$rel"
      fi
    done <"$old"
    rm -f "$old"
  fi
  mv -f "$next" "$manifest"
}

total_count() {
  local raw count
  if ! raw=$(curl -fsS -m 5 "${BASE}/api/count"); then
    warn "部署计数服务不可用"
    printf '?'
    return 0
  fi
  if ! count=$(python3 -c 'import json,sys; d=json.load(sys.stdin); v=d.get("total"); print(int(v) if isinstance(v,(int,str)) and str(v).isdigit() else "?")' <<<"$raw"); then
    warn "部署计数响应不是有效 JSON"
    printf '?'
    return 0
  fi
  printf '%s' "$count"
}

bump_count() {
  curl -fsS -m 5 -X POST "${BASE}/api/count" >/dev/null || warn "部署计数上报失败，继续部署"
}

systemd_available() {
  have systemctl && [ -d /run/systemd/system ]
}

say() { printf '%s%s%s\n' "$BL" "$*" "$NC"; }
ok()  { printf '%s  [ok] %s%s\n' "$GR" "$*" "$NC"; }
warn(){ printf '%s  [!] %s%s\n' "$YL" "$*" "$NC"; }
die() { printf '%s  [x] %s%s\n' "$RD" "$*" "$NC"; exit 1; }

need_root() {
  [ "$(id -u)" = "0" ] || die "请用 root 运行（sudo 后重试）"
}

pkg_family() {
  if [ -f /etc/debian_version ]; then echo deb
  elif [ -f /etc/redhat-release ] || [ -f /etc/system-release ]; then echo rpm
  elif [ -f /etc/arch-release ]; then echo arch
  elif [ -f /etc/alpine-release ]; then echo alpine
  else echo unknown
  fi
}

pkg_install() {
  local fam="$1"; shift
  case "$fam" in
    deb) apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y "$@" ;;
    rpm) (command -v dnf >/dev/null && dnf install -y "$@") || yum install -y "$@" ;;
    arch) pacman -Sy --noconfirm "$@" ;;
    alpine) apk add "$@" ;;
    *) die "无法识别的发行版，请手动安装：$*" ;;
  esac
}

have() { command -v "$1" >/dev/null 2>&1; }

pkg_install_tolerant() {
  local fam="$1"; shift
  local p failed=0 failed_pkgs=""
  for p in "$@"; do
    say "安装依赖：$p"
    case "$fam" in
      deb) DEBIAN_FRONTEND=noninteractive apt-get install -y "$p" || { failed=1; failed_pkgs+=" $p"; } ;;
      rpm) if command -v dnf >/dev/null 2>&1; then
             dnf install -y "$p" || { failed=1; failed_pkgs+=" $p"; }
           elif command -v yum >/dev/null 2>&1; then
             yum install -y "$p" || { failed=1; failed_pkgs+=" $p"; }
           else
             warn "没有 dnf/yum，无法安装 $p"; failed=1; failed_pkgs+=" $p"
           fi ;;
      arch) pacman -S --noconfirm --needed "$p" || { failed=1; failed_pkgs+=" $p"; } ;;
      alpine) apk add "$p" || { failed=1; failed_pkgs+=" $p"; } ;;
      *) warn "不支持的包管理器：$fam"; failed=1; failed_pkgs+=" $p" ;;
    esac
  done
  [ "$failed" -eq 0 ] || warn "失败的依赖包：$failed_pkgs"
  return "$failed"
}

deps_for_family() {
  case "$1" in
    deb)    printf '%s' "curl tar unzip ffmpeg gdb x11-utils xvfb x11vnc websockify novnc xdotool" ;;
    rpm)    printf '%s' "curl tar unzip ffmpeg gdb xorg-x11-utils xorg-x11-server-Xvfb x11vnc python3-websockify novnc xdotool" ;;
    arch)   printf '%s' "curl tar unzip ffmpeg gdb xorg-x11-utils xorg-server-xvfb x11vnc python-websockify novnc xdotool" ;;
    alpine) printf '%s' "curl tar unzip ffmpeg gdb xvfb x11vnc xdotool" ;;
    *)      printf '%s' "" ;;
  esac
}

ensure_deps() {
  local fam; fam=$(pkg_family)
  local ready=1 c
  for c in curl tar unzip ffmpeg gdb xdpyinfo Xvfb x11vnc xdotool; do
    have "$c" || ready=0
  done
  if [ "$ready" -eq 1 ]; then ok "依赖已齐备"; return; fi
  local pkgs; pkgs=$(deps_for_family "$fam")
  if [ -z "$pkgs" ]; then
    die "无法识别的发行版，请手动安装：curl tar unzip ffmpeg gdb xvfb x11vnc websockify xdotool"
  fi
  case "$fam" in
    deb) DEBIAN_FRONTEND=noninteractive apt-get update -qq || die "apt-get update 失败" ;;
    arch) pacman -Sy --noconfirm || die "pacman 数据库更新失败" ;;
  esac
  say "安装依赖（${fam}）：$pkgs"
  pkg_install_tolerant "$fam" $pkgs || die "关键依赖安装失败：$pkgs"
  for c in curl tar ffmpeg Xvfb; do have "$c" || die "缺少必要依赖：$c"; done
  ok "依赖处理完成"
}

sign_qq_url() {
  local u="$1" cookie_file="/tmp/bfcj.$$" ck response signed
  if ! curl -fsS -c "$cookie_file" -o /dev/null "https://im.qq.com/index/"; then
    warn "QQ 签名服务 cookie 初始化失败"
    rm -f "$cookie_file"
    return 1
  fi
  ck=$(awk '/tgw_l7_route/{print $7}' "$cookie_file" | tail -1)
  rm -f "$cookie_file"
  local hdr=(-H "Content-Type: application/json" -H "Origin: https://im.qq.com" -H "Referer: https://im.qq.com/index/" -H 'x-oidb: {"uint32_command":"0x9b8e","uint32_service_type":1}')
  [ -n "$ck" ] && hdr+=(-H "Cookie: tgw_l7_route=${ck}")
  if ! response=$(curl -fsS -m 20 -X POST "https://im.qq.com/http2rpc/gotrpc/noauth/trpc.qqntv2.urlsign.UrlSign/GetSign" "${hdr[@]}" -d "{\"url\":\"${u}\"}"); then
    warn "QQ UrlSign 请求失败"
    return 1
  fi
  if ! signed=$(python3 -c 'import json,sys; print(json.load(sys.stdin).get("data",{}).get("url", ""))' <<<"$response"); then
    warn "QQ UrlSign 响应不是有效 JSON"
    return 1
  fi
  [ -n "$signed" ] || { warn "QQ UrlSign 没有返回签名地址"; return 1; }
  printf '%s' "$signed"
}

qq_format() {
  case "$(pkg_family)" in
    deb) printf 'deb' ;;
    rpm) printf 'rpm' ;;
    *)   printf 'appimage' ;;
  esac
}

qq_arch() {
  local fmt="$1" machine
  machine=$(uname -m)
  case "$machine:$fmt" in
    x86_64:deb|amd64:deb) printf 'amd64' ;;
    x86_64:*|amd64:*) printf 'x86_64' ;;
    aarch64:deb|arm64:deb) printf 'arm64' ;;
    aarch64:rpm|arm64:rpm) printf 'aarch64' ;;
    aarch64:*|arm64:*) printf 'arm64' ;;
    *) die "QQ 不支持当前架构：$machine" ;;
  esac
}

qq_ext() {
  case "$1" in
    deb) printf 'deb' ;;
    rpm) printf 'rpm' ;;
    *)   printf 'AppImage' ;;
  esac
}

qq_runtime_deps() {
  case "$(pkg_family)" in
    deb)  printf '%s' "" ;; # apt resolves the deb's authoritative Depends metadata.
    rpm)  printf '%s' "gtk3 nss alsa-lib libXScrnSaver libnotify mesa-libgbm libXcomposite libXdamage libXrandr at-spi2-atk cups-libs" ;;
    arch) printf '%s' "gtk3 nss alsa-lib libxss libnotify mesa libxcomposite libxdamage libxrandr at-spi2-atk cups" ;;
    *)    printf '%s' "" ;;
  esac
}

# qq_candidates 依次打印值得尝试的地址：官方同目录 → 项目镜像 → 旧安装器（仅 deb）。
qq_candidates() {
  local fmt="$1" ext arch name
  ext=$(qq_ext "$fmt"); arch=$(qq_arch "$fmt")
  name="linuxqq_${QQ_VER}_${arch}.${ext}"
  printf '%s\n' "${QQ_BASE}/${name}"
  printf '%s\n' "${BASE}/releases/qq/${name}"
  [ -n "$QQ_MIRROR_EXTRA" ] && printf '%s\n' "${QQ_MIRROR_EXTRA}/${name}"
  if [ "$fmt" = "deb" ]; then
    name="QQ_${QQ_TAG}_amd64_01.deb"
    printf '%s\n' "${QQ_LEGACY_BASE}/${name}"
    printf '%s\n' "${BASE}/releases/qq/${name}"
  fi
}

# qq_fetch 先裸取；被拒绝时再用 urlsign 换签名重试一次。
qq_fetch() {
  local url="$1" out="$2" signed
  if curl -fL --retry 3 --retry-all-errors --retry-delay 2 -m 1800 -o "$out" "$url"; then return 0; fi
  case "$url" in
    https://qqdl.gtimg.cn/*)
      if ! signed=$(sign_qq_url "$url"); then warn "QQ 官方直链签名失败：$url"; return 1; fi
      if curl -fL --retry 3 --retry-all-errors --retry-delay 2 -m 1800 -o "$out" "$signed"; then return 0; fi
      warn "QQ 签名下载失败：$url"
      return 1
      ;;
    *) warn "下载源失败：$url"; return 1 ;;
  esac
}

# qq_validate 挡掉错误页和半截文件：按各格式的魔数和小文件下限判断。
qq_validate() {
  local f="$1" fmt="$2" size magic
  [ -f "$f" ] || return 1
  size=$(stat -c%s "$f" 2>/dev/null || printf 0)
  [ "$size" -gt 20000000 ] || return 1
  magic=$(head -c 4 "$f" | od -An -tx1 | tr -d ' \n')
  case "$fmt" in
    deb) [ "$(head -c 7 "$f")" = '!<arch>' ] ;;
    rpm) [ "$magic" = "edabeedb" ] ;;
    *)   [ "$magic" = "7f454c46" ] ;;
  esac
}

QQ_FILE=""
qq_download() {
  local fmt="$1" url
  # 同一行里 ${fmt} 还没赋值就展开，会被 set -u 判为未定义，故分两行。
  local out="/tmp/bfdl/QQ.${fmt}"
  QQ_FILE=""
  mkdir -p /tmp/bfdl
  if [ -n "$QQ_URL" ]; then
    say "自定义地址：$QQ_URL"
    rm -f "$out"
    if qq_fetch "$QQ_URL" "$out" && qq_validate "$out" "$fmt"; then QQ_FILE="$out"; return 0; fi
    warn "自定义地址不可用，回退镜像列表"
  fi
  while IFS= read -r url; do
    [ -n "$url" ] || continue
    rm -f "$out"
    if qq_fetch "$url" "$out" && qq_validate "$out" "$fmt"; then
      ok "已获取：$url"
      QQ_FILE="$out"
      return 0
    fi
    warn "不可用：$url"
  done < <(qq_candidates "$fmt")
  return 1
}

qq_install_deb() {
  local f="$1" log=/tmp/bf-qq-install.log rc
  # Let apt resolve the package's Depends against this distro and architecture.
  if DEBIAN_FRONTEND=noninteractive apt-get install -y --no-remove "$f" 2>&1 | tee "$log"; then
    return 0
  else
    rc=${PIPESTATUS[0]}
  fi
  warn "apt 无法解析或安装 QQ deb 依赖，退出码 $rc；完整日志：$log"
  return "$rc"
}

qq_install_rpm() {
  local f="$1"
  if have dnf; then
    dnf install -y "$f" 2>&1 | tee /tmp/bf-qq-install.log
  elif have yum; then
    yum install -y "$f" 2>&1 | tee /tmp/bf-qq-install.log
  else
    rpm -Uvh --replacepkgs "$f" 2>&1 | tee /tmp/bf-qq-install.log
  fi
}

# AppImage 用 --appimage-extract 解包而不是挂载：服务器通常没有 FUSE，
# 解开后的目录结构与 deb 安装一致（/opt/QQ/qq + resources），start.sh 直接可用。
qq_install_appimage() {
  local f="$1" tmp=/tmp/bf-qqimg-$$ root bin stage=/opt/QQ.stage-$$ backup=/opt/QQ.previous-$$
  mkdir -p "$tmp"
  chmod +x "$f"
  ( cd "$tmp" && "$f" --appimage-extract ) || { rm -rf "$tmp"; return 1; }
  root="$tmp/squashfs-root"
  [ -d "$root" ] || { rm -rf "$tmp"; return 1; }
  mkdir -p "$stage"
  cp -a "$root"/. "$stage"/ || { rm -rf "$tmp" "$stage"; return 1; }
  if [ -f "$stage/qq" ] && [ ! -x "$stage/qq" ]; then chmod +x "$stage/qq" || { rm -rf "$tmp" "$stage"; return 1; }; fi
  if [ ! -x "$stage/qq" ]; then
    if [ -x "$stage/AppRun" ]; then
      ln -sf AppRun "$stage/qq"
    else
      bin=$(find "$stage" -maxdepth 1 -type f -size +10M -print -quit)
      [ -n "$bin" ] && ln -sf "$(basename "$bin")" "$stage/qq"
    fi
  fi
  [ -x "$stage/qq" ] || { rm -rf "$tmp" "$stage"; return 1; }
  if [ -e /opt/QQ ]; then mv /opt/QQ "$backup"; fi
  if ! mv "$stage" /opt/QQ; then
    [ -e "$backup" ] && mv "$backup" /opt/QQ
    rm -rf "$tmp" "$stage"
    return 1
  fi
  rm -rf "$tmp"
  [ ! -e "$backup" ] || warn "旧 QQ 文件保留在 $backup（确认新版正常后可手动清理）"
  [ -x /opt/QQ/qq ]
}

qq_ready() { [ -x /opt/QQ/qq ]; }

ensure_qq() {
  if qq_ready; then
    ok "QQ 客户端已安装"
    return
  fi
  local fam; fam=$(pkg_family)
  if [ "$fam" = "deb" ] && dpkg -s linuxqq >/dev/null 2>&1; then
    warn "检测到 QQ 包已安装但 /opt/QQ/qq 不存在；不自动删除，请手动修复或设置 QQ_URL"
  fi
  local fmt; fmt=$(qq_format)
  if [ "$fmt" = "appimage" ] && [ -f /etc/alpine-release ]; then
    die "Alpine 是 musl libc，QQ 的 AppImage 需要 glibc；请换 deb/rpm 发行版或 Arch"
  fi
  say "QQ 包格式：${fmt}（架构 $(qq_arch "$fmt")）"
  qq_download "$fmt" || die "QQ 客户端下载失败：上面的地址全部不可用（可用 QQ_URL 指定直链）"
  local rt; rt=$(qq_runtime_deps)
  if [ -n "$rt" ]; then
    say "补齐 QQ 运行库"
    pkg_install_tolerant "$fam" $rt || die "QQ 运行库安装失败，未替换现有 QQ"
  fi
  say "安装 QQ（${fmt}）"
  case "$fmt" in
    deb)      qq_install_deb "$QQ_FILE" ;;
    rpm)      qq_install_rpm "$QQ_FILE" ;;
    appimage) qq_install_appimage "$QQ_FILE" ;;
  esac
  if ! qq_ready; then
    local miss
    miss=$(ldd /opt/QQ/qq 2>/dev/null | awk '/not found/{print $1}' | sort -u | tr '\n' ' ')
    [ -n "$miss" ] && warn "缺少运行库：$miss"
    [ -f /tmp/bf-qq-install.log ] && tail -15 /tmp/bf-qq-install.log | sed 's/^/    /'
    die "QQ 安装后校验未通过（/opt/QQ/qq 缺失）"
  fi
  ok "QQ 客户端安装完成（${fmt}）"
}

bf_arch() {
  case "$(uname -m)" in
    x86_64|amd64) printf 'amd64' ;;
    aarch64|arm64) printf 'arm64' ;;
    *) die "不支持的 Linux 架构：$(uname -m)（仅支持 amd64/aarch64）" ;;
  esac
}

resolve_latest_version() {
  [ -n "$PKG_VER" ] && return 0
  PKG_VER=$(curl -fsSL --retry 3 --retry-all-errors "${BASE}/releases/latest/version" | tr -d '[:space:]') \
    || die "无法解析最新版，请设置 PKG_VER=0.3.19 后重试"
  [ -n "$PKG_VER" ] || die "服务器返回空版本号"
}

version_gt() {
  python3 - "$1" "$2" <<'PY'
import re,sys

def parts(v):
    m=re.match(r"^v?(\d+(?:\.\d+)*)(?:[-+].*)?$", v)
    if not m: raise SystemExit(2)
    return tuple(int(x) for x in m.group(1).split('.'))
try:
    a,b=parts(sys.argv[1]),parts(sys.argv[2])
except SystemExit:
    raise
n=max(len(a),len(b)); a=a+(0,)*(n-len(a)); b=b+(0,)*(n-len(b))
sys.exit(0 if a>b else 1)
PY
}

prevent_bf_downgrade() {
  [ -x "$ROOT/bin/obrtd" ] || return 0
  [ "${ALLOW_DOWNGRADE:-0}" = "1" ] && { warn "ALLOW_DOWNGRADE=1：允许 BreezeFlow 降级"; return 0; }
  local current
  current=$("$ROOT/bin/obrtd" -version 2>/dev/null | tr -d '[:space:]') || return 0
  if version_gt "$current" "$PKG_VER"; then
    die "本地 BreezeFlow $current 高于目标 $PKG_VER；拒绝降级（确认后设置 ALLOW_DOWNGRADE=1）"
  fi
}

ensure_bf() {
  resolve_latest_version
  local arch; arch=$(bf_arch)
  local install_action="安装"
  if [ -x "$ROOT/bin/obrtd" ]; then install_action="更新"; fi
  BF_ACTION="$install_action"
  prevent_bf_downgrade
  say "${install_action} BreezeFlow ${PKG_VER}（linux-${arch}）"
  mkdir -p /tmp/bfdl
  local tgz="breezeflow-${PKG_VER}-linux-${arch}.tar.gz"
  local archive="/tmp/bfdl/${tgz}"
  if [ ! -s "$archive" ] || ! tar tzf "$archive" >/dev/null 2>&1 || tar tzf "$archive" | grep -Eq '(^/|(^|/)\.\.(\/|$))'; then
    rm -f "$archive"
    curl -fL --retry 5 --retry-all-errors --retry-delay 2 \
      -o "$archive" "${BASE}/releases/${tgz}" || die "BreezeFlow 下载失败"
    tar tzf "$archive" >/dev/null 2>&1 || die "BreezeFlow 包校验失败，请稍后重试"
  fi
  local stage="/tmp/bfdl/breezeflow-stage-$$"
  rm -rf "$stage"
  mkdir -p "$stage"
  tar xzf "$archive" -C "$stage" --strip-components=1 || die "BreezeFlow 解压失败"
  [ -x "$stage/bin/obrtd" ] || die "BreezeFlow 包缺少 bin/obrtd：$tgz"
  [ -f "$stage/obrt.json" ] || die "BreezeFlow 发布包缺少 obrt.json：$tgz"
  python3 -c 'import json,sys; json.load(open(sys.argv[1],encoding="utf-8-sig"))' "$stage/obrt.json" || die "发布包中的 obrt.json 无效：$tgz"
  mkdir -p "$ROOT"
  local same=0
  if [ -x "$ROOT/bin/obrtd" ] && [ -f "$ROOT/bin/breeze.so" ] && [ -f "$ROOT/start.sh" ] && [ -f "$ROOT/obrt.json" ]; then
    if [ "$(sha256sum "$ROOT/bin/obrtd" | awk '{print $1}')" = "$(sha256sum "$stage/bin/obrtd" | awk '{print $1}')" ] && \
       [ "$(sha256sum "$ROOT/bin/breeze.so" | awk '{print $1}')" = "$(sha256sum "$stage/bin/breeze.so" | awk '{print $1}')" ] && \
       [ "$(sha256sum "$ROOT/start.sh" | awk '{print $1}')" = "$(sha256sum "$stage/start.sh" | awk '{print $1}')" ]; then
      same=1
    fi
  fi
  if [ "$same" -eq 1 ]; then
    rm -rf "$stage"
    say "BreezeFlow ${PKG_VER} 已是当前版本，无需更新"
    return 0
  fi
  sync_managed_tree "$stage" "$ROOT" "$ROOT/.deploy-bf.manifest" bf
  cp -a "$stage/VERSION" "$ROOT/VERSION"
  [ -x "$ROOT/bin/obrtd" ] || die "BreezeFlow 安装后缺少 bin/obrtd"
  [ -f "$ROOT/start.sh" ] || die "BreezeFlow 安装后缺少 start.sh"
  chmod +x "$ROOT/start.sh" "$ROOT/bin/obrtd"
  rm -rf "$stage"
  say "BreezeFlow ${install_action}完成"
}

write_bf_service() {
  if ! have systemctl || [ ! -d /run/systemd/system ]; then
    return 0
  fi
  cat >/etc/systemd/system/breezeflow.service <<EOF
[Unit]
Description=BreezeFlow runtime
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=${ROOT}
ExecStart=${ROOT}/bin/obrtd -config ${ROOT}/obrt.json
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF
  systemctl daemon-reload || die "systemd daemon-reload 失败"
  systemctl enable breezeflow || die "systemd enable breezeflow 失败"
  ok "常驻服务已创建（开机自启，未启动）"
}

patch_bf_wsclient() {
  local cfg="${ROOT}/obrt.json" tmp="${ROOT}/.obrt.json.tmp.$$"
  [ -f "$cfg" ] || die "BreezeFlow 配置文件不存在：$cfg"
  if ! python3 - "$cfg" "$tmp" "$ASTPORT" <<'PY'
import json,sys
src,dst,port=sys.argv[1],sys.argv[2],sys.argv[3]
with open(src,encoding='utf-8-sig') as f:
    d=json.load(f)
for inst in d.get('instances',[]):
    ob=inst.setdefault('onebot',{})
    ob['messageFormat']='array'
    servers=ob.setdefault('servers',[])
    target='ws://127.0.0.1:%s/ws'%port
    hit=next((s for s in servers if isinstance(s,dict) and s.get('kind')=='ws-client' and s.get('id')=='ws-astrbot'),None)
    if hit is None:
        servers.append({'id':'ws-astrbot','kind':'ws-client','name':'astrbot','enabled':True,'target':target,'role':'Universal','path':'/','suffix':''})
    else:
        hit.update({'target':target,'enabled':True})
with open(dst,'w',encoding='utf-8') as f:
    json.dump(d,f,ensure_ascii=False,indent=2)
PY
  then
    rm -f "$tmp"
    die "无法解析或更新配置文件：$cfg（原文件未改动）"
  fi
  if ! mv -f "$tmp" "$cfg"; then
    rm -f "$tmp"
    die "无法原子替换配置文件：$cfg（原文件保留）"
  fi
}

deploy_bf() {
  need_root
  say "==== 部署 BreezeFlow（脚本 ${QQ_DEPLOY_SCRIPT_VERSION}） ===="
  if grep -qi microsoft /proc/version 2>/dev/null; then
    warn "检测到 WSL 环境：QQ 客户端无法在 WSL 中渲染窗口（crashpad socket 不兼容）"
    warn "脚本可以继续验证配置，但真正运行请换真实 Linux 服务器"
  fi
  ensure_deps
  ensure_qq
  ensure_bf
  write_bf_service
  patch_bf_wsclient
  bump_count
  echo
  ok "部署完成。下一步：菜单 4 扫码登录（如需配 AI 先走菜单 3）"
}

astrbot_latest() {
  curl -fsS -m 15 "https://api.github.com/repos/AstrBotDevs/AstrBot/releases/latest" 2>/dev/null \
    | grep -oE '"tag_name": *"[^"]*"' | head -1 | cut -d'"' -f4
}

ensure_uv() {
  export PATH="$HOME/.local/bin:/usr/local/bin:$PATH"
  UV_BIN=""
  if [ -x "$HOME/.local/bin/uv" ]; then
    UV_BIN="$HOME/.local/bin/uv"
  elif have uv; then
    UV_BIN="$(command -v uv)"
  else
    say "安装 uv"
    curl -fsSL https://astral.sh/uv/install.sh | sh
    export PATH="$HOME/.local/bin:/usr/local/bin:$PATH"
    if [ -x "$HOME/.local/bin/uv" ]; then
      UV_BIN="$HOME/.local/bin/uv"
    elif have uv; then
      UV_BIN="$(command -v uv)"
    fi
  fi
  if [ -n "$UV_BIN" ]; then ok "uv: ${UV_BIN}"; else warn "uv 不可用，AstrBot 将无法启动"; fi
}

python_ok() {
  have python3 || return 1
  python3 -c 'import sys;sys.exit(0 if sys.version_info>=(3,10) else 1)' 2>/dev/null
}

ensure_python() {
  if python_ok; then ok "系统 Python 版本合格，跳过安装"; return; fi
  say "安装 Python 3"
  local fam; fam=$(pkg_family)
  case "$fam" in
    deb) pkg_install deb python3 python3-venv python3-pip ;;
    rpm) pkg_install rpm python3 python3-pip ;;
    arch) pkg_install arch python python-pip ;;
    *) pkg_install "$fam" python3 python3-pip ;;
  esac
}

read_secret() {
  local prompt="$1" out="" ch
  printf '%s' "$prompt"
  while IFS= read -r -s -n1 ch; do
    if [ -z "$ch" ]; then break; fi
    if [ "$ch" = $'\177' ] || [ "$ch" = $'\b' ]; then
      if [ -n "$out" ]; then out="${out%?}"; printf '\b \b'; fi
    else
      out="${out}${ch}"; printf '*'
    fi
  done
  printf '\n'
  SECRET="$out"
}

configure_ai() {
  need_root
  local cfg="$ASTROOT/data/cmd_config.json"
  if [ ! -f "$cfg" ]; then
    warn "还没部署 AstrBot，请先执行菜单 2"
    return
  fi
  echo "  1  OpenAI 兼容（DeepSeek / Moonshot / 通义 / OneAPI 都选这个）"
  echo "  2  Google Gemini"
  echo "  3  Anthropic"
  printf '%s请选择模型提供商: %s' "$BL" "$NC"
  read -r kind
  local ptype provider api_base default_model
  case "$kind" in
    2) ptype=googlegenai_chat_completion; provider=google; api_base=https://generativelanguage.googleapis.com/; default_model=gemini-2.0-flash ;;
    3) ptype=anthropic_chat_completion; provider=anthropic; api_base=https://api.anthropic.com; default_model=claude-sonnet-4-20250514 ;;
    *) ptype=openai_chat_completion; provider=openai; api_base=https://api.openai.com/v1; default_model=gpt-4o-mini ;;
  esac
  printf '%sAPI Base [回车用 %s]: %s' "$BL" "$api_base" "$NC"
  read -r ab
  [ -n "$ab" ] && api_base="$ab"
  printf '%s模型名 [回车用 %s]: %s' "$BL" "$default_model" "$NC"
  read -r model
  [ -n "$model" ] || model="$default_model"
  read_secret "请输入 API Key（输入时显示星号）: "
  local key="$SECRET"
  [ -n "$key" ] || die "API Key 不能为空"
  python3 - "$cfg" "$ptype" "$provider" "$api_base" "$key" "$model" <<'PY'
import json,sys
p,ptype,prov,base,key,model=sys.argv[1:7]
d=json.load(open(p,encoding='utf-8-sig'))
arr=d.setdefault('provider',[])
hit=None
for x in arr:
    if isinstance(x,dict) and x.get('id')==prov:
        hit=x;break
if hit is None:
    hit={'id':prov}
    arr.append(hit)
hit.update({'provider':prov,'type':ptype,'provider_type':'chat_completion','enable':True,
            'key':[key],'api_base':base,'timeout':120,'proxy':'','custom_headers':{},
            'model':model})
json.dump(d,open(p,'w',encoding='utf-8'),ensure_ascii=False,indent=2)
print('  provider=%s model=%s base=%s'%(prov,model,base))
PY
  ok "AI 模型已写入配置"
  if have systemctl && [ -d /run/systemd/system ]; then
    systemctl restart astrbot || die "AstrBot 重启失败"
    ok "AstrBot 已重启，配置生效"
  else
    warn "当前系统没有 systemd；配置已写入，请手动重启 AstrBot"
  fi
}

stop_astrbot_process() {
  local pid cwd
  local pids=()
  while IFS= read -r pid; do
    [ -n "$pid" ] || continue
    [ "$pid" = "$$" ] && continue
    cwd=$(readlink "/proc/${pid}/cwd" 2>/dev/null) || continue
    [ "$cwd" = "$ASTROOT" ] && pids+=("$pid")
  done < <(pgrep -f '[m]ain.py' || true)
  [ "${#pids[@]}" -gt 0 ] || return 0
  for pid in "${pids[@]}"; do kill -TERM "$pid" || warn "无法向 AstrBot PID $pid 发送 TERM"; done
  for _ in $(seq 1 20); do
    local alive=0
    for pid in "${pids[@]}"; do kill -0 "$pid" 2>/dev/null && alive=1; done
    [ "$alive" -eq 0 ] && return 0
    sleep 1
  done
  warn "AstrBot 进程未在 20 秒内退出；不发送 SIGKILL，停止更新以保护运行环境"
  return 1
}

configure_astrbot() {
  local cfg="$ASTROOT/data/cmd_config.json"
  if [ ! -f "$cfg" ] && [ -n "$UV_BIN" ]; then
    say "首次启动 AstrBot 以生成配置文件"
    ( cd "$ASTROOT" && setsid --fork "$UV_BIN" run main.py >/dev/null 2>&1 </dev/null )
    local i
    for i in $(seq 1 30); do
      [ -f "$cfg" ] && break
      sleep 2
    done
    stop_astrbot_process
  fi
  if [ -f "$cfg" ]; then
    python3 - "$cfg" "$ASTPORT" <<'PY'
import json,sys
p,port=sys.argv[1],sys.argv[2]
d=json.load(open(p,encoding='utf-8-sig'))
plats=d.setdefault('platform',[])
hit=None
for x in plats:
    if isinstance(x,dict) and x.get('type')=='aiocqhttp':
        hit=x;break
if hit is None:
    plats.append({'id':'default','type':'aiocqhttp','enable':True,
                  'ws_reverse_host':'0.0.0.0','ws_reverse_port':int(port),'ws_reverse_token':''})
else:
    hit['enable']=True
    hit['ws_reverse_host']='0.0.0.0'
    hit['ws_reverse_port']=int(port)
json.dump(d,open(p,'w',encoding='utf-8'),ensure_ascii=False,indent=2)
PY
    if python3 - "$cfg" <<'PY'
import json,sys
d=json.load(open(sys.argv[1],encoding='utf-8-sig'))
plats=d.get('platform') or []
sys.exit(0 if any(isinstance(x,dict) and x.get('type')=='aiocqhttp' for x in plats) else 1)
PY
    then
      ok "已写入 AstrBot OneBot 配置（WS 服务端 :${ASTPORT}/ws）"
    else
      warn "配置写入后又被覆盖，请在 AstrBot 面板添加 WS 服务端 :${ASTPORT}/ws"
    fi
  else
    warn "未能生成 AstrBot 配置，首次启动后请在面板手动添加 WS 服务端 :${ASTPORT}/ws"
  fi
}

deploy_astrbot() {
  need_root
  say "==== 部署 AstrBot ===="
  ensure_python
  ensure_uv
  local tag; tag=$(astrbot_latest) || warn "无法获取 AstrBot 最新版本，停止更新以保护现有安装"
  [ -n "$tag" ] || die "无法确定 AstrBot 版本，未修改现有目录"
  say "下载 AstrBot ${tag}"
  mkdir -p /tmp/bfdl
  local archive="/tmp/bfdl/astrbot-${tag}.tar.gz" stage="/tmp/bfdl/astrbot-stage-$$"
  local url="https://github.com/AstrBotDevs/AstrBot/archive/refs/tags/${tag}.tar.gz"
  local download_ok=0
  if [ -s "$archive" ]; then
    say "继续下载 AstrBot（现有临时文件 $(du -h "$archive" | awk '{print $1}')）"
    if curl -fL --retry 2 --retry-all-errors --retry-delay 2 --connect-timeout 20 --max-time 900 \
        --speed-limit 10240 --speed-time 30 -C - -o "$archive" "$url"; then
      download_ok=1
    else
      warn "服务器不支持断点续传或续传失败，丢弃临时下载并改为完整下载"
      rm -f "$archive"
    fi
  fi
  if [ "$download_ok" -eq 0 ]; then
    curl -fL --retry 5 --retry-all-errors --retry-delay 2 --connect-timeout 20 --max-time 1800 \
      --speed-limit 10240 --speed-time 30 -o "$archive" "$url" || die "AstrBot 完整下载失败；现有安装未修改"
  fi
  [ -s "$archive" ] || die "AstrBot 下载结果为空；现有安装未修改"
  tar tzf "$archive" >/dev/null || die "AstrBot 压缩包校验失败，现有安装未修改"
  if tar tzf "$archive" | grep -Eq '(^/|(^|/)\.\.(/|$))'; then die "AstrBot 压缩包包含越界路径，现有安装未修改"; fi
  rm -rf "$stage"; mkdir -p "$stage"
  tar xzf "$archive" -C "$stage" --strip-components=1 || die "AstrBot 解压失败"
  [ -f "$stage/main.py" ] || die "AstrBot 包缺少 main.py，现有安装未修改"
  if systemd_available && systemctl list-unit-files --type=service --no-legend astrbot.service 2>/dev/null | grep -q '^astrbot\.service'; then
    systemctl stop astrbot || die "AstrBot 停止失败，未覆盖运行代码"
  else
    stop_astrbot_process
  fi
  mkdir -p "$ASTROOT"
  sync_managed_tree "$stage" "$ASTROOT" "$ASTROOT/.deploy-astrbot.manifest" astrbot
  rm -rf "$stage"
  [ -f "$ASTROOT/main.py" ] || die "AstrBot 更新后缺少 main.py"
  if [ -n "$UV_BIN" ]; then
    ( cd "$ASTROOT" && "$UV_BIN" sync ) || die "AstrBot 依赖同步失败，未启动新版本"
  fi
  configure_astrbot
  if systemd_available && systemctl list-unit-files --type=service --no-legend astrbot.service 2>/dev/null | grep -q '^astrbot\.service'; then
    cat >/etc/systemd/system/astrbot.service <<EOF
[Unit]
Description=AstrBot
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=${ASTROOT}
Environment=PATH=/root/.local/bin:/usr/local/bin:/usr/bin:/bin
ExecStart=${UV_BIN} run main.py
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload || die "systemd daemon-reload 失败"
    systemctl enable astrbot || die "systemd enable astrbot 失败"
    ok "AstrBot systemd 服务已启用，保留 data/ 和数据库"
  else
    warn "当前系统没有 systemd；AstrBot 文件和配置已更新，可手动启动"
  fi
  bump_count
  echo
  ok "AstrBot 已就位（配置和数据保留，未自动删除旧数据）"
  say "OneBot 已配置为 WS 服务端 :${ASTPORT}/ws，消息格式 array；启动后即可与 BreezeFlow 对接"
}

login_qr() {
  need_root
  case "$(uname -m)" in
    aarch64|arm64)
      die "ARM64 当前不支持 QQ 注入与扫码登录：PRoot 中 QQ Chromium 地址空间初始化失败，ARM64 native bridge 尚未验证"
      ;;
  esac
  [ -x "${ROOT}/start.sh" ] || die "还没部署 BreezeFlow，先执行菜单 1"
  local cfg="${ROOT}/obrt.json" tmp="${ROOT}/.obrt.json.tmp.$$" status ready=0 ip
  [ -f "$cfg" ] || die "配置文件不存在：$cfg"
  printf '%s请输入 QQ 号: %s' "$BL" "$NC"
  read -r uin
  uin=$(printf '%s' "$uin" | tr -cd '0-9')
  [ -n "$uin" ] || die "QQ 号无效"
  python3 - "$cfg" "$tmp" "$uin" <<'PY'
import json,sys
src,dst,uin=sys.argv[1:]
with open(src,encoding='utf-8-sig') as f: d=json.load(f)
for inst in d.get('instances',[]):
    ident=inst.setdefault('identity',{})
    ident['uin']=int(uin); ident['nickname']=''
with open(dst,'w',encoding='utf-8') as f: json.dump(d,f,ensure_ascii=False,indent=2)
PY
  mv -f "$tmp" "$cfg" || die "无法更新配置：$cfg"
  say "正在启动二维码服务"
  ( cd "$ROOT" && setsid --fork ./start.sh -qr >"$ROOT/data/qr-start.log" 2>&1 </dev/null ) || die "无法启动二维码进程"
  for _ in $(seq 1 30); do
    if status=$(curl -fsS -m 2 http://127.0.0.1:3011/qr/status 2>/dev/null); then
      if python3 -c 'import json,sys; d=json.load(sys.stdin); sys.exit(0 if d.get("ready") or d.get("loggedIn") else 1)' <<<"$status"; then ready=1; break; fi
    fi
    sleep 1
  done
  if [ "$ready" -ne 1 ]; then
    printf '  二维码服务启动失败；日志：%s\n' "$ROOT/data/qr-start.log" >&2
    tail -20 "$ROOT/data/qr-start.log" 2>/dev/null >&2 || true
    tail -20 "$ROOT/data/obrtd.log" 2>/dev/null >&2 || true
    return 1
  fi
  ip=$(hostname -I 2>/dev/null | awk '{print $1}')
  printf '  二维码地址：http://%s:3011/\n' "${ip:-127.0.0.1}"
  printf '  状态查询：http://%s:3011/qr/status\n' "${ip:-127.0.0.1}"
}

vnc_web_root() {
  for d in /usr/share/novnc /usr/share/webapps/novnc /usr/local/share/novnc; do
    [ -d "$d" ] && { printf '%s' "$d"; return; }
  done
  printf ''
}

start_websockify() {
  local root="$1"
  pkill -f "websockify.*${VNCPORT}" 2>/dev/null || true
  sleep 1
  local py ws
  py=$(command -v python3 || true)
  ws=$(command -v websockify || true)
  if [ -n "$py" ] && [ -n "$ws" ] && command -v systemd-run >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    systemctl stop bfnovnc >/dev/null 2>&1 || true
    systemctl reset-failed bfnovnc >/dev/null 2>&1 || true
    if systemd-run --unit=bfnovnc --property=Restart=always \
        "$py" "$ws" --web "$root" "$VNCPORT" 127.0.0.1:5900 >/dev/null 2>&1; then
      return 0
    fi
  fi
  if [ -n "$ws" ]; then
    setsid --fork "$ws" --web "$root" "$VNCPORT" 127.0.0.1:5900 >/tmp/bf-websockify.log 2>&1 </dev/null || return 1
    return 0
  fi
  return 1
}

vnc_up() {
  need_root
  say "==== 图形界面 ===="
  VNCPORT=6083
  if ! have Xvfb; then ensure_deps; fi
  if ! pgrep -x Xvfb >/dev/null; then
    setsid --fork Xvfb :99 -screen 0 1280x900x24 >/dev/null 2>&1 </dev/null
    sleep 2
    ok "Xvfb 已启动 (:99)"
  else
    ok "Xvfb 已在运行"
  fi
  local passfile="${ROOT}/data/vnc-passwd"
  local passtxt="${ROOT}/data/vnc-password.txt"
  if [ ! -f "$passfile" ]; then
    mkdir -p "${ROOT}/data"
    VNCPASS=$(python3 -c 'import secrets,string; print("".join(secrets.choice(string.ascii_letters+string.digits) for _ in range(8)))')
    x11vnc -storepasswd "$VNCPASS" "$passfile" >/dev/null 2>&1
    chmod 600 "$passfile" 2>/dev/null
    printf '%s\n' "$VNCPASS" > "$passtxt"
    chmod 600 "$passtxt" 2>/dev/null
  fi
  VNCPASS=$(cat "$passtxt" 2>/dev/null)
  if ! pgrep -x x11vnc >/dev/null; then
    setsid --fork x11vnc -display :99 -forever -shared -rfbauth "$passfile" -listen 127.0.0.1 -rfbport 5900 >/dev/null 2>&1 </dev/null
    sleep 2
    ok "x11vnc 已启动 (127.0.0.1:5900，需密码)"
  else
    ok "x11vnc 已在运行"
    pkill -x x11vnc >/dev/null 2>&1 || true
    sleep 1
    setsid --fork x11vnc -display :99 -forever -shared -rfbauth "$passfile" -listen 127.0.0.1 -rfbport 5900 >/dev/null 2>&1 </dev/null
    sleep 2
    ok "x11vnc 已按密码方式重启"
  fi
  local root
  root=$(vnc_web_root)
  if [ -z "$root" ]; then
    warn "找不到 noVNC 静态文件目录，页面可能打不开"
    root=/usr/share/novnc
  fi
  if start_websockify "$root"; then
    sleep 3
    if probe_port "$VNCPORT" "http://127.0.0.1:${VNCPORT}/vnc.html"; then
      ok "noVNC 已启动 (端口 ${VNCPORT})"
    else
      die "noVNC 启动失败，查看 /tmp/bf-websockify.log"
    fi
  else
    warn "websockify 不可用，请先安装：apt install -y websockify novnc"
  fi
  if [ -x "${ROOT}/start.sh" ] && ! pgrep -x obrtd >/dev/null; then
    ( cd "$ROOT" && setsid --fork ./start.sh >/dev/null 2>&1 </dev/null )
    ok "已同时拉起 BreezeFlow"
  fi
  echo
  if [ -n "$VNCPASS" ]; then
    say "VNC 访问密码： ${VNCPASS}   （保存在 ${passtxt}）"
  fi
  say "本机隧道： ssh -L ${VNCPORT}:127.0.0.1:${VNCPORT} root@你的服务器IP"
  say "然后浏览器打开： http://127.0.0.1:${VNCPORT}/vnc.html"
  warn "VNC 端口只绑回环，5900 不对外；网页需要上面的密码才能看到画面"
}

port_listening() {
  local port="$1" hex
  printf -v hex '%04X' "$port"
  awk -v p="$hex" 'NR>1 {split($2,a,":"); if (toupper(a[2])==p && $4=="0A") found=1} END {exit !found}' /proc/net/tcp /proc/net/tcp6 2>/dev/null
}

probe_port() {
  local port="$1" url="${2:-}"
  if [ -n "$url" ] && curl -fsS -m 2 "$url" >/dev/null 2>&1; then return 0; fi
  port_listening "$port"
}

show_status() {
  say "==== 运行状态 ===="
  if systemd_available; then
    for u in breezeflow astrbot bfcount; do
      if systemctl list-unit-files --type=service --no-legend "${u}.service" 2>/dev/null | grep -q "^${u}\.service"; then
        local active
        active=$(systemctl is-active "$u" 2>/dev/null) || active="unknown"
        printf '  %-12s %s\n' "$u" "$active"
      fi
    done
  fi
  echo
  local p url
  for p in 9420 3011 6083 6199 3000 3001; do
    url=""
    case "$p" in
      9420) url="http://127.0.0.1:9420/api/health" ;;
      6083) url="http://127.0.0.1:6083/vnc.html" ;;
      3000) url="http://127.0.0.1:3000/" ;;
    esac
    if probe_port "$p" "$url"; then
      printf '  %-6s listening\n' "$p"
    else
      printf '  %-6s -\n' "$p"
    fi
  done
  echo
  local info
  if info=$(curl -fsS -m 4 "http://127.0.0.1:3000/" -H 'content-type: application/json' \
      -d '{"action":"get_login_info","params":{}}'); then
    python3 -c 'import json,sys
try:
 d=json.load(sys.stdin).get("data") or {}
 print("  账号：%s (%s)"%(d.get("nickname") or "未登录", d.get("user_id") or "-"))
except (ValueError,TypeError): print("  账号：响应格式异常")' <<<"$info"
  else
    warn "协议端未响应（可能尚未登录）"
  fi
}

menu() {
  while true; do
    clear 2>/dev/null || true
    local n; n=$(total_count)
    printf '%s=============================================%s\n' "$BL" "$NC"
    printf '%s   BreezeFlow 部署助手 %s          已部署 %s 次%s\n' "$BL" "$QQ_DEPLOY_SCRIPT_VERSION" "${n:-?}" "$NC"
    printf '%s=============================================%s\n' "$BL" "$NC"
    printf '%s   1   部署 BreezeFlow%s\n' "$BL" "$NC"
    printf '%s   2   部署 AstrBot 并对接 BreezeFlow%s\n' "$BL" "$NC"
    printf '%s   3   配置 AI 模型（密钥+模型）%s\n' "$BL" "$NC"
    printf '%s   4   扫码登录%s\n' "$BL" "$NC"
    printf '%s   5   打开图形界面 (noVNC)%s\n' "$BL" "$NC"
    printf '%s   6   查看运行状态%s\n' "$BL" "$NC"
    printf '%s   7   退出%s\n' "$BL" "$NC"
    printf '%s---------------------------------------------%s\n' "$BL" "$NC"
    printf '%s   请输入序号: %s' "$BL" "$NC"
    read -r choice || exit 0
    case "$choice" in
      1) deploy_bf ;;
      2) deploy_astrbot ;;
      3) configure_ai ;;
      4) login_qr ;;
      5) vnc_up ;;
      6) show_status ;;
      7) say "再见"; exit 0 ;;
      *) warn "请输入 1-7" ;;
    esac
    echo
    printf '%s按回车返回菜单%s' "$BL" "$NC"
    read -r _ || exit 0
  done
}

[ "$(uname -s)" = "Linux" ] || die "此脚本仅支持 Linux"
[ "$(id -u)" = "0" ] || die "必须用 root 运行：sudo bash $0"
if [ ! -t 0 ] && ( : < /dev/tty ) 2>/dev/null; then exec < /dev/tty; fi
menu