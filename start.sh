#!/bin/bash
# The single entry point. One command brings the whole runtime up:
#
#   ./start.sh                 normal run; starts the client stack when needed
#   ./start.sh -qr              publish the login page (closes itself after login)
#   ./start.sh -uin 12345       bind an account
#   ./start.sh -logs            follow the running daemon's log (starts nothing)
#
# Injection model (Linux):
#   - Single launch path: LD_PRELOAD=bin/breeze-linux-<arch>.so — ONE .so with
#     goq statically embedded (mirrors the Windows single DLL). goq's Go runtime
#     does NOT auto-start at load (its .init_array is renamed at build time); the
#     proxy catches wrapper.node via an interposed dlopen(), waits out login,
#     then manually boots the Go runtime and goq post-login.
#   - One artifact total. No gdb/attach path, no separate goq core.
#   - If a QQ process is already running without the bridge, start.sh restarts
#     it under preload rather than attaching.
set -u
cd "$(dirname "$0")" || exit 1
ROOT="$PWD"

# ---- locate the binary -------------------------------------------------
BIN=""
for candidate in "$ROOT/bin/obrtd" "$ROOT/obrtd" "$ROOT/build/obrtd" "$ROOT/build/obrtd.exe"; do
  if [ -x "$candidate" ]; then BIN="$candidate"; break; fi
done
if [ -z "$BIN" ]; then
  echo "no obrtd binary found; looked in bin/ and build/" >&2
  exit 1
fi
CONFIG="$ROOT/obrt.json"
if [ ! -f "$CONFIG" ]; then
  echo "config not found at $CONFIG" >&2
  exit 1
fi

# ---- operator arguments ------------------------------------------------
QR_FLAG=""
PASS=""
LOGS_FLAG=""
for arg in "$@"; do
  case "$arg" in
    -qr|--qr) QR_FLAG="-qr" ;;
    -logs|--logs) LOGS_FLAG="1" ;;
  esac
  PASS="$PASS $arg"
done

# -logs is a read-only convenience: it attaches to the daemon that is already
# running and must not start, stop or reconfigure anything.
if [ -n "$LOGS_FLAG" ]; then
  LOGFILE="$PWD/data/obrtd.log"
  if [ ! -f "$LOGFILE" ]; then
    echo "no log at $LOGFILE; is the daemon running under this directory?" >&2
    exit 1
  fi
  if ! pgrep -x obrtd >/dev/null 2>&1; then
    echo "warning: obrtd is not running; showing the existing log" >&2
  fi
  trap 'exit 0' INT TERM
  printf '%s\n' '========== 最近 200 行历史日志 =========='
  tail -n 200 "$LOGFILE"
  printf '%s\n' '========== 以下为实时日志 =========='
  exec tail -n 0 -F "$LOGFILE"
fi

QQ_BIN="${QQ_BIN:-/opt/QQ/qq}"
case "$(uname -m)" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) ARCH="amd64" ;;
esac
find_first() {
  for candidate in "$@"; do
    if [ -f "$candidate" ]; then printf '%s\n' "$candidate"; return 0; fi
  done
  return 1
}
# Single .so (goq statically embedded, Go runtime boots post-login); this is the
# default launch path.
PROXY_SO=$(find_first \
  "$ROOT/bin/breeze-linux-$ARCH.so" "$ROOT/breeze-linux-$ARCH.so" \
  "$ROOT/bin/breeze.so" "$ROOT/breeze.so" || true)
PROFILE="${BF_PROFILE:-$ROOT/.runtime}"
BF_LOG_FILE="$PROFILE/breeze.log"

kill_daemon() {
  local pid args
  for pid in $(pgrep -x obrtd 2>/dev/null || true) $(pgrep -x obrtd-linux 2>/dev/null || true); do
    [ -r "/proc/$pid/cmdline" ] || continue
    args=$(tr '\000' ' ' <"/proc/$pid/cmdline" 2>/dev/null || true)
    case "$args" in
      *"-config $CONFIG"*) kill "$pid" 2>/dev/null || true ;;
    esac
  done
}

start_daemon() {
  setsid --fork "$BIN" -config "$CONFIG" -log-level info $PASS \
    >/dev/null 2>&1 </dev/null
}

client_pid() {
  pgrep -f "^$QQ_BIN" | head -1
}

client_running() {
  pgrep -f "^$QQ_BIN" >/dev/null 2>&1
}

# True when the running client already has a BreezeFlow bridge mapped.
# Checks the mapped path, not an env guess.
bridge_loaded() {
  local pid="$1"
  [ -n "${pid:-}" ] || return 1
  [ -r "/proc/$pid/maps" ] || return 1
  [ -n "$PROXY_SO" ] && grep -qF "$PROXY_SO" "/proc/$pid/maps" 2>/dev/null
}

# A display that answers is a real desktop; no virtual screen is needed there.
desktop_ready() {
  [ -n "${DISPLAY:-}" ] || return 1
  command -v xdpyinfo >/dev/null 2>&1 || return 1
  xdpyinfo >/dev/null 2>&1
}

