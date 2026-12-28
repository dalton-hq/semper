"""Tests for social_preview.py. Standard library only: python3 -m unittest discover -s tools/brand -p 'test_*.py'"""

import re
import struct
import sys
import unittest
import zlib
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import social_preview as sp  # noqa: E402


def tiny_png(w, h):
    ihdr = struct.pack(">II", w, h) + bytes([8, 2, 0, 0, 0])
    chunk = struct.pack(">I", len(ihdr)) + b"IHDR" + ihdr + struct.pack(">I", zlib.crc32(b"IHDR" + ihdr))
    return b"\x89PNG\r\n\x1a\n" + chunk


class Tokens(unittest.TestCase):
    def test_takes_the_first_value_the_dark_theme(self):
        css = ":root { --bg: #18191B; --fg: #EDEEF0; --fg-2: #b0b4ba; --fg-3: #94989f; --alert: #ff9592; --accent-dark: #9eb1ff; }\n" \
              "@media (prefers-color-scheme: light) { :root { --bg: #ffffff; } }"
        t = sp.tokens(css)
        self.assertEqual(t["bg"], "#18191b")
        self.assertEqual(t["fg"], "#edeef0")

    def test_a_missing_token_is_an_error_not_a_guess(self):
        with self.assertRaises(ValueError):
            sp.tokens(":root { --bg: #18191b; }")

    def test_the_real_tokens_file_has_every_name(self):
        t = sp.tokens(sp.TOKENS.read_text(encoding="utf-8"))
        self.assertEqual(set(t), set(sp.NAMES))


class Page(unittest.TestCase):
    def setUp(self):
        self.html = sp.build()

    def test_every_color_is_a_token(self):
        allowed = set(sp.tokens(sp.TOKENS.read_text(encoding="utf-8")).values())
        css = self.html[self.html.index("<style>") : self.html.index("</style>")]
        used = {c.lower() for c in re.findall(r"#[0-9a-fA-F]{3,8}\b", css)}
        self.assertTrue(used, "the card uses the tokens")
        self.assertLessEqual(used, allowed)

    def test_says_the_headline_the_line_and_draws_six_lights(self):
        self.assertIn("All your bots.<br>One place", self.html)
        self.assertIn(sp.CARD.line, self.html)
        self.assertEqual(self.html.count('class="l" data-shape='), 6)
        self.assertIn('class="stop"', self.html)

    def test_fetches_nothing(self):
        self.assertNotRegex(self.html, r"(src|href)=\"https?:")
        self.assertNotIn("url(http", self.html)
        self.assertNotIn("@font-face", self.html)

    def test_the_wordmark_is_inline_and_sized_by_the_page(self):
        svg = self.html[self.html.index("<svg") : self.html.index(">", self.html.index("<svg"))]
        self.assertNotIn("width=", svg)
        self.assertIn("viewBox=", svg)

    def test_no_em_dash(self):
        self.assertNotIn("—", self.html)


class Size(unittest.TestCase):
    def test_reads_a_pngs_size(self):
        self.assertEqual(sp.png_size(tiny_png(1280, 640)), (1280, 640))

    def test_refuses_what_is_not_a_png(self):
        with self.assertRaises(ValueError):
            sp.png_size(b"GIF89a" + bytes(30))

    def test_the_committed_share_card_is_1200_by_630(self):
        self.assertEqual(sp.png_size(sp.CARD.out.read_bytes()), (1200, 630))


class ShareCard(unittest.TestCase):
    def test_is_the_sites_card_at_its_size(self):
        self.assertEqual((sp.CARD.width, sp.CARD.height), (1200, 630))
        self.assertEqual(sp.CARD.out, sp.ROOT / "site" / "assets" / "og.png")
        self.assertIn("width: 1200px; height: 630px;", sp.build())


if __name__ == "__main__":
    unittest.main()
