#!/bin/bash
# The single entry point. One command brings the whole runtime up:
#
#   ./start.sh                 normal run; starts the client stack when needed
#   ./start.sh -qr              publish the login page (closes itself after login)
#   ./start.sh -uin 12345       bind an account
#   ./start.sh -logs            follow the running daemon's log (starts nothing)
#
# Why it is not a thin wrapper around the binary: on a headless Linux box the
# client must be started, given a virtual display, allowed to render, and only
# then injected. Doing that by hand is where every earlier failure came from.
# On a desktop Linux the display step is skipped; on Windows this script is not
# used at all.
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
SO="$ROOT/bin/breeze.so"
[ -f "$SO" ] || SO="$ROOT/breeze.so"
PROFILE="${BF_PROFILE:-$ROOT/.runtime}"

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

inject_bridge() {
  [ -f "$SO" ] || { echo "  skip inject: $SO missing" >&2; return 1; }
  command -v gdb >/dev/null 2>&1 || { echo "  skip inject: gdb missing" >&2; return 1; }
  QPID=$(pgrep -f "^$QQ_BIN" | head -1)
  [ -n "${QPID:-}" ] || { echo "  skip inject: client pid unknown" >&2; return 1; }
  # dlopen after the client has rendered: loading earlier leaves the realm without
  # a napi environment, and loading via LD_PRELOAD blanks the window outright.
  timeout 90 gdb -p "$QPID" -batch \
    -ex "set confirm off" \
    -ex "call (void*)dlopen(\"$SO\", 258)" \
    -ex "detach" -ex quit >"$PROFILE/gdb.log" 2>&1
  if grep -q detached "$PROFILE/gdb.log"; then
    echo "  injected into pid $QPID"
    return 0
  fi
  echo "  injection may have failed; see $PROFILE/gdb.log" >&2
  return 1
}

# ---- main --------------------------------------------------------------
echo "============================================"
echo " BreezeFlow - protocol interop runtime"
echo "============================================"

if client_running; then
  echo "  client: already running, reusing it"
  kill_daemon; sleep 2
  start_daemon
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
    ensure_display
    export HOME="$PROFILE"
    export LIBGL_ALWAYS_SOFTWARE=1
    export BF_LOG="$PROFILE/breeze.log"
    # goq dials BF_GOQ_SOCK once at goq_boot; obrtd must listen before that, and
    # must stay alive afterwards (no reconnect — see below).
    export BF_GOQ_SOCK="${BF_GOQ_SOCK:-/tmp/breezeflow-goq.sock}"
    unset LD_PRELOAD

    echo "[3/3] client + daemon"
    start_daemon
    sleep 10
    setsid --fork "$QQ_BIN" --no-sandbox --disable-gpu --in-process-gpu \
      --disable-gpu-compositing --disable-dev-shm-usage \
      --user-data-dir="$PROFILE/.config/QQ" >"$PROFILE/qq.log" 2>&1 </dev/null
    wait_render || exit 1
    inject_bridge || exit 1
    # No reconnect: goq dials the unix socket exactly once at goq_boot and cannot
    # re-dial, so killing obrtd here would tear down the only channel and leave
    # the runtime permanently disconnected until QQ is restarted.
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