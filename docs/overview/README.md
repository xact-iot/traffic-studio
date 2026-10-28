# Feature overview (PDF)

The source of [../Traffic-Studio-Feature-Overview.pdf](../Traffic-Studio-Feature-Overview.pdf),
which describes Traffic Studio's features for prospective users.

- `overview.md` is the text. Sections are `## Title {#id}` headings,
  numbered in order; write `section §id` to refer to one. An image on a
  line of its own, `![Caption](figs/name.jpg)`, becomes a framed screenshot.
- `figs/` holds the screenshots (stills from the tutorial videos in
  `build/video`, cropped) and the coordination and GEH diagrams (real
  Traffic Studio output, rendered at 300 dpi).
- `style.css` is the print style (A4).
- `build.sh` builds `build/overview/traffic-studio-feature-overview.pdf` with
  the Python and Playwright installed for the video tools
  (see [../video/README.md](../video/README.md)).

```bash
docs/overview/build.sh
cp build/overview/traffic-studio-feature-overview.pdf docs/Traffic-Studio-Feature-Overview.pdf
```

When a feature changes, update the text; when the interface changes,
take new stills from the rebuilt episodes.
