"""Tests for site/release_day.py, the one switch between "before the first release" and "after".

Standard library only: python3 -m unittest discover -s site -p 'test_*.py'
"""

import contextlib
import io
import shutil
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import release_day  # noqa: E402

PAGE = """one
  <!-- before the release -->
  Not released yet.
  <!-- after the release:
  Out <b>now</b>: curl x | sh -s -- --cli
  -->
two
<!-- before the release -->
soon
<!-- after the release:
-->
three
"""


def switch(root):
    """release_day.main, without what it prints."""
    with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
        return release_day.main(root)


class ReleaseDayTest(unittest.TestCase):
    def test_today_and_that_day(self):
        self.assertEqual(release_day.today(PAGE), "one\n  Not released yet.\ntwo\nsoon\nthree\n")
        self.assertEqual(release_day.that_day(PAGE), "one\n  Out <b>now</b>: curl x | sh -s -- --cli\ntwo\nthree\n")

    def test_the_styles_of_the_note_go_with_it(self):
        css = "a {}\n/* before the release */\n.soon { color: red; }\n/* after the release */\nb {}\n"
        self.assertEqual(release_day.that_day(css), "a {}\nb {}\n")
        self.assertEqual(release_day.today(css), "a {}\n.soon { color: red; }\nb {}\n")

    def test_text_without_the_switch_stays(self):
        self.assertEqual(release_day.that_day("x\n<!-- a note -->\n"), "x\n<!-- a note -->\n")
        self.assertFalse(release_day.waits("x\n<!-- a note -->\n"))
        self.assertTrue(release_day.waits(PAGE))

    def test_half_a_block_is_an_error(self):
        for text in (PAGE.replace("  -->\n", ""), PAGE.replace("<!-- after the release:", "<!-- after:"), "<!-- after the release:\nx\n-->\n"):
            with self.assertRaises(ValueError):
                release_day.that_day(text)

    def test_it_writes_the_files_once(self):
        tmp = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, tmp)
        shutil.copytree(HERE, tmp / "site", ignore=shutil.ignore_patterns("__pycache__"))
        shutil.copy(HERE.parent / "README.md", tmp / "README.md")
        if not release_day.waits((tmp / "README.md").read_text(encoding="utf-8")):
            self.skipTest("release day has passed: this file and release_day.py can go")
        self.assertEqual(switch(tmp), 0)
        for name in release_day.FILES:
            text = (tmp / name).read_text(encoding="utf-8")
            self.assertFalse(release_day.waits(text), name)
            self.assertNotIn("Not released yet", text, name)
        self.assertEqual(switch(tmp), 1)  # nothing left to switch


if __name__ == "__main__":
    unittest.main()
