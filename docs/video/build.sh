#!/usr/bin/env bash
# Builds one tutorial episode:  docs/video/build.sh episodes/01-import.js
# Needs the development harness on 127.0.0.1:8094 (see README.md) and the
# tools under ~/.local/share/ts-video (Kokoro, ffmpeg, Playwright).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
tools="${TS_VIDEO_HOME:-$HOME/.local/share/ts-video}"
py="$tools/venv/bin/python"
ffmpeg="$tools/bin/ffmpeg"
export TS_VIDEO_CHROME="${TS_VIDEO_CHROME:-$(ls -d "$HOME"/.cache/ms-playwright/chromium-*/chrome-linux64/chrome 2>/dev/null | sort -V | tail -1)}"

episode="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
name="$(basename "$episode" .js)"
out="$here/../../build/video/$name"
mkdir -p "$out/clips"

echo "== $name: narration"
node "$here/tools/record.js" lines "$episode" "$out/lines.json"
"$py" -I "$here/tools/narrate.py" lines "$out/lines.json" "$out/clips" > "$out/durations.json" 2> >(grep -v -i warning >&2)

echo "== $name: recording"
node "$here/tools/record.js" record "$episode" "$out/durations.json" "$out"
"$py" -I "$here/tools/narrate.py" mix "$out/timeline.json" "$out/clips" "$out/narration.wav"

echo "== $name: encoding"
title="$(node -e "console.log(require(process.argv[1]).title)" "$episode")"
duration="$(node -e "console.log(require(process.argv[1]).duration)" "$out/timeline.json")"
"$ffmpeg" -hide_banner -loglevel error -y \
  -f concat -safe 0 -i "$out/frames.ffconcat" -i "$out/narration.wav" -i "$out/subtitles.srt" \
  -map 0:v -map 1:a -map 2:s \
  -vf "fps=30,scale=1920:1080:flags=lanczos,format=yuv420p" -c:v libx264 -preset slow -crf 18 -tune animation \
  -c:a aac -b:a 160k -c:s mov_text -metadata:s:s:0 language=eng \
  -metadata title="Traffic Studio – $title" -movflags +faststart -t "$duration" \
  "$out/$name.mp4"
cp "$out/subtitles.srt" "$out/$name.srt"
echo "== $out/$name.mp4"
