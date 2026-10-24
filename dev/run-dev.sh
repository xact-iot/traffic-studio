#!/usr/bin/env bash
# Runs the service in development mode with the browser harness at
# http://127.0.0.1:8093/traffic/dev/ . The dev request bridge bypasses XACT
# authorization, so it only binds to loopback and never uses production data.
set -euo pipefail
cd "$(dirname "$0")/.."
export TRAFFIC_ENVIRONMENT=development
export TRAFFIC_DEV_MODE=true
export TRAFFIC_LISTEN_ADDR="${TRAFFIC_LISTEN_ADDR:-127.0.0.1:8093}"
export TRAFFIC_DATA_DIR="${TRAFFIC_DATA_DIR:-./data-dev}"
export TRAFFIC_DATABASE_URL="${TRAFFIC_DATABASE_URL:-sqlite:./data-dev/traffic.db}"
export TRAFFIC_LOG_LEVEL="${TRAFFIC_LOG_LEVEL:-info}"
leaflet="../XACT/ui/node_modules/leaflet/dist"
if [[ -z "${TRAFFIC_DEV_LEAFLET_DIR:-}" && -f "$leaflet/leaflet.js" ]]; then
  export TRAFFIC_DEV_LEAFLET_DIR="$(cd "$leaflet" && pwd)"
fi
mkdir -p build
go build -o build/traffic-studio ./cmd/traffic-studio
exec build/traffic-studio
