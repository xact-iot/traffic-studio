# Video tutorials

Narrated screen recordings of Traffic Studio, generated from scripts so they
can be rebuilt when the interface changes. The series plan is in
[series.md](series.md).

## How an episode is built

Each episode in `episodes/` is a list of steps. A step has a line of
narration (`say`) and the actions to perform in the Studio while it is
spoken (`do`); `after: true` waits for the narration to finish first, and
`hold` adds a pause afterwards.

`build.sh episodes/<episode>.js`:

1. synthesizes each narration line with Kokoro TTS (`tools/narrate.py`),
   reusing clips whose text has not changed;
2. drives the development harness in headless Chromium with Playwright
   (`tools/record.js`), pacing each step by its narration and capturing
   Chrome's screencast frames at 1920×1080. A visible cursor, click ripples,
   highlight boxes and title cards are drawn on the page. Long waits (an
   import running) are cut with `t.skipUntil()` and marked on screen;
3. mixes the narration onto one track, writes subtitles, and encodes an
   H.264/AAC MP4 with a soft subtitle track to `build/video/<episode>/`.

The harness's development banner is hidden in recordings.

## Requirements

Installed under `~/.local/share/ts-video` (override with `TS_VIDEO_HOME`):

| Path | Contents |
|------|----------|
| `venv/` | Python with `kokoro-onnx` and `soundfile` |
| `models/` | `kokoro-v1.0.onnx` and `voices-v1.0.bin` from the kokoro-onnx `model-files-v1.0` release |
| `bin/ffmpeg` | a full static ffmpeg build (libx264, AAC) |
| `node/` | the `playwright` npm package |

Chromium comes from `~/.cache/ms-playwright` (override with `TS_VIDEO_CHROME`).

Run the development harness on port 8094 before building. Recordings
import live OpenStreetMap data, so a working Overpass endpoint is needed;
the harness's `launch.json` entry lists a mirror first because the main
servers are often busy. Episode 9 runs a CAP adapter, so the harness also
starts its development NATS server (`TRAFFIC_DEV_NATS`):

```bash
TRAFFIC_LISTEN_ADDR=127.0.0.1:8094 TRAFFIC_DEV_NATS=127.0.0.1:4223 TRAFFIC_OVERPASS_URL=https://maps.mail.ru/osm/tools/overpass/api/interpreter,https://overpass-api.de/api/interpreter dev/run-dev.sh
```

## Voice and pronunciation

The voice is Kokoro `bm_lewis` (set `TS_VIDEO_VOICE` and `TS_VIDEO_SPEED`
to change it). Words the voice gets wrong, mostly Cape Town street names,
go in [pronunciations.json](pronunciations.json) as IPA; they replace the
word's default phonemes in each sentence. Write numbers in words in
narration (`one point four`, not `1.4`).

## Episodes build on each other

Each episode starts from the state the previous one left: episode 1
re-imports the Cape Town CBD network, episode 2 edits and publishes it, and
so on. Rebuild them in order; an episode's `setup` stops with a message if
the network is not in the state it expects.

To check an episode's actions quickly, record it without narration time
(give `record.js` a durations file of zeros) and stop before a step that
cannot be undone, such as publishing:

```bash
TS_VIDEO_UNTIL=publish1 node docs/video/tools/record.js record docs/video/episodes/02-geometry.js zero.json /tmp/dry
```

## Writing episodes

- Each episode starts where the previous one ended, on the same network.
- Explain why a step is done, not only which button to press.
- Check every number and claim in the narration against the recording:
  imports use live data, so counts can change.
