"""Semper's mark (mark.py) and the files draw.py makes of it. Standard library only."""

import math
import re
import struct
import unittest
from pathlib import Path

import mark

ROOT = Path(__file__).resolve().parents[2]
BRAND = ROOT / "assets/brand"


def luminance(color: str) -> float:
    parts = [int(color[i : i + 2], 16) / 255 for i in (1, 3, 5)]
    r, g, b = (c / 12.92 if c <= 0.04045 else ((c + 0.055) / 1.055) ** 2.4 for c in parts)
    return 0.2126 * r + 0.7152 * g + 0.0722 * b


def contrast(a: str, b: str) -> float:
    hi, lo = sorted((luminance(a), luminance(b)), reverse=True)
    return (hi + 0.05) / (lo + 0.05)


def points(path: str) -> list[tuple[float, float]]:
    """The points a path's curves go through, from its text: M, C and A, all absolute."""
    out, last = [], (0.0, 0.0)
    for op, args in re.findall(r"([MCA])([^MCAZ]*)", path):
        v = [float(n) for n in re.findall(r"-?[0-9.]+", args)]
        if op == "C":
            for i in range(0, len(v), 6):
                q = [last, *zip(v[i : i + 6 : 2], v[i + 1 : i + 6 : 2])]
                for k in range(1, 9):
                    t = k / 8
                    w = ((1 - t) ** 3, 3 * t * (1 - t) ** 2, 3 * t * t * (1 - t), t**3)
                    out.append((sum(a * c[0] for a, c in zip(w, q)), sum(a * c[1] for a, c in zip(w, q))))
                last = q[3]
        else:
            last = (v[-2], v[-1])
            out.append(last)
    return out


class Mark(unittest.TestCase):
    def test_it_is_an_s_and_a_dot_in_the_middle_of_its_box(self):
        for bold in (False, True):
            m = mark.Mark(height=400, cx=500, cy=400, bold=bold)
            svg = m.svg("#111111", "#222222")
            self.assertEqual((svg.count("<path"), svg.count("<circle")), (1, 1))
            self.assertIn('fill="#111111"', svg)
            self.assertIn('fill="#222222"', svg)
            pts = points(m.line)
            top, bottom = min(y for _, y in pts), max(y for _, y in pts)
            self.assertAlmostEqual(top, 200, delta=1.5)
            self.assertAlmostEqual(bottom, 600, delta=1.5)
            left, right = min([x for x, _ in pts] + [m.dot_x - m.dot_r]), max(x for x, _ in pts)
            self.assertAlmostEqual(left, m.left, delta=1.5)
            self.assertAlmostEqual(right, m.right, delta=1.5)
            self.assertAlmostEqual((left + right) / 2, 500, delta=0.03 * 400, msg="a hair to the left at most: the dot is lighter than the S")
            self.assertLess(m.right - m.left, 0.9 * 400, "a letter, taller than wide")

    def test_the_line_bends_evenly_and_never_nicks(self):
        """The inner side of a turn has room for the line's half: without it, a corner folds over itself."""
        for bold in (False, True):
            self.assertGreater(mark.Mark(height=100, cx=50, cy=50, bold=bold).tightest, 0.01 * 100, f"bold {bold}")

    def test_the_outline_has_no_corner(self):
        for bold in (False, True):
            pts = points(mark.Mark(height=1000, cx=500, cy=500, bold=bold).line)
            pts = [p for i, p in enumerate(pts) if i == 0 or math.dist(p, pts[i - 1]) > 1]
            for a, b, c in zip(pts, pts[1:], pts[2:]):
                turn = abs(math.degrees(math.atan2(c[1] - b[1], c[0] - b[0]) - math.atan2(b[1] - a[1], b[0] - a[0])))
                turn = min(turn, 360 - turn)
                if max(math.dist(a, b), math.dist(b, c)) < 60:  # the two round ends are arcs, tested by eye
                    self.assertLess(turn, 24, f"bold {bold}: a corner at {b}")

    def test_the_dot_stays_apart_from_the_line(self):
        for bold in (False, True):
            m = mark.Mark(height=100, cx=50, cy=50, bold=bold)
            near = min(math.dist(p, (m.dot_x, m.dot_y)) for p in points(m.line)) - m.dot_r
            self.assertGreater(near, 0.05 * 100, f"bold {bold}")

    def test_small_is_heavier(self):
        self.assertGreater(mark.Mark(100, 50, 50, bold=True).dot_r, 1.1 * mark.Mark(100, 50, 50).dot_r)

    def test_the_mark_reads_on_its_tile_from_top_to_bottom(self):
        m = mark.Mark(height=mark.IN_TILE, cx=512, cy=512)
        for y in (m.top, m.bottom):
            self.assertGreater(contrast("#FFFFFF", mark.tile_at((y - 100) / 824)), 3, f"at {y}")

    def test_the_tile_stands_out_on_a_dark_a_navy_and_a_light_dock(self):
        for dock in ("#1E1E20", "#283A75", "#DFE3EA"):
            self.assertGreater(contrast(mark.tile_at(0.5), dock), 2.1, dock)

    def test_the_phones_flat_color_is_the_tiles_middle(self):
        flat = re.search(r'^ANDROID_TILE = "(#[0-9A-F]{6})"', (ROOT / "tools/brand/draw.py").read_text(), re.M).group(1)
        self.assertEqual(flat, mark.tile_at(0.5))


