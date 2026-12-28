"""The Android app wears Semper's icon, not the template's (draw.py draws it).

Standard library only: it reads the images that are checked in, not the font.
"""

import re
import struct
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
RES = ROOT / "apps/mobile/android/app/src/main/res"
DRAW = (ROOT / "tools/brand/draw.py").read_text()

DENSITIES = {"mdpi": 1, "hdpi": 1.5, "xhdpi": 2, "xxhdpi": 3, "xxxhdpi": 4}


def size(path: Path) -> tuple[int, int]:
    head = path.read_bytes()[:24]
    assert head[:8] == b"\x89PNG\r\n\x1a\n", f"{path} is not a PNG"
    return struct.unpack(">II", head[16:24])


class AndroidIcons(unittest.TestCase):
    def test_every_density_has_its_size(self):
        for name, scale in DENSITIES.items():
            with self.subTest(name):
                folder = RES / f"mipmap-{name}"
                self.assertEqual(size(folder / "ic_launcher.png"), (48 * scale, 48 * scale))
                self.assertEqual(size(folder / "ic_launcher_round.png"), (48 * scale, 48 * scale))
                self.assertEqual(size(folder / "ic_launcher_foreground.png"), (108 * scale, 108 * scale))

    def test_the_background_is_the_app_icons_color(self):
        tile = re.search(r'^ANDROID_TILE = "(#[0-9A-F]{6})"', DRAW, re.M).group(1)
        color = (RES / "values/ic_launcher_background.xml").read_text()
        self.assertIn(f'<color name="ic_launcher_background">{tile}</color>', color)

    def test_the_templates_own_drawings_are_gone(self):
        for old in ("drawable/ic_launcher_background.xml", "drawable-v24/ic_launcher_foreground.xml"):
            self.assertFalse((RES / old).exists(), old)

    def test_the_script_draws_every_image_in_the_project(self):
        """No image in the project is left over from the template: draw.py names each one."""
        import ast

        tables = {
            n.targets[0].id: ast.literal_eval(n.value)
            for n in ast.parse(DRAW).body
            if isinstance(n, ast.Assign) and getattr(n.targets[0], "id", "").startswith("ANDROID_")
        }
        drawn = {f"mipmap-{d}/{f}.png" for d in tables["ANDROID_DENSITIES"] for f in ("ic_launcher", "ic_launcher_round", "ic_launcher_foreground")}
        drawn |= {f"{folder}/splash.png" for folder in tables["ANDROID_SPLASHES"]}
        self.assertEqual({str(p.relative_to(RES)) for p in RES.rglob("*.png")}, drawn)
        for folder, want in tables["ANDROID_SPLASHES"].items():
            self.assertEqual(size(RES / folder / "splash.png"), want, folder)


if __name__ == "__main__":
    unittest.main()
