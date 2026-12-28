"""Tests for site/stars.py: the GitHub star count written into the page.

Standard library only: python3 -m unittest discover -s site -p 'test_*.py'
No test reaches GitHub: the fetch is given a fake opener.
"""

import io
import json
import sys
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import stars  # noqa: E402

PAGE = (HERE / "index.html").read_text(encoding="utf-8")


class FormatTest(unittest.TestCase):
    def test_counts_read_like_github(self):
        cases = [(0, "0"), (7, "7"), (999, "999"), (1000, "1k"), (1234, "1.2k"), (9950, "10k"),
                 (12345, "12k"), (999_999, "1M"), (1_250_000, "1.3M")]
        for n, want in cases:
            self.assertEqual(stars.short(n), want, n)


class ApplyTest(unittest.TestCase):
    def test_a_count_shows_with_its_words_for_screen_readers(self):
        out = stars.apply(PAGE, 1234)
        self.assertIn('<span class="gh-stars-n">1.2k</span>', out)
        self.assertIn('<span class="sr-only"> stars</span>', out)
        self.assertNotIn('class="gh-stars" hidden', out)

    def test_no_count_hides_it(self):
        out = stars.apply(stars.apply(PAGE, 50), None)
        self.assertIn('class="gh-stars" hidden', out)
        self.assertIn('<span class="gh-stars-n"></span>', out)

    def test_applying_twice_is_the_same(self):
        once = stars.apply(PAGE, 42)
        self.assertEqual(stars.apply(once, 42), once)

    def test_the_page_ships_without_a_count(self):
        # The repository is not public yet: the committed page shows no number.
        self.assertEqual(stars.apply(PAGE, None), PAGE)


class FetchTest(unittest.TestCase):
    def opener(self, body=None, error=None):
        seen = {}

        def open_(req, timeout):
            seen["url"], seen["timeout"] = req.full_url, timeout
            seen["headers"] = dict(req.header_items())
            if error:
                raise error
            return io.BytesIO(json.dumps(body).encode())

        return open_, seen

    def test_reads_the_count_from_the_public_api_without_a_token(self):
        open_, seen = self.opener({"stargazers_count": 321})
        self.assertEqual(stars.fetch("dalton-hq/semper", open_), 321)
        self.assertEqual(seen["url"], "https://api.github.com/repos/dalton-hq/semper")
        self.assertNotIn("Authorization", seen["headers"])

    def test_any_failure_is_no_count(self):
        for open_ in (self.opener(error=OSError("offline"))[0], self.opener({"message": "Not Found"})[0],
                      self.opener({"stargazers_count": "lots"})[0]):
            self.assertIsNone(stars.fetch("dalton-hq/semper", open_))


if __name__ == "__main__":
    unittest.main()
