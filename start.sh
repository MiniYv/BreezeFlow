#!/bin/bash
# The single entry point. One command brings the whole runtime up:
#
#   ./start.sh                 normal run; prefers lower-layer native MSF hook (LD_PRELOAD)
#   ./start.sh -qr             publish the login page (legacy N-API mode only)
#   ./start.sh -uin 12345      bind an account
#   ./start.sh -logs           follow the running daemon's log (starts nothing)
#
# Set BF_LEGACY_NAPI=1 to force the legacy upper-layer N-API / gdb path.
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
PROFILE="${BF_PROFILE:-$ROOT/.runtime}"
NATIVE_HOOK=""
for cand in "$ROOT/bin/qqhook-linux-x64.so" "$ROOT/native/prebuilt/linux-amd64/qqhook-linux-x64.so"; do
  if [ -f "$cand" ] && [ -f "$(dirname "$cand")/resident-next.so" ]; then
    NATIVE_HOOK="$cand"
    break
  fi
done
LEGACY_SO="$ROOT/bin/breeze.so"
[ -f "$LEGACY_SO" ] || LEGACY_SO="$ROOT/breeze.so"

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

client_running() {
  pgrep -f "^$QQ_BIN" >/dev/null 2>&1
}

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
    setsid --fork Xvfb :99 -screen 0 1280x900x24 -nolisten tcp >"$PROFILE/xvfb.log" 2>&1 </dev/null
    sleep 2
  }
  export DISPLAY=:99
}

find_live_mojo_sock() {
  local dir
  for dir in "${SNOWLUMA_HOOK_RUNTIME_DIR:-}" "${XDG_RUNTIME_DIR:-}" "/tmp/snowluma-$(id -u)"; do
    [ -n "$dir" ] && [ -d "$dir" ] || continue
    for s in "$dir"/mojo.*.control.sock; do
      [ -S "$s" ] && { echo "$s"; return 0; }
    done
  done
  return 1
}

# ---- main --------------------------------------------------------------
echo "============================================"
echo " BreezeFlow - protocol interop runtime"
echo "============================================"

if [ "${BF_LEGACY_NAPI:-0}" != "1" ] && [ -n "$NATIVE_HOOK" ]; then
  echo "  bridge: lower-layer native MSF hook (LD_PRELOAD, no gdb / no N-API JS)"
  case "$NATIVE_HOOK" in
    *" "*|*":"*)
      echo "error: install directory must not contain spaces or colons for LD_PRELOAD: $NATIVE_HOOK" >&2
      exit 1
      ;;
  esac

  RUNTIME_DIR="${SNOWLUMA_HOOK_RUNTIME_DIR:-${XDG_RUNTIME_DIR:-/tmp/snowluma-$(id -u)}}"
  mkdir -p "$RUNTIME_DIR" "$PROFILE"
  chmod 700 "$RUNTIME_DIR"
  export SNOWLUMA_HOOK_RUNTIME_DIR="$RUNTIME_DIR"

  if find_live_mojo_sock >/dev/null 2>&1; then
    echo "  client: reusing live native MSF hook socket"
    kill_daemon; sleep 1
    start_daemon
  elif [ ! -x "$QQ_BIN" ]; then
    echo "  client: no client at $QQ_BIN, running the protocol side only"
    kill_daemon; sleep 1
    start_daemon
  else
    echo "[1/3] preparing display"
    ensure_display
    kill_daemon; sleep 1

    echo "[2/3] launching QQ with LD_PRELOAD native MSF hook"
    if ! client_running; then
      LD_PRELOAD="$NATIVE_HOOK${LD_PRELOAD:+:$LD_PRELOAD}" \
        SNOWLUMA_HOOK_RUNTIME_DIR="$RUNTIME_DIR" \
        setsid --fork "$QQ_BIN" --no-sandbox --disable-gpu --disable-dev-shm-usage \
        >"$PROFILE/qq.log" 2>&1 </dev/null
    fi

    echo "[3/3] starting BreezeFlow daemon"
    start_daemon
  fi

  echo
  for _ in $(seq 1 30); do
    sleep 1
    if sock=$(find_live_mojo_sock); then
      echo "READY (native MSF socket: $sock)"
      echo "  WebUI       http://127.0.0.1:9420"
      echo "  OneBot HTTP http://127.0.0.1:3000"
      echo "  OneBot WS   ws://127.0.0.1:3001"
      echo "  Milky 1.0   http://127.0.0.1:3002/api/*  |  ws://127.0.0.1:3002/event"
      exit 0
    fi
  done
  echo "WARN: daemon started; waiting for QQ login / native MSF socket in $RUNTIME_DIR"
  echo "  WebUI       http://127.0.0.1:9420"
  echo "  Logs        ./start.sh -logs"
  exit 0
fi

# ---- legacy upper-layer N-API / gdb path -------------------------------
RPCDIR="$PROFILE/rpc"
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

inject_bridge() {
  [ -f "$LEGACY_SO" ] || { echo "  skip inject: $LEGACY_SO missing" >&2; return 1; }
  command -v gdb >/dev/null 2>&1 || { echo "  skip inject: gdb missing" >&2; return 1; }
  QPID=$(pgrep -f "^$QQ_BIN" | head -1)
  [ -n "${QPID:-}" ] || { echo "  skip inject: client pid unknown" >&2; return 1; }
  timeout 90 gdb -p "$QPID" -batch \
    -ex "set confirm off" \
    -ex "call (void*)dlopen(\"$LEGACY_SO\", 258)" \
    -ex "detach" -ex quit >"$PROFILE/gdb.log" 2>&1
  if grep -q detached "$PROFILE/gdb.log"; then
    echo "  injected into pid $QPID"
    return 0
  fi
  echo "  injection may have failed; see $PROFILE/gdb.log" >&2
  return 1
}

if client_running; then
  echo "  client: already running, reusing it"
  kill_daemon; sleep 2
  start_daemon
elif [ ! -x "$QQ_BIN" ]; then
  echo "  client: no client at $QQ_BIN, running the protocol side only"
  kill_daemon; sleep 2
  start_daemon
else
  echo "[1/4] stopping leftovers"
  pkill -x qq 2>/dev/null
  kill_daemon
  sleep 3

  echo "[2/4] display"
  ensure_display
  export HOME="$PROFILE"
  export LIBGL_ALWAYS_SOFTWARE=1
  export BF_LOG="$PROFILE/breeze.log"
  export BF_SESSION_ADDR=127.0.0.1:6700
  export BF_RPC_DIR="$RPCDIR"
  unset LD_PRELOAD
  mkdir -p "$RPCDIR"

  echo "[3/4] client + daemon"
  start_daemon
  sleep 10
  setsid --fork "$QQ_BIN" --no-sandbox --disable-gpu --in-process-gpu \
    --disable-gpu-compositing --disable-dev-shm-usage \
    --user-data-dir="$PROFILE/.config/QQ" >"$PROFILE/qq.log" 2>&1 </dev/null
  wait_render || exit 1
  inject_bridge || exit 1

  echo "[4/4] reconnecting the daemon to the injected session"
  kill_daemon; sleep 3
  start_daemon
fi

echo
for _ in $(seq 1 40); do
  sleep 2
  if curl -s -m 3 -X POST http://127.0.0.1:30011/call \
      -H 'content-type: application/json' -d '{"name":"status","args":[]}' | grep -q hasSession; then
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

echo "FAILED: the bridge did not answer on 30011" >&2
echo "  see $ROOT/data/obrtd.log and $PROFILE/qq.log" >&2
exit 1
