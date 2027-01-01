#!/usr/bin/env bash
# Runs the tests and reports how much of the code they cover: the runs of the
# binary and the tests inside the process, merged. Plain `go test -cover` sees
# only the latter.
#
#   scripts/cover.sh [MINIMUM]    exit 1 below MINIMUM percent
set -euo pipefail

cd "$(dirname "$0")/.."
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
mkdir "$dir/data"
CLI_COVER_DIR="$dir/data" go test -count=1 -cover ./... -args -test.gocoverdir="$dir/data" > "$dir/log" || { cat "$dir/log"; exit 1; }
go tool covdata textfmt -i="$dir/data" -pkg=github.com/solcreek/googleads-cli -o "$dir/profile"
go tool cover -func="$dir/profile"
awk -v least="${1:-0}" '
  /^mode:/ { next }
  { covered[$1] = covered[$1] || $3 > 0; size[$1] = $2 }
  END {
    for (b in size) { all += size[b]; if (covered[b]) hit += size[b]; else print "not covered: " b }
    share = 100 * hit / all
    printf "%.1f%% of statements\n", share
    exit share < least
  }' "$dir/profile"
