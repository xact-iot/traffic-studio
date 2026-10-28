#!/usr/bin/env bash
# Builds build/overview/traffic-studio-feature-overview.pdf from overview.md.
# Uses the Python and Playwright installed for the video tools
# (~/.local/share/ts-video; see ../video/README.md).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$here/../.."
tools="${TS_VIDEO_HOME:-$HOME/.local/share/ts-video}"
out="$root/build/overview"
export TS_VIDEO_CHROME="${TS_VIDEO_CHROME:-$(ls -d "$HOME"/.cache/ms-playwright/chromium-*/chrome-linux64/chrome 2>/dev/null | sort -V | tail -1)}"
"$tools/venv/bin/python" -I "$here/build.py" "$here/overview.md" "$out"
node "$here/print.js" "$out/overview.html" "$out/traffic-studio-feature-overview.pdf"
echo "== $out/traffic-studio-feature-overview.pdf"
