#!/usr/bin/env python3
"""Draws the site's share card (og:image).

    python3 tools/brand/social_preview.py                 # site/assets/og.png; needs Chrome or Chromium
    python3 tools/brand/social_preview.py --html x.html   # only write the page

It shows the white logo, the site's headline in the system's type, as on the
site, ending in the needs-you light, one line in plain words and the six lights
(DESIGN 8.2), 1200 by 630, laid out from the left. GitHub's own social preview,
assets/social-preview.png, is drawn with the README's pictures:
tools/launch/readme.mjs.

Colors come from web/src/theme/tokens.css (the dark theme, the default accent),
the logo from site/assets, so nothing here is new. The page is built with the
logo inline, then headless Chrome takes its picture. Draw it on a Mac, so the
type is the one the site has there. Standard library only.
"""

from __future__ import annotations

import argparse
from dataclasses import dataclass
import os
import re
import shutil
import struct
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
TOKENS = ROOT / "web" / "src" / "theme" / "tokens.css"
WORDMARK = ROOT / "site" / "assets" / "semper-wordmark-white.svg"


@dataclass(frozen=True)
class Card:
    width: int
    height: int
    out: Path
    line: str


CARD = Card(1200, 630, ROOT / "site" / "assets" / "og.png", "Open source. Local first.")
HEADLINE = ("All your bots.", "One place")
# The tokens the card uses, by name in tokens.css.
NAMES = ("bg", "fg", "fg-2", "fg-3", "alert", "accent-dark")
# The six lights in the order DESIGN 8.2 lists them, as the share card shows them.
LIGHTS = ("streak", "streak-dot", "streak-hollow", "streak-broken", "ring", "dot-ring")

CHROMES = (
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
    "/Applications/Chromium.app/Contents/MacOS/Chromium",
)


def tokens(css: str) -> dict[str, str]:
    """The first value of each name in NAMES: the dark theme, which comes first."""
    found: dict[str, str] = {}
    for name in NAMES:
        m = re.search(rf"--{re.escape(name)}:\s*(#[0-9a-fA-F]{{3,8}})\s*;", css)
        if not m:
            raise ValueError(f"tokens.css has no --{name}")
        found[name] = m.group(1).lower()
    return found


