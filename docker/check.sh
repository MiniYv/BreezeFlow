#!/usr/bin/env bash
# Layered self-check for the BreezeFlow daemon container.
set -uo pipefail
C="${1:-}"
if [ -z "$C" ]; then
  C="$(docker compose ps -q breezeflow 2>/dev/null | head -1)"
  [ -n "$C" ] || C="breezeflow"
fi
PASS=0
FAIL=0
ok() { echo "  [PASS] $*"; PASS=$((PASS + 1)); }
no() { echo "  [FAIL] $*"; FAIL=$((FAIL + 1)); }
hdr() { echo; echo "== $* =="; }

hdr "L1 image"
if docker image inspect breezeflow:latest >/dev/null 2>&1; then
  ok "breezeflow:latest present"
else
  no "breezeflow:latest missing, run ./build.sh"
fi

hdr "L2 container"
if [ "$(docker inspect -f '{{.State.Running}}' "$C" 2>/dev/null)" = "true" ]; then
  ok "container $C running"
else
  no "container $C not running"
  echo
  echo "PASS=$PASS FAIL=$FAIL"
  exit 1
fi

hdr "L3 process"
# pid: host exposes the host process table too, so match only this image's binary.
n=$(docker exec "$C" sh -c 'pgrep -f "^/opt/breezeflow/bin/obrtd" | wc -l' 2>/dev/null | tr -d ' ')
[ "${n:-0}" -ge 1 ] && ok "obrtd running ($n)" || no "obrtd not running"

hdr "L4 config"
cfg=$(docker exec "$C" sh -c 'cat /opt/breezeflow/config/obrt.json' 2>/dev/null || true)
if [ -n "$cfg" ]; then
  if command -v python3 >/dev/null 2>&1; then
    printf '%s' "$cfg" | python3 -c 'import sys,json; json.load(sys.stdin)' 2>/dev/null \
      && ok "config/obrt.json valid JSON" || no "config/obrt.json invalid JSON"
  else
    ok "config/obrt.json present"
  fi
else
  no "config/obrt.json missing"
fi
docker exec "$C" sh -c 'test -d /opt/breezeflow/config/instances' 2>/dev/null \
  && ok "config/instances present" || no "config/instances missing"

hdr "L5 webui"
code=$(docker exec "$C" sh -c 'curl -s -o /dev/null -w "%{http_code}" -m 5 http://127.0.0.1:9420/' 2>/dev/null)
[ "$code" = "200" ] && ok "webui HTTP 200" || no "webui HTTP ${code:-none}"

hdr "L6 onebot"
resp=$(docker exec "$C" sh -c 'curl -s -m 5 http://127.0.0.1:3000/get_status' 2>/dev/null || true)
if echo "$resp" | grep -q '"status":"ok"'; then
  ok "OneBot HTTP 3000 responding"
else
  echo "  [SKIP] OneBot HTTP not enabled (default: disabled, set a port in the panel)"
fi

hdr "L7 volumes"
docker exec "$C" sh -c 'touch /opt/breezeflow/data/.wtest && rm -f /opt/breezeflow/data/.wtest' 2>/dev/null \
  && ok "data writable" || no "data not writable"
docker exec "$C" sh -c 'touch /opt/breezeflow/config/.wtest && rm -f /opt/breezeflow/config/.wtest' 2>/dev/null \
  && ok "config writable" || no "config not writable"
if docker exec "$C" sh -c 'ls -A /opt/breezeflow/data' 2>/dev/null | grep -q .; then
  ok "data directory has files"
else
  no "data directory is empty"
fi

hdr "L8 health"
hs=$(docker inspect --format '{{.State.Health.Status}}' "$C" 2>/dev/null)
[ "$hs" = "healthy" ] && ok "healthy" || no "health=${hs:-none}"

echo
echo "=========="
echo "PASS=$PASS FAIL=$FAIL"
exit "$FAIL"
