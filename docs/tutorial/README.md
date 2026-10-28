# Tutorial (PDF)

The written Traffic Studio tutorial: the same nine chapters as the video
series ([../video/series.md](../video/series.md)), as step-by-step
instructions with the reasons behind each step. The published copy is
[../Traffic-Studio-Tutorial.pdf](../Traffic-Studio-Tutorial.pdf).

- `tutorial.md` is the text. A figure is written as
  `![Caption](video:<episode>/<step>@<f>)`: a still from that episode's
  video, a fraction `f` of the way through the step's narration, where the
  step's highlights are showing. Add `"crop:x,y,w,h"` (in 1920×1080 video
  pixels) to crop it. A line `--8<-- <path>` includes a file from the
  repository, such as the tutorial adapter.
- `style.css` is the print style (A4).
- `build.sh` builds `build/tutorial/traffic-studio-tutorial.pdf`. It needs
  the episode videos in `build/video` (see [../video/README.md](../video/README.md))
  and the video tools: Python with `markdown`, ffmpeg and Playwright's
  Chromium.

```bash
docs/tutorial/build.sh
cp build/tutorial/traffic-studio-tutorial.pdf docs/Traffic-Studio-Tutorial.pdf
```

When an episode is rebuilt, rebuild the PDF too, and check that every
figure still shows what its caption says.
