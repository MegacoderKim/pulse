#!/usr/bin/env bash
set -euo pipefail

# Launch all 5 Pulse examples locally without Docker.
# Press Ctrl-C once to gracefully shut down every server.

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

DEV_FLAG=""
if [[ "${1:-}" == "--dev" ]]; then
  DEV_FLAG="--dev"
fi

PIDS=()

cleanup() {
  echo ""
  echo "Stopping all Pulse examples..."
  for pid in "${PIDS[@]:-}"; do
    kill -TERM "$pid" 2>/dev/null || true
  done
  wait 2>/dev/null || true
  echo "All Pulse examples stopped."
}

trap cleanup INT TERM EXIT

start_app() {
  local name="$1"
  local pkg="$2"
  local port="$3"
  shift 3
  echo "Starting ${name} on http://localhost:${port} ..."
  go run "$pkg" --addr ":${port}" ${DEV_FLAG:+$DEV_FLAG} "$@" &
  PIDS+=($!)
}

start_app "population"       ./examples/population       8080
start_app "task-stream"      ./examples/task-stream      8081
start_app "csv-explorer"     ./examples/csv-explorer     8082
start_app "incident-console" ./examples/incident-console 8083
start_app "multi-app"        ./examples/multi-app        8084

echo ""
echo "=========================================================="
echo " All 5 Pulse examples are running locally (no Docker):"
echo "   1. Population Projection : http://localhost:8080"
echo "   2. SSE Task Runner       : http://localhost:8081"
echo "   3. CSV Data Explorer     : http://localhost:8082"
echo "   4. Incident Ops Console  : http://localhost:8083"
echo "   5. Multi-App Suite       : http://localhost:8084"
echo " Press Ctrl-C to stop all servers."
echo "=========================================================="
echo ""

wait
