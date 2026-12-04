#!/usr/bin/env bash
set -euo pipefail

# Build and launch all 6 Pulse examples locally on loopback without Docker.
# Compiles to a temporary directory first so Ctrl-C stops every binary cleanly
# without leaving orphaned `go run` child processes on ports 8080-8085.
# Set PULSE_EXAMPLES_BIND_HOST=0.0.0.0 (and PULSE_ALLOW_NON_LOOPBACK_DEMO=1 for
# incident-console) to explicitly expose demos beyond loopback.

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

DEV_FLAG=""
if [[ "${1:-}" == "--dev" ]]; then
  DEV_FLAG="--dev"
fi

TMP_BIN="$(mktemp -d "${TMPDIR:-/tmp}/pulse-examples.XXXXXX")"
PIDS=()

cleanup() {
  echo ""
  echo "Stopping all Pulse examples..."
  for pid in "${PIDS[@]:-}"; do
    kill -TERM "$pid" 2>/dev/null || true
  done
  wait 2>/dev/null || true
  rm -rf "$TMP_BIN"
  echo "All Pulse examples stopped."
}

trap cleanup INT TERM EXIT

echo "Building all 6 Pulse examples..."
go build -o "$TMP_BIN/population"       ./examples/population
go build -o "$TMP_BIN/task-stream"      ./examples/task-stream
go build -o "$TMP_BIN/csv-explorer"     ./examples/csv-explorer
go build -o "$TMP_BIN/incident-console" ./examples/incident-console
go build -o "$TMP_BIN/multi-app"        ./examples/multi-app
go build -o "$TMP_BIN/charts-studio"    ./examples/charts-studio

BIND_HOST="${PULSE_EXAMPLES_BIND_HOST:-127.0.0.1}"

start_bin() {
  local bin="$1"
  local port="$2"
  if [[ -n "$DEV_FLAG" ]]; then
    "$TMP_BIN/$bin" --addr "${BIND_HOST}:${port}" --dev &
  else
    "$TMP_BIN/$bin" --addr "${BIND_HOST}:${port}" &
  fi
  PIDS+=($!)
}

start_bin population       8080
start_bin task-stream      8081
start_bin csv-explorer     8082
start_bin incident-console 8083
start_bin multi-app        8084
start_bin charts-studio    8085

echo ""
echo "=========================================================="
echo " All 6 Pulse examples are running locally (no Docker):"
echo "   1. Population Projection : http://localhost:8080"
echo "   2. SSE Task Runner       : http://localhost:8081"
echo "   3. CSV Data Explorer     : http://localhost:8082"
echo "   4. Incident Ops Console  : http://localhost:8083"
echo "   5. Multi-App Suite       : http://localhost:8084"
echo "   6. Charts Studio (6 SVG) : http://localhost:8085"
echo " Tip: run 'make gallery' (http://localhost:8090) for all 24 examples in 1 binary!"
echo " Press Ctrl-C to stop all servers cleanly."
echo "=========================================================="
echo ""

wait
