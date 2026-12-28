#!/usr/bin/env python3
"""Draws Semper's logo and its icons (DESIGN 8.1, DECISIONS 399, 400).

    make brand        # python3 tools/brand/draw.py

The logo is the name, "Semper", and its S is the mark the icons show. Both come
from numbers (mark.py), so there is no font to download and none in the files.
PNGs are rendered from the SVGs by macOS's sips, and the .icns is made by
iconutil, so this runs on a Mac.
"""

from __future__ import annotations

import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

import mark
from mark import num

SLUG = "semper"

SIDEBAR = "#0F1114"  # the app's first dark sidebar color: behind the mark while the phone app opens
ON_SIDEBAR = "#F4F4F6"  # the app's lightest gray, for the mark on it
ANDROID_TILE = "#625FF3"  # the adaptive icon's back is one flat color: the middle of the app icon's

# The Android project's images (apps/mobile/android). Each density's scale over
# the 48 px launcher icon and the 108 px adaptive foreground, and each splash
# folder's pixel size, as the project template lays them out.
ANDROID_DENSITIES = {"mdpi": 1, "hdpi": 1.5, "xhdpi": 2, "xxhdpi": 3, "xxxhdpi": 4}
ANDROID_SPLASHES = {
    "drawable": (480, 320),
    "drawable-land-mdpi": (480, 320),
    "drawable-land-hdpi": (800, 480),
    "drawable-land-xhdpi": (1280, 720),
    "drawable-land-xxhdpi": (1600, 960),
    "drawable-land-xxxhdpi": (1920, 1280),
    "drawable-port-mdpi": (320, 480),
    "drawable-port-hdpi": (480, 800),
    "drawable-port-xhdpi": (720, 1280),
    "drawable-port-xxhdpi": (960, 1600),
    "drawable-port-xxxhdpi": (1280, 1920),
}


def svg(w: float, h: float, body: str, px_w: float | None = None, px_h: float | None = None) -> str:
    """An SVG of view box w by h, drawn at px_w by px_h pixels (the view box by default)."""
    pw, ph = num(px_w if px_w is not None else w), num(px_h if px_h is not None else h)
    return f'<svg xmlns="http://www.w3.org/2000/svg" width="{pw}" height="{ph}" viewBox="0 0 {num(w)} {num(h)}">{body}</svg>'


def app_icon(small: bool = False) -> str:
    """The macOS icon grid: an 824 px rounded square on a 1024 canvas, the mark in white. small: for 16 and 32 px."""
    m = mark.Mark(mark.IN_TILE * (1.12 if small else 1), 512, 512, bold=small)
    return f'{mark.shade()}<path d="{mark.squircle(512, 412)}" fill="url(#tile)"/>{m.svg(mark.ON_TILE, mark.ON_TILE)}'


def favicon() -> str:
    """The mark in white on a black rounded square. For the PNGs.

    Not the app icon's indigo: a browser tab puts the needs-you dot on it, which is indigo by default.
    """
    return f'<rect width="100" height="100" rx="20" fill="#000000"/>{mark.Mark(mark.IN_TAB, 50, 50, bold=True).svg("#FFFFFF", "#FFFFFF")}'


# On dark browser chrome a black square loses its edge, so the SVG favicon
# turns to the app's light gray square with the mark in the sidebar color there
# (DECISIONS 115). The classes are what the web app's needs-you dot rings itself
# with (web/src/lib/tabBadge.ts): keep the name "tile".
FAVICON_STYLE = (
    "<style>.tile{fill:#000000}.line{fill:#FFFFFF}.end{fill:#FFFFFF}"
    f"@media (prefers-color-scheme: dark){{.tile{{fill:{ON_SIDEBAR}}}.line{{fill:{SIDEBAR}}}.end{{fill:{SIDEBAR}}}}}</style>"
)


def favicon_adaptive() -> str:
    """The SVG favicon: the PNGs' drawing on light chrome, the inverse on dark chrome (prefers-color-scheme)."""
    m = mark.Mark(mark.IN_TAB, 50, 50, bold=True).svg("#FFFFFF", "#FFFFFF", classes=("line", "end"))
    return f'{FAVICON_STYLE}<rect class="tile" width="100" height="100" rx="20" fill="#000000"/>{m}'


def bot_tile() -> str:
    """The logo of a bot made in Semper, beside its name at 16 to 20 px: the app icon with a larger, heavier mark (DECISIONS 404)."""
    return f'{mark.shade()}<rect width="100" height="100" rx="24" fill="url(#tile)"/>{mark.Mark(mark.IN_TAB, 50, 50, bold=True).svg(mark.ON_TILE, mark.ON_TILE)}'


def touch_icon() -> str:
    """A phone's home screen: the app icon's colors to the edges, which the phone rounds itself. On a 100 grid."""
    return f'{mark.shade()}<rect width="100" height="100" fill="url(#tile)"/>{mark.Mark(56, 50, 50).svg(mark.ON_TILE, mark.ON_TILE)}'


def tray() -> str:
    """The menu bar template: the mark in black on nothing (macOS tints it). On a 100 grid."""
    return mark.Mark(80, 50, 50, bold=True).svg("#000000", "#000000")


def android_launcher(round_: bool) -> str:
    """The icon for launchers before Android 8: the mark on its square, or on a circle. On a 48 grid."""
    shape = '<circle cx="24" cy="24" r="22" fill="url(#tile)"/>' if round_ else '<rect x="3" y="3" width="42" height="42" rx="9.5" fill="url(#tile)"/>'
    return f"{mark.shade()}{shape}{mark.Mark(25, 24, 24).svg(mark.ON_TILE, mark.ON_TILE)}"


