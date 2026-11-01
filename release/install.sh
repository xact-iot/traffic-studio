#!/usr/bin/env bash
# Installs or upgrades Traffic Studio in the XACT installation this folder
# was unpacked into (see installation-guide.md). Safe to run again.
# Options: -xact DIR when XACT is installed elsewhere.
set -euo pipefail
cd "$(dirname "$0")"
if [[ "$(id -u)" == 0 ]]; then
  echo "warning: running as root; files created now belong to root. Run as the user that runs XACT." >&2
fi
exec ./traffic-studio setup "$@"
