"""Builds the Traffic Studio feature overview as HTML, ready to print to PDF.

    python build.py <overview.md> <out dir>

Sections are the "## Title {#id}" headings, numbered in order; "§id" in the
text becomes that section's number and "[TOC]" the list of sections. An
image on a line of its own, ![Caption](figs/name.jpg), becomes a framed
screenshot with the caption below it.
"""
import html
import os
import re
import shutil
import sys

import markdown

SECTION = re.compile(r"^## (.+?) \{#([\w-]+)\}$", re.M)
SHOT = re.compile(r"^!\[(.+)\]\((figs/[^)]+)\)$", re.M)


def main(src, outdir):
    here = os.path.dirname(os.path.abspath(src))
    text = open(src, encoding="utf-8").read()
    sections = SECTION.findall(text)
    number = {sid: i + 1 for i, (_, sid) in enumerate(sections)}

    def ref(m):
        if m.group(1) not in number:
            raise SystemExit(f"unknown section §{m.group(1)}")
        return str(number[m.group(1)])

    text = re.sub(r"§([\w-]+)", ref, text)
    text = SECTION.sub(lambda m: f'## <span class="n">{number[m.group(2)]}</span>{m.group(1)} {{#{m.group(2)}}}', text)
    toc = "<ol>" + "".join(f'<li><a href="#{sid}">{html.escape(title)}</a></li>' for title, sid in sections) + "</ol>"
    text = text.replace("[TOC]", toc)

    def shot(m):
        cap = markdown.markdown(m.group(1)).removeprefix("<p>").removesuffix("</p>")
        return f'<figure class="shot"><img src="{m.group(2)}" alt=""><figcaption>{cap}</figcaption></figure>'

    text = SHOT.sub(shot, text)
    body = markdown.markdown(text, extensions=["tables", "attr_list", "md_in_html"])
    style = open(os.path.join(here, "style.css"), encoding="utf-8").read()
    os.makedirs(outdir, exist_ok=True)
    shutil.copytree(os.path.join(here, "figs"), os.path.join(outdir, "figs"), dirs_exist_ok=True)
    page = f"""<!doctype html><html lang="en-GB"><head><meta charset="utf-8">
<title>Traffic Simulation Studio — Feature overview</title><style>{style}</style></head><body>
{body}
</body></html>"""
    open(os.path.join(outdir, "overview.html"), "w", encoding="utf-8").write(page)
    print(f"{len(sections)} sections")


if __name__ == "__main__":
    main(*sys.argv[1:3])
