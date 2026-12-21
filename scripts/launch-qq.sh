#!/usr/bin/env bash
# launch-qq.sh - bring up QQ account(s) for BreezeFlow multi-QQ (phase 1, Linux).
#
#   ./scripts/launch-qq.sh                 auto: launch every registry account with autoInject=true
#   ./scripts/launch-qq.sh -qq 1000000001  launch only that account
#   ./scripts/launch-qq.sh --dry-run       print decisions without launching
#
# Launches QQ with --user-data-dir=<profileDir> and detaches. Injection stays in
# the existing start.sh flow (preload / gdb dlopen); this script never injects,
# kills or restarts a QQ process.
set -u
ROOT=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
REGISTRY="$ROOT/config/instances/registry.json"
QQ_DEFAULT="/opt/QQ/qq"

QQ_ARG=""
DRY_RUN=0

while [ $# -gt 0 ]; do
  case "$1" in
    -qq|--qq)
      [ $# -ge 2 ] || { echo "missing value for $1" >&2; exit 2; }
      QQ_ARG="$2"; shift 2 ;;
    --qq=*)
      QQ_ARG="${1#--qq=}"; shift ;;
    -dry-run|--dry-run|-n|--whatif|-WhatIf|--WhatIf)
      DRY_RUN=1; shift ;;
    -h|--help)
      sed -n '2,10p' "$0"; exit 0 ;;
    *)
      echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

command -v python3 >/dev/null 2>&1 || { echo "python3 is required to read config" >&2; exit 1; }

# Decisions are computed in Python from registry.json plus per-account
# instance.json; the shell only prints, checks running state and launches.
# Output lines: "launch<TAB>uin<TAB>qqPath<TAB>profileDir" or "skip<TAB>uin<TAB>reason"
read_decisions() {
  python3 - "$REGISTRY" "$ROOT" "$QQ_ARG" "$QQ_DEFAULT" <<'PY'
import json, os, sys

registry_path, root, qq_arg, qq_default = sys.argv[1:5]

def load(path):
    try:
        with open(path, encoding="utf-8") as f:
            return json.load(f)
    except Exception:
        return None

registry = load(registry_path) or {}
accounts = registry.get("accounts") or []
by_uin = {str(a.get("uin") or ""): a for a in accounts}

def resolve(uin):
    acct = by_uin.get(uin)
    profile = (acct or {}).get("profileDir") or ""
    instance = load(os.path.join(root, "config", "instances", "qq-%s" % uin, "instance.json")) or {}
    source = instance.get("source") or {}
    if not profile:
        profile = source.get("profileDir") or ""
    qq = source.get("qqPath") or qq_default
    auto = bool((acct or {}).get("autoInject"))
    registered = acct is not None
    return profile, qq, auto, registered

def emit(kind, uin, *rest):
    print("\t".join([kind, str(uin)] + [str(x) for x in rest]))

if qq_arg:
    profile, qq, auto, registered = resolve(qq_arg)
    if not profile:
        emit("skip", qq_arg, "no profileDir in registry or instance.json")
    else:
        emit("launch", qq_arg, qq, profile)
else:
    for acct in accounts:
        uin = str(acct.get("uin") or "")
        if not uin:
            continue
        if not acct.get("autoInject"):
            emit("skip", uin, "autoInject=false")
            continue
        profile, qq, auto, registered = resolve(uin)
        if not profile:
            emit("skip", uin, "no profileDir in registry or instance.json")
        else:
            emit("launch", uin, qq, profile)
PY
}

# True when a QQ process already runs with this exact profile dir.
profile_running() {
  local dir="$1" f arg
  for f in /proc/[0-9]*/cmdline; do
    [ -r "$f" ] || continue
    while IFS= read -r -d '' arg; do
      case "$arg" in
        --user-data-dir=*)
          arg=${arg#--user-data-dir=}
          arg=${arg#\"}; arg=${arg%\"}
          [ "$arg" = "$dir" ] && return 0 ;;
      esac
    done <"$f" 2>/dev/null || true
  done
  return 1
}

launch_profile() {
  local uin="$1" qq="$2" dir="$3"
  if [ ! -x "$qq" ]; then
    echo "skip uin=$uin: QQ binary not executable: $qq" >&2
    return 0
  fi
  if profile_running "$dir"; then
    if [ "$DRY_RUN" -eq 1 ]; then
      echo "dry-run: uin=$uin -> skip (already running dir=$dir)"
    else
      echo "skip uin=$uin: already running with dir=$dir"
    fi
    return 0
  fi
  if [ "$DRY_RUN" -eq 1 ]; then
    echo "dry-run: uin=$uin -> launch (qq=$qq dir=$dir)"
    return 0
  fi
  setsid --fork "$qq" --user-data-dir="$dir" >/dev/null 2>&1 </dev/null
  echo "launched: uin=$uin qq=$qq dir=$dir"
}

while IFS=$'\t' read -r kind uin a b; do
  case "$kind" in
    launch)
      launch_profile "$uin" "$a" "$b"
      ;;
    skip)
      if [ "$DRY_RUN" -eq 1 ]; then
        echo "dry-run: uin=$uin -> skip ($a)"
      else
        echo "skip uin=$uin: $a"
      fi
      ;;
  esac
done < <(read_decisions)

exit 0
