"""Tests for site/icons.py: each icon's shape goes into styles.css as a data: URL.

Standard library only: python3 -m unittest discover -s site -p 'test_*.py'
"""

import shutil
import sys
import tempfile
import unittest
from pathlib import Path
from urllib.parse import unquote

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import icons  # noqa: E402

LOBE = (
    '<svg fill="currentColor" fill-rule="evenodd" height="1em" style="flex:none;line-height:1" '
    'viewBox="0 0 24 24" width="1em" xmlns="http://www.w3.org/2000/svg"><title>Tool</title>'
    '<path d="M1 1h2v2z" fill="#D97757" clip-rule="evenodd"></path>\n  <path d="M4 4h1" fill="none" stroke="currentColor"></path></svg>'
)


class IconsTest(unittest.TestCase):
    def test_the_shape_alone(self):
        self.assertEqual(
            icons.mask_svg(LOBE),
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill-rule="evenodd">'
            '<path d="M1 1h2v2z" clip-rule="evenodd"></path><path d="M4 4h1" fill="none" stroke="currentColor"></path></svg>',
        )

    def test_the_url_escapes_what_a_data_url_must(self):
        url = icons.data_url(LOBE)
        self.assertTrue(url.startswith("data:image/svg+xml,"))
        body = url.removeprefix("data:image/svg+xml,")
        for c in '"#<>\n':
            self.assertNotIn(c, body)
        self.assertEqual(unquote(body), icons.mask_svg(LOBE).replace('"', "'"))

    def test_a_percent_sign_survives(self):
        svg = '<svg viewBox="0 0 24 24"><path d="M1 1" opacity="50%"></path></svg>'
        self.assertIn("50%25", icons.data_url(svg))

    def test_every_file_gets_one_rule(self):
        block = icons.block(icons.ICONS)
        for f in icons.ICONS.glob("*.svg"):
            self.assertEqual(block.count(f'.ti[data-icon="{f.stem}"] {{'), 1, f.stem)
        self.assertEqual(block.count('url("data:image/svg+xml,'), block.count("url("))

    def test_the_committed_styles_are_in_step(self):
        css = (HERE / "styles.css").read_text(encoding="utf-8")
        self.assertIn(icons.block(icons.ICONS), css, "run python3 site/icons.py")


class WriteTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        shutil.copytree(HERE / "assets" / "icons", self.tmp / "icons")
        self.css = self.tmp / "styles.css"

    def tearDown(self):
        shutil.rmtree(self.tmp)

    def test_writes_between_the_markers_and_again_the_same(self):
        self.css.write_text(f"a {{}}\n{icons.START}old\n{icons.END}b {{}}\n", encoding="utf-8")
        icons.write(self.css, self.tmp / "icons")
        once = self.css.read_text(encoding="utf-8")
        self.assertTrue(once.startswith(f"a {{}}\n{icons.START}.ti[data-icon="))
        self.assertTrue(once.endswith(f"{icons.END}b {{}}\n"))
        self.assertNotIn("old", once)
        icons.write(self.css, self.tmp / "icons")
        self.assertEqual(self.css.read_text(encoding="utf-8"), once)

    def test_without_the_markers_it_writes_nothing(self):
        self.css.write_text("a {}\n", encoding="utf-8")
        with self.assertRaises(ValueError):
            icons.write(self.css, self.tmp / "icons")
        self.assertEqual(self.css.read_text(encoding="utf-8"), "a {}\n")


if __name__ == "__main__":
    unittest.main()
