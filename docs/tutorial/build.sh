#!/usr/bin/env bash
# Builds build/tutorial/traffic-studio-tutorial.pdf from tutorial.md, with
# stills from the episode videos in build/video (build those first; see
# ../video/README.md). Uses the video tools under ~/.local/share/ts-video.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$here/../.."
tools="${TS_VIDEO_HOME:-$HOME/.local/share/ts-video}"
out="$root/build/tutorial"
export TS_VIDEO_CHROME="${TS_VIDEO_CHROME:-$(ls -d "$HOME"/.cache/ms-playwright/chromium-*/chrome-linux64/chrome 2>/dev/null | sort -V | tail -1)}"
mkdir -p "$out"
"$tools/venv/bin/python" -I "$here/build.py" "$here/tutorial.md" "$root/build/video" "$out"
node "$here/print.js" "$out/tutorial.html" "$out/traffic-studio-tutorial.pdf"
echo "== $out/traffic-studio-tutorial.pdf"
