"""Tests for the README's pictures (tools/launch/readme.mjs draws them). Standard library only."""

import re
import struct
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
README = (ROOT / "README.md").read_text(encoding="utf-8")
PICTURES = ROOT / "docs" / "images" / "readme"
# Each picture's size in pixels: twice its size on the page, so it is sharp.
SIZES = {
    "cover.png": (1760, 1380),
    "answer.gif": (1760, 1080),
    "overnight.png": (840, 900),
    "handover.png": (840, 900),
    "group.png": (840, 900),
    "make.png": (840, 900),
}


def size(path):
    data = path.read_bytes()
    if data[:4] == b"GIF8":
        return struct.unpack("<HH", data[6:10])
    return struct.unpack(">II", data[16:24])


class Pictures(unittest.TestCase):
    def test_the_readme_shows_each_one_once_and_nothing_else_is_kept(self):
        shown = re.findall(r'src="docs/images/readme/([^"]+)"', README)
        self.assertEqual(sorted(shown), sorted(SIZES))
        kept = {p.name for p in PICTURES.iterdir() if p.suffix in (".png", ".gif", ".webp", ".mp4")}
        self.assertEqual(kept, set(SIZES))

    def test_each_has_its_size(self):
        for name, want in SIZES.items():
            self.assertEqual(size(PICTURES / name), want, name)

    def test_they_load_fast(self):
        for name in SIZES:
            limit = 3_000_000 if name.endswith(".gif") else 500_000
            self.assertLess((PICTURES / name).stat().st_size, limit, name)

    def test_each_says_in_words_what_it_shows(self):
        for tag in re.findall(r"<img [^>]*docs/images/readme/[^>]*>", README):
            alt = re.search(r'alt="([^"]+)"', tag)
            self.assertTrue(alt and len(alt.group(1)) > 30, tag)

    def test_the_readme_says_the_bots_are_made_up(self):
        after = README[README.rindex("docs/images/readme/") :]
        self.assertIn("The bots in these pictures are made up.", after[:600])


class SocialPreview(unittest.TestCase):
    def test_is_the_size_github_asks_for_and_small_enough(self):
        path = ROOT / "assets" / "social-preview.png"
        self.assertEqual(size(path), (1280, 640))
        self.assertLess(path.stat().st_size, 1_000_000)


if __name__ == "__main__":
    unittest.main()
