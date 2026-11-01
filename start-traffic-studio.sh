#!/usr/bin/env bash
# Starts the traffic-studio service with settings from .env (see
# .env.example and docs/installation-guide.md). XACT should be running first;
# the service keeps retrying its NATS connection if it is not. Arguments are
# passed on, so "./start-traffic-studio.sh backup -o DIR" runs a backup with
# the same settings.
set -euo pipefail
cd "$(dirname "$0")"
if [[ -f .env ]]; then
  if [[ "$(stat -c %a .env 2>/dev/null || echo 600)" != 600 ]]; then
    echo "warning: .env holds credentials; restrict it with: chmod 600 .env" >&2
  fi
  set -a
  # shellcheck disable=SC1091
  source .env
  set +a
fi
: "${NATS_USER:=app:traffic}"
build=false
if [[ "${1:-}" == "--build" ]]; then
  build=true
  shift
fi
# "backup" and "restore" (see docs/installation-guide.md) need only the database
# and data directory settings.
case "${1:-}" in
  backup|restore) ;;
  *)
    if [[ -z "${NATS_PASSWORD:-}" && -z "${NATS_CREDS_FILE:-}" ]]; then
      echo "NATS_PASSWORD or NATS_CREDS_FILE must be set in .env (scoped service account $NATS_USER)" >&2
      exit 1
    fi
    ;;
esac
if [[ "$build" == true || ! -x build/traffic-studio ]]; then
  mkdir -p build
  go build -ldflags "-X main.version=$(git describe --tags --always 2>/dev/null || echo 0.1.0)" -o build/traffic-studio ./cmd/traffic-studio
fi
exec build/traffic-studio "$@"