ensure_display() {
  if desktop_ready; then
    echo "  display: using the desktop ($DISPLAY), virtual screen skipped"
    return 0
  fi
  echo "  display: no usable desktop, starting Xvfb :99"
  mkdir -p "$PROFILE"
  pgrep -x Xvfb >/dev/null || {
    setsid --fork Xvfb :99 -screen 0 1280x900x24 >"$PROFILE/xvfb.log" 2>&1 </dev/null
    sleep 2
  }
  export DISPLAY=:99
}

wait_render() {
  for _ in $(seq 1 30); do
    sleep 2
    WID=$(xwininfo -root -tree 2>/dev/null | awk '/"QQ"/{print $1; exit}')
    if [ -n "${WID:-}" ]; then
      xdotool windowmap "$WID" 2>/dev/null
      xdotool windowraise "$WID" 2>/dev/null
      sleep 5
      echo "  window: $WID"
      return 0
    fi
  done
  echo "  window never appeared; see $PROFILE/qq.log" >&2
  return 1
}

log_count() {
  if [ -f "$1" ]; then wc -l <"$1" | tr -d ' '; else echo 0; fi
}

# wait_log_after FILE BASELINE_LINES PATTERN SECONDS: succeeds only when a line
# appended after the baseline contains PATTERN. Used to verify real injection.
wait_log_after() {
  local file="$1" base="$2" pat="$3" secs="$4" i
  for i in $(seq 1 "$secs"); do
    sleep 1
    if [ -f "$file" ] && [ "$(log_count "$file")" -gt "$base" ]; then
      if tail -n +"$((base + 1))" "$file" | grep -qF "$pat"; then
        return 0
      fi
    fi
  done
  return 1
}

# Env shared by any client process (HOME/profile/DISPLAY stay unchanged so the
# existing login ticket in the profile is reused).
client_env() {
  ensure_display
  export HOME="$PROFILE"
  export LIBGL_ALWAYS_SOFTWARE=1
  export BF_LOG="$BF_LOG_FILE"
  # goq dials BF_GOQ_SOCK at goq_boot; obrtd must listen before that.
  export BF_GOQ_SOCK="${BF_GOQ_SOCK:-/tmp/breezeflow-goq.sock}"
}

# Default launch path: LD_PRELOAD the single .so (goq embedded). The
# Chromium/QQ flags stay exactly as before; only the injection env changes.
launch_preload() {
  if [ -z "$PROXY_SO" ]; then
    echo "  preload module missing (looked for bin/breeze-linux-$ARCH.so)" >&2
    return 1
  fi
  export LD_PRELOAD="$PROXY_SO"
  setsid --fork "$QQ_BIN" --no-sandbox --disable-gpu --in-process-gpu \
    --disable-gpu-compositing --disable-dev-shm-usage \
    --user-data-dir="$PROFILE/.config/QQ" >"$PROFILE/qq.log" 2>&1 </dev/null
  unset LD_PRELOAD
  wait_render
}

# ---- main --------------------------------------------------------------
echo "============================================"
echo " BreezeFlow - protocol interop runtime"
echo "============================================"

if client_running; then
  QPID=$(client_pid)
  if bridge_loaded "$QPID"; then
    echo "  client: already running with the bridge (pid $QPID), reusing it"
    kill_daemon; sleep 2
    start_daemon
  else
    echo "  client: running without the proxy bridge (pid $QPID)"
    kill_daemon; sleep 2
    start_daemon
    echo "  restart: relaunching the client under preload"
    pkill -x qq 2>/dev/null
    sleep 3
    client_env
    launch_preload || exit 1
  fi
else
  if [ ! -x "$QQ_BIN" ]; then
    echo "  client: no client at $QQ_BIN, running the protocol side only"
    kill_daemon; sleep 2
    start_daemon
  else
    echo "[1/3] stopping leftovers"
    pkill -x qq 2>/dev/null
    kill_daemon
    sleep 3

    echo "[2/3] display"
    client_env

    echo "[3/3] client + daemon"
    start_daemon
    sleep 10
    launch_preload || exit 1
  fi
fi

# ---- report ------------------------------------------------------------
echo
for i in $(seq 1 40); do
  sleep 2
  # The bridge call port now requires an auth token; probe the OneBot HTTP
  # endpoint instead, which has no token and proves the daemon is serving.
  if curl -s -m 3 -X POST http://127.0.0.1:3000/ \
      -H 'content-type: application/json' -d '{"action":"get_login_info","params":{}}' | grep -q retcode; then
    echo "READY"
    echo "  WebUI  http://127.0.0.1:9420"
    if [ -n "$QR_FLAG" ]; then
      echo "  QR     http://127.0.0.1:3011/   (closes itself after login)"
    else
      echo "  QR     off; rerun with -qr to publish a login code"
    fi
    exit 0
  fi
done

echo "FAILED: the daemon did not answer on 3000" >&2
echo "  see $ROOT/data/obrtd.log and $PROFILE/qq.log" >&2
exit 1
