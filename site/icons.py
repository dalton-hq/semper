#!/usr/bin/env python3
"""Writes the tool icons into styles.css as data: URLs (DECISIONS 141).

Chrome draws no CSS mask or background from a file when the page is opened from
disk (file://), so every icon would vanish there. In styles.css each icon is its
own shape, as a data: URL in one custom property (--icon) that the .ti rule
masks with: one copy per icon, drawn the same way however the page is opened.

The files in assets/icons stay the record (their source and license are in
site/README.md). After adding or changing one, run from the repo root:

    python3 site/icons.py

site/check.py fails when styles.css and the files are out of step.
Standard library only.
"""

import re
import sys
from pathlib import Path

SITE = Path(__file__).resolve().parent
ICONS = SITE / "assets" / "icons"
CSS = SITE / "styles.css"
START = "/* Tool icons: written by site/icons.py from site/assets/icons. Do not edit by hand. */\n"
END = "/* End of the tool icons. */\n"


def mask_svg(svg):
    """The icon's shape alone: its viewBox, fill rule and shapes, without its
    title, size, style or colors (a mask keeps only the shape)."""
    root = re.search(r"<svg\b([^>]*)>", svg)
    if not root or "</svg>" not in svg:
        raise ValueError("not an SVG")
    view = re.search(r'viewBox="([^"]+)"', root.group(1))
    if not view:
        raise ValueError("an icon needs a viewBox")
    rule = re.search(r'fill-rule="([^"]+)"', root.group(1))
    body = svg[root.end() : svg.rindex("</svg>")]
    body = re.sub(r"<title>.*?</title>", "", body, flags=re.S)
    body = re.sub(r'\sfill="(#[0-9a-fA-F]{3,8}|currentColor)"', "", body)
    body = re.sub(r">\s+<", "><", body.strip())
    head = f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="{view.group(1)}"'
    if rule:
        head += f' fill-rule="{rule.group(1)}"'
    return f"{head}>{body}</svg>"


def data_url(svg):
    """A data: URL for CSS: single quotes inside, and only what must be escaped."""
    text = mask_svg(svg).replace('"', "'")
    for c, code in (("%", "%25"), ("#", "%23"), ("<", "%3C"), (">", "%3E")):
        text = text.replace(c, code)
    return "data:image/svg+xml," + text


def block(icons_dir):
    """One rule per icon file, by name, between the markers."""
    rules = [
        f'.ti[data-icon="{f.stem}"] {{\n  --icon: url("{data_url(f.read_text(encoding="utf-8"))}");\n}}\n'
        for f in sorted(icons_dir.glob("*.svg"))
    ]
    return START + "\n".join(rules) + END


def write(css_file, icons_dir):
    """Replaces the icon block in css_file. Raises ValueError without the markers."""
    css = css_file.read_text(encoding="utf-8")
    start, end = css.find(START), css.find(END)
    if start < 0 or end < start:
        raise ValueError(f"{css_file}: the icon markers are missing")
    css_file.write_text(css[:start] + block(icons_dir) + css[end + len(END) :], encoding="utf-8")


def main():
    try:
        write(CSS, ICONS)
    except ValueError as e:
        print(e)
        return 1
    print(f"site/styles.css: {len(list(ICONS.glob('*.svg')))} icons written")
    return 0


if __name__ == "__main__":
    sys.exit(main())
