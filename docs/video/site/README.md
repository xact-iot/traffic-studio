# Video tutorials web page

`build.py` makes `index.html`, a single page that plays the nine episodes:
a player, the episode list with poster frames, durations and summaries, and
an introduction to the series. Poster frames, captions (from each episode's
subtitles) and the XACT logo are embedded, so the page needs no other files.

```bash
python3 -I docs/video/site/build.py build/video build/video-site
```

## Publishing

Put `index.html` in the same directory as the videos, named as built
(`01-import.mp4` … `09-algorithms.mp4`):

```
index.html
01-import.mp4
02-geometry.mp4
…
09-algorithms.mp4
```

Any static web host works. It must answer HTTP range requests (all common
web servers and object stores do) so viewers can seek; the videos are
encoded with `+faststart`, so they start playing before they have
downloaded.

Viewers' progress (which episodes they finished) is kept in their browser's
local storage. A link such as `index.html#episode-4` opens an episode.

## Editing

- `episodes.json`: titles, audiences, summaries, and each episode's poster
  frame as `<step>@<fraction>` (a frame that far through that step's
  narration, as in the tutorial's figures).
- `index.template.html`: the page, its styles and script.
- `xact-logo.svg`: the XACT logo, from the XACT UI.

Rebuild after rebuilding an episode, since durations, captions and poster
frames come from the videos.

To preview locally, run the `video-site` entry of `.claude/launch.json`
(Python's server cannot seek; a real host can).