class Name(unittest.TestCase):
    def test_its_s_is_the_mark(self):
        _, _, n = mark.name()
        self.assertEqual((n.s.line, n.s.dot_r), (mark.alone(100, mark.PAD, mark.PAD, bold=False).line, n.s.dot_r))
        self.assertIn(n.s.line, n.svg("#000000"))
        self.assertAlmostEqual(n.s.left, mark.PAD, delta=0.01)
        self.assertAlmostEqual(n.s.bottom - n.s.top, 100, delta=0.01)

    def test_six_letters_apart_and_evenly(self):
        _, _, n = mark.name()
        self.assertEqual(len(n.boxes), len("Semper"))
        gaps = [b[0] - a[1] for a, b in zip(n.boxes, n.boxes[1:])]
        for gap in gaps:
            self.assertGreater(gap, 7)
            self.assertLess(gap, 11)

    def test_the_letters_stand_on_the_s_line_and_stay_in_the_picture(self):
        w, h, n = mark.name()
        half = mark.LETTERS.thick / 2
        last, xs, ys = (0.0, 0.0), [], []
        for op, args in re.findall(r"([MCHV])([^MCHVZ]*)", n.lines):
            v = [float(x) for x in re.findall(r"-?[0-9.]+", args)]
            last = (v[0], last[1]) if op == "H" else (last[0], v[0]) if op == "V" else (v[-2], v[-1])
            xs.append(last[0])
            ys.append(last[1])
        self.assertAlmostEqual(max(xs) + half, w - mark.PAD, delta=0.02)
        self.assertAlmostEqual(max(ys) + half, h - mark.PAD, delta=0.02, msg="the p's leg")
        self.assertIn(round(100 + mark.PAD - half, 2), ys, "the letters end where the S does")


class Files(unittest.TestCase):
    def test_every_icon_has_its_size(self):
        for path, want in {
            "assets/brand/semper-app-icon-1024.png": 1024,
            "assets/brand/favicon-32.png": 32,
            "assets/brand/favicon-16.png": 16,
            "assets/brand/apple-touch-icon.png": 180,
            "apps/desktop/assets/trayTemplate.png": 18,
            "apps/desktop/assets/trayTemplate@2x.png": 36,
            "apps/desktop/assets/tray.png": 32,
            "apps/desktop/build/icons/256x256.png": 256,
            "apps/desktop/build/icons/512x512.png": 512,
            "apps/desktop/build/icons/1024x1024.png": 1024,
        }.items():
            with self.subTest(path):
                head = (ROOT / path).read_bytes()[:24]
                self.assertEqual(struct.unpack(">II", head[16:24]), (want, want))

    def test_the_tab_icon_is_the_mark_on_a_square_the_needs_you_dot_shows_on(self):
        """The dot is indigo by default, so the tab's square is black or light gray, never the app icon's indigo."""
        svg = (BRAND / "favicon.svg").read_text()
        self.assertIn(mark.Mark(height=mark.IN_TAB, cx=50, cy=50, bold=True).line, svg)
        self.assertIn('class="tile"', svg)
        self.assertIn("prefers-color-scheme: dark", svg)
        for color in re.findall(r"#[0-9A-Fa-f]{6}", svg):
            r, g, b = (int(color[i : i + 2], 16) for i in (1, 3, 5))
            self.assertLessEqual(max(r, g, b) - min(r, g, b), 6, f"{color} is not a gray")

    def test_a_semper_bots_logo_is_the_app_icons_mark_heavy_enough_for_a_row_of_names(self):
        svg = (BRAND / "semper-bot.svg").read_text()
        self.assertIn(mark.Mark(height=mark.IN_TAB, cx=50, cy=50, bold=True).svg(mark.ON_TILE, mark.ON_TILE), svg)
        for _, color in mark.TILE:
            self.assertIn(color, svg)

    def test_the_logo_is_the_name_and_everything_shows_that_drawing(self):
        w, h, n = mark.name()
        for name, color in (("semper-wordmark.svg", "#000000"), ("semper-wordmark-white.svg", "#FFFFFF")):
            svg = (BRAND / name).read_text()
            self.assertIn(n.svg(color), svg)
            self.assertIn(f'viewBox="0 0 {mark.num(w)} {mark.num(h)}"', svg)
        app = (ROOT / "web/src/components/Wordmark.tsx").read_text()
        self.assertIn(f"const RATIO = {mark.num(h)} / {mark.num(w)};", app)

    def test_the_start_window_shows_the_mark(self):
        m = mark.alone()
        start = (ROOT / "apps/desktop/src/start.ts").read_text()
        self.assertIn(f'viewBox="0 0 {mark.num(m.right)} 100"', start)
        self.assertIn(m.svg("currentColor", "currentColor"), start)

    def test_the_site_has_the_same_icons(self):
        for name in ("favicon.svg", "favicon-32.png", "apple-touch-icon.png", "semper-wordmark.svg", "semper-wordmark-white.svg"):
            self.assertEqual((ROOT / "site/assets" / name).read_bytes(), (BRAND / name).read_bytes(), name)


if __name__ == "__main__":
    unittest.main()
