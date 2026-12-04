#!/bin/bash
# Run the whole suite and print per-run totals. -race is added when a C
# compiler is present, since the race detector needs cgo.
set -uo pipefail
cd "$(dirname "$0")/.."

RACE_FLAG=""
if command -v gcc >/dev/null 2>&1 || command -v cc >/dev/null 2>&1; then
  RACE_FLAG="-race"
  export CGO_ENABLED=1
else
  export CGO_ENABLED=0
fi

pkgs="./tests/... ./internal/... ./sdk/..."
json="$(mktemp)"
trap 'rm -f "$json"' EXIT

echo "=== running: $pkgs (race=${RACE_FLAG:-off}) ==="
go test -count=1 $RACE_FLAG -json $pkgs >"$json" 2>&1
status=$?

awk '
  /"Action":"pass"[^}]*"Test":/ { pass++ }
  /"Action":"fail"[^}]*"Test":/ { fail++ }
  /"Action":"skip"[^}]*"Test":/ { skip++ }
  END {
    printf "\n=== summary ===\n"
    printf "  tests total : %d\n", pass + fail + skip
    printf "  passed      : %d\n", pass + 0
    printf "  failed      : %d\n", fail + 0
    printf "  skipped     : %d\n", skip + 0
    if (fail > 0) {
      while ((getline line < ARGV[1]) > 0)
        if (line ~ /"Action":"fail"[^}]*"Test":/) print "  " line
    }
    exit (fail + 0 > 0)
  }
' "$json" "$json"
exit $status