def page(t: dict[str, str], wordmark_svg: str, card: Card = CARD) -> str:
    """The card as one HTML page with nothing to fetch."""
    svg = re.sub(r'\s(width|height)="[^"]*"', "", wordmark_svg, count=2)
    lights = "".join(f'<span class="l" data-shape="{s}"></span>' for s in LIGHTS)
    headline = f'<h1>{HEADLINE[0]}<br>{HEADLINE[1]}<span class="stop"></span></h1>'
    layout = f"""body {{ display: grid; grid-template-rows: auto 1fr auto; padding: 66px 84px 70px; }}
.mark {{ width: 148px; line-height: 0; }}
h1 {{ align-self: center; margin-top: -64px; }}
.foot {{ display: flex; align-items: center; justify-content: space-between; }}
p {{ margin: 0; font-size: 18px; color: {t["fg-2"]}; }}
.lights {{ zoom: 0.75; gap: 44px; }}"""
    body = f'<div class="mark">{svg}</div>\n{headline}\n<div class="foot"><p>{card.line}</p><div class="lights">{lights}</div></div>'
    return f"""<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Semper</title>
<style>
html, body {{ margin: 0; width: {card.width}px; height: {card.height}px; overflow: hidden; background: {t["bg"]}; box-sizing: border-box; }}
body {{ color: {t["fg"]}; font-family: -apple-system, BlinkMacSystemFont, "SF Pro Text", system-ui, "Helvetica Neue", Arial, sans-serif; }}
.mark svg {{ width: 100%; height: auto; }}
h1 {{ margin: 0; font-size: 82px; font-weight: 600; line-height: 1.02; letter-spacing: -0.036em; }}
.stop {{ display: inline-block; position: relative; width: 0.2em; height: 0.2em; margin-left: 0.1em; color: {t["accent-dark"]}; }}
.stop::before, .stop::after {{ content: ""; position: absolute; border-radius: 50%; }}
.stop::before {{ inset: 27%; background: currentColor; }}
.stop::after {{ inset: 0; border: 3px solid currentColor; box-sizing: border-box; }}
.lights {{ display: flex; align-items: center; }}
.l {{ position: relative; display: inline-block; width: 28px; height: 8px; box-sizing: border-box; color: {t["fg-3"]}; }}
.l::before, .l::after {{ content: ""; position: absolute; }}
.l[data-shape="streak"] {{ border-radius: 4px; background: currentColor; }}
.l[data-shape="streak-dot"] {{ color: {t["fg"]}; }}
.l[data-shape="streak-dot"]::before {{ top: 0; bottom: 0; left: 0; right: 12px; border-radius: 4px; background: currentColor; }}
.l[data-shape="streak-dot"]::after {{ top: 0; right: 0; width: 8px; height: 8px; border-radius: 50%; background: currentColor; }}
.l[data-shape="streak-hollow"] {{ height: 10px; border: 2px solid currentColor; border-radius: 4px; }}
.l[data-shape="streak-broken"] {{ color: {t["alert"]}; }}
.l[data-shape="streak-broken"]::before, .l[data-shape="streak-broken"]::after {{ top: 0; bottom: 0; width: 10px; border-radius: 4px; background: currentColor; }}
.l[data-shape="streak-broken"]::before {{ left: 0; }}
.l[data-shape="streak-broken"]::after {{ right: 0; }}
.l[data-shape="ring"] {{ width: 20px; height: 20px; border: 4px solid {t["alert"]}; border-radius: 50%; }}
.l[data-shape="dot-ring"] {{ width: 24px; height: 24px; color: {t["accent-dark"]}; }}
.l[data-shape="dot-ring"]::before {{ inset: 6px; border-radius: 50%; background: currentColor; }}
.l[data-shape="dot-ring"]::after {{ inset: 0; border: 3px solid currentColor; border-radius: 50%; }}
{layout}
</style></head>
<body>
{body}
</body></html>
"""


def build() -> str:
    t = tokens(TOKENS.read_text(encoding="utf-8"))
    return page(t, WORDMARK.read_text(encoding="utf-8"))


def png_size(data: bytes) -> tuple[int, int]:
    """A PNG's width and height from its header."""
    if data[:8] != b"\x89PNG\r\n\x1a\n" or data[12:16] != b"IHDR":
        raise ValueError("not a PNG")
    return struct.unpack(">II", data[16:24])


def find_chrome() -> str:
    for path in (os.environ.get("CHROME", ""), *CHROMES):
        if path and Path(path).is_file():
            return path
    for name in ("google-chrome", "chromium", "chromium-browser"):
        found = shutil.which(name)
        if found:
            return found
    raise SystemExit("no Chrome or Chromium found: set CHROME to its path")


def render(html: str, out: Path, card: Card) -> None:
    with tempfile.TemporaryDirectory() as tmp:
        src = Path(tmp) / "card.html"
        src.write_text(html, encoding="utf-8")
        shot = Path(tmp) / "card.png"
        subprocess.run(
            [find_chrome(), "--headless=new", "--disable-gpu", "--hide-scrollbars", "--force-device-scale-factor=1",
             f"--window-size={card.width},{card.height}", "--virtual-time-budget=3000", f"--user-data-dir={tmp}/profile",
             f"--screenshot={shot}", src.as_uri()],
            check=True, capture_output=True,
        )
        data = shot.read_bytes()
    if png_size(data) != (card.width, card.height):
        raise SystemExit(f"Chrome drew {png_size(data)}, not {card.width} by {card.height}")
    out.write_bytes(data)


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--html", type=Path, help="only write the page here")
    ap.add_argument("--out", type=Path, help="where to write the image (default: site/assets/og.png)")
    args = ap.parse_args(argv)
    out = args.out or CARD.out
    html = build()
    if args.html:
        args.html.write_text(html, encoding="utf-8")
        return 0
    render(html, out, CARD)
    print(f"wrote {out.relative_to(ROOT) if out.is_relative_to(ROOT) else out}: look at it before you commit it")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
