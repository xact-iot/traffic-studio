"""Builds the video tutorials' web page: one self-contained index.html.

    python build.py <video build dir> <out dir>

The page plays <episode>.mp4 from its own directory, so publish it next to
the nine videos. Poster frames, captions (from each episode's subtitles)
and the XACT logo are embedded in the page. Episode titles and summaries
are in episodes.json; a poster is "<step>@<fraction>", a frame that far
through that step's narration, as in the tutorial's figures.
"""
import base64
import datetime
import json
import os
import re
import subprocess
import sys
import urllib.parse

here = os.path.dirname(os.path.abspath(__file__))
tools = os.environ.get("TS_VIDEO_HOME", os.path.expanduser("~/.local/share/ts-video"))
ffmpeg = os.environ.get("TS_FFMPEG", os.path.join(tools, "bin", "ffmpeg"))
ffprobe = os.path.join(os.path.dirname(ffmpeg), "ffprobe")


def poster(videos, ep, spec):
    step, frac = spec.split("@")
    tl = json.load(open(os.path.join(videos, ep, "timeline.json")))
    clip = next((c for c in tl["clips"] if c["id"] == step), None)
    if clip is None:
        raise SystemExit(f"{ep} has no step {step}")
    t = clip["at"] + float(frac) * clip["duration"]
    jpg = subprocess.run([ffmpeg, "-hide_banner", "-loglevel", "error", "-ss", f"{t:.2f}", "-i", os.path.join(videos, ep, ep + ".mp4"),
                          "-frames:v", "1", "-vf", "scale=960:-1", "-q:v", "5", "-f", "image2", "-c:v", "mjpeg", "-"],
                         check=True, capture_output=True).stdout
    return "data:image/jpeg;base64," + base64.b64encode(jpg).decode()


def duration(path):
    out = subprocess.run([ffprobe, "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", path], check=True, capture_output=True, text=True)
    return round(float(out.stdout))


def vtt(srt_path):
    if not os.path.exists(srt_path):
        return ""
    srt = open(srt_path, encoding="utf-8").read().replace("\r", "")
    return "WEBVTT\n\n" + re.sub(r"(\d\d:\d\d:\d\d),(\d\d\d)", r"\1.\2", srt).strip() + "\n"


def main(videos, outdir):
    episodes = json.load(open(os.path.join(here, "episodes.json"), encoding="utf-8"))
    data, total = [], 0
    for e in episodes:
        mp4 = os.path.join(videos, e["file"], e["file"] + ".mp4")
        d = duration(mp4)
        total += d
        data.append({"file": e["file"], "title": e["title"], "audience": e["audience"], "summary": e["summary"], "duration": d,
                     "poster": poster(videos, e["file"], e["poster"]), "vtt": vtt(os.path.join(videos, e["file"], "subtitles.srt"))})
    logo = open(os.path.join(here, "xact-logo.svg"), encoding="utf-8").read().strip()
    logo = re.sub(r"<!--.*?-->", "", logo, flags=re.S).replace("<svg ", '<svg aria-hidden="true" focusable="false" ', 1)
    page = open(os.path.join(here, "index.template.html"), encoding="utf-8").read()
    js = json.dumps(data, ensure_ascii=False).replace("</", "<\\/")
    page = (page.replace("{{DATA}}", js).replace("{{LOGO}}", logo).replace("{{FAVICON}}", urllib.parse.quote(logo))
            .replace("{{COUNT}}", str(len(data))).replace("{{TOTAL}}", f"{total // 60} minutes")
            .replace("{{YEAR}}", str(datetime.date.today().year)))
    os.makedirs(outdir, exist_ok=True)
    out = os.path.join(outdir, "index.html")
    open(out, "w", encoding="utf-8").write(page)
    print(f"{out}: {len(data)} episodes, {total // 60} min, {os.path.getsize(out) // 1024} KB")


if __name__ == "__main__":
    main(*sys.argv[1:3])
