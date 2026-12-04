#!/bin/bash
# Run only the code package; -race is added when a C compiler exists.
set -uo pipefail
cd "$(dirname "$0")/.."

RACE_FLAG=""
if command -v gcc >/dev/null 2>&1 || command -v cc >/dev/null 2>&1; then
  RACE_FLAG="-race"
  export CGO_ENABLED=1
else
  export CGO_ENABLED=0
fi

json="$(mktemp)"
trap 'rm -f "$json"' EXIT
go test -count=1 $RACE_FLAG -json ./tests/code/... >"$json" 2>&1
status=$?
awk '/"Action":"pass"[^}]*"Test":/ {p++} /"Action":"fail"[^}]*"Test":/ {f++} END {printf "  tests=%d passed=%d failed=%d race=%s\n", p+f, p+0, f+0, ENVIRON["RACE_FLAG"]}' "$json"
exit $status
