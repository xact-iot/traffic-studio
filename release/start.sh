#!/usr/bin/env bash
# Starts Traffic Studio with the settings in .env (see installation-guide.md).
# Start XACT first; the service keeps retrying its NATS connection if it is
# not running. Arguments are passed on, so "./start.sh backup -o DIR" runs a
# backup with the same settings.
set -euo pipefail
cd "$(dirname "$0")"
if [[ ! -f .env ]]; then
  echo ".env not found; run ./install.sh first" >&2
  exit 1
fi
if [[ "$(stat -c %a .env 2>/dev/null || echo 600)" != 600 ]]; then
  echo "warning: .env holds credentials; restrict it with: chmod 600 .env" >&2
fi
set -a
# shellcheck disable=SC1091
source .env
set +a
exec ./traffic-studio "$@"
