#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

BIN="${STACHE_BENCH_BIN:-/tmp/opencode/stache}"
mkdir -p "$(dirname "$BIN")"

if [ ! -f internal/ui/dist/index.html ]; then
  npm run build:ui
fi

CGO_ENABLED=0 go build -o "$BIN" ./cmd/stache
exec go run ./bench/stachebench -bin "$BIN" "$@"
