"""Builds the Traffic Studio tutorial as HTML, ready to print to PDF.

    python build.py <tutorial.md> <video build dir> <out dir>

Figures are written in the Markdown as ![Caption](video:<episode>/<step>@<f>):
a still from the episode's video, taken a fraction f (0 to 1) of the way
through that step's narration, where the step's highlights are showing.
The stills come from build/video, so build the episodes first.
"""
import html
import json
import os
import re
import subprocess
import sys

import markdown

FIG = re.compile(r'!\[([^\]]*)\]\(video:([\w-]+)/([\w-]+)@([\d.]+)(?:\s+"(crop:[\d,]+)")?\)')


def still(videos, episode, step, frac, out, crop=None):
    tl = json.load(open(os.path.join(videos, episode, "timeline.json")))
    clip = next((c for c in tl["clips"] if c["id"] == step), None)
    if clip is None:
        raise SystemExit(f"{episode} has no step {step}")
    t = clip["at"] + float(frac) * clip["duration"]
    vf = "scale=1400:-1"
    if crop:  # crop:x,y,w,h in 1920x1080 video pixels
        x, y, w, h = crop[5:].split(",")
        vf = f"crop={w}:{h}:{x}:{y}," + vf
    ffmpeg = os.environ.get("TS_FFMPEG", os.path.expanduser("~/.local/share/ts-video/bin/ffmpeg"))
    subprocess.run([ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-ss", f"{t:.2f}",
                    "-i", os.path.join(videos, episode, episode + ".mp4"), "-frames:v", "1", "-q:v", "5", "-vf", vf, out], check=True)


def main(src, videos, outdir):
    os.makedirs(os.path.join(outdir, "figs"), exist_ok=True)
    text = open(src, encoding="utf-8").read()
    # "--8<-- path" on a line of its own includes a file from the repository.
    root = os.path.join(os.path.dirname(os.path.abspath(src)), "..", "..")
    text = re.sub(r"^--8<-- (\S+)$", lambda m: open(os.path.join(root, m.group(1)), encoding="utf-8").read().rstrip(), text, flags=re.M)
    n = 0

    def figure(m):
        nonlocal n
        n += 1
        caption, episode, step, frac, crop = m.groups()
        name = f"figs/{episode}-{step}-{frac}.jpg"
        still(videos, episode, step, frac, os.path.join(outdir, name), crop)
        cap = markdown.markdown(caption).removeprefix("<p>").removesuffix("</p>")
        return f'\n<figure><img src="{name}" alt="{html.escape(caption)}"><figcaption><b>Figure {n}.</b> {cap}</figcaption></figure>\n'

    text = FIG.sub(figure, text)
    md = markdown.Markdown(extensions=["tables", "attr_list", "toc", "fenced_code", "def_list", "md_in_html"],
                           extension_configs={"toc": {"toc_depth": "1-2"}})
    body = md.convert(text)
    toc = md.toc
    style = open(os.path.join(os.path.dirname(src), "style.css"), encoding="utf-8").read()
    page = f"""<!doctype html><html lang="en-GB"><head><meta charset="utf-8"><title>Traffic Studio tutorial</title>
<style>{style}</style></head><body>
<section class="cover"><div class="kicker">Traffic Studio · User documentation</div>
<h1>Traffic Studio tutorial</h1>
<p class="sub">Building, checking and testing a traffic signal simulation of the Cape Town city centre</p>
<p class="aud">For traffic engineers running simulations, and software engineers developing control algorithms</p></section>
<nav class="toc"><h2>Contents</h2>{toc}</nav>
{body}
</body></html>"""
    open(os.path.join(outdir, "tutorial.html"), "w", encoding="utf-8").write(page)
    print(f"{n} figures")


if __name__ == "__main__":
    main(*sys.argv[1:4])