def android_foreground() -> str:
    """The adaptive icon's front: the mark alone, inside the 66 dp circle no launcher's mask cuts. On a 108 grid."""
    return mark.Mark(42, 54, 54).svg(mark.ON_TILE, mark.ON_TILE)


def android_splash(w: int, h: int) -> str:
    """What shows while the app opens: the mark on the sidebar color, a fifth of the short side tall."""
    m = mark.Mark(min(w, h) / 5, w / 2, h / 2).svg(ON_SIDEBAR, ON_SIDEBAR)
    return f'<rect width="{w}" height="{h}" fill="{SIDEBAR}"/>{m}'


def render(svg_text: str, out: Path, tmp: Path) -> None:
    """Renders an SVG to a PNG at its own pixel size with sips."""
    src = tmp / (out.stem + ".svg")
    src.write_text(svg_text)
    subprocess.run(["sips", "-s", "format", "png", str(src), "--out", str(out)], check=True, capture_output=True)


def main() -> int:
    if sys.platform != "darwin":
        raise SystemExit("brand: this uses macOS's sips and iconutil. Run it on a Mac.")
    root = Path(subprocess.run(["git", "rev-parse", "--show-toplevel"], capture_output=True, text=True, check=True).stdout.strip())
    brand, site = root / "assets/brand", root / "site/assets"
    desktop = root / "apps/desktop"

    w, h, name = mark.name()
    black, white = (svg(w, h, name.svg(color)) for color in ("#000000", "#FFFFFF"))
    written: list[Path] = []

    def put(path: Path, text: str) -> None:
        path.write_text(text)
        written.append(path)

    put(brand / f"{SLUG}-wordmark.svg", black)
    put(brand / f"{SLUG}-wordmark-white.svg", white)
    put(site / f"{SLUG}-wordmark.svg", black)
    put(site / f"{SLUG}-wordmark-white.svg", white)
    fav = svg(100, 100, favicon_adaptive())
    put(brand / "favicon.svg", fav)
    put(site / "favicon.svg", fav)
    put(brand / f"{SLUG}-bot.svg", svg(100, 100, bot_tile()))

    with tempfile.TemporaryDirectory() as t:
        tmp = Path(t)
        pngs = [
            (svg(w, h, name.svg("#000000"), 4 * w, 4 * h), brand / f"{SLUG}-wordmark@4x.png"),
            (svg(1024, 1024, app_icon()), brand / f"{SLUG}-app-icon-1024.png"),
            (svg(100, 100, favicon(), 32, 32), brand / "favicon-32.png"),
            (svg(100, 100, favicon(), 16, 16), brand / "favicon-16.png"),
            (svg(100, 100, touch_icon(), 180, 180), brand / "apple-touch-icon.png"),
            (svg(100, 100, tray(), 18, 18), desktop / "assets/trayTemplate.png"),
            (svg(100, 100, tray(), 36, 36), desktop / "assets/trayTemplate@2x.png"),
        ]
        for text, out in pngs:
            render(text, out, tmp)
            written.append(out)
        for name in ("favicon-32.png", "apple-touch-icon.png"):
            shutil.copyfile(brand / name, site / name)
            written.append(site / name)
        # The tray on Windows and Linux shows images as they are: the mark on its square.
        shutil.copyfile(brand / "favicon-32.png", desktop / "assets/tray.png")
        written.append(desktop / "assets/tray.png")

        # The Mac app icon: every size macOS asks for, from the same drawing.
        iconset = tmp / f"{SLUG}.iconset"
        iconset.mkdir()
        for size in (16, 32, 128, 256, 512):
            for scale, suffix in ((1, ""), (2, "@2x")):
                px = size * scale
                render(svg(1024, 1024, app_icon(small=px <= 32), px, px), iconset / f"icon_{size}x{size}{suffix}.png", tmp)
        # Windows and Linux icons from the same drawing, by size for electron-builder.
        icons = desktop / "build" / "icons"
        icons.mkdir(exist_ok=True)
        for name, px in (("icon_256x256.png", 256), ("icon_512x512.png", 512), ("icon_512x512@2x.png", 1024)):
            shutil.copyfile(iconset / name, icons / f"{px}x{px}.png")
            written.append(icons / f"{px}x{px}.png")
        # Android: the launcher icons and the picture that shows while the app opens.
        res = root / "apps/mobile/android/app/src/main/res"
        for density, scale in ANDROID_DENSITIES.items():
            for name, grid, body in (
                ("ic_launcher", 48, android_launcher(False)),
                ("ic_launcher_round", 48, android_launcher(True)),
                ("ic_launcher_foreground", 108, android_foreground()),
            ):
                out = res / f"mipmap-{density}" / f"{name}.png"
                render(svg(grid, grid, body, grid * scale, grid * scale), out, tmp)
                written.append(out)
        for folder, (sw, sh) in ANDROID_SPLASHES.items():
            out = res / folder / "splash.png"
            render(svg(sw, sh, android_splash(sw, sh)), out, tmp)
            written.append(out)
        put(
            res / "values/ic_launcher_background.xml",
            f'<?xml version="1.0" encoding="utf-8"?>\n<resources>\n    <color name="ic_launcher_background">{ANDROID_TILE}</color>\n</resources>\n',
        )

        icns = desktop / "build" / f"{SLUG}.icns"
        subprocess.run(["iconutil", "-c", "icns", str(iconset), "-o", str(icns)], check=True)
        written.append(icns)

    for p in written:
        print(f"Wrote {p.relative_to(root)}")
    print(f"The wordmark's view box is {num(w)} by {num(h)}: width / height = {w / h:.4f}.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
