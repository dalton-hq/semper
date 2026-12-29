"""CI runs all of make check, in parts (.github/workflows/ci.yml): nothing twice, nothing left out."""

import re
import string
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
CI = (ROOT / ".github/workflows/ci.yml").read_text()
MAKE = (ROOT / "Makefile").read_text()
PARTS = re.findall(r'- \{ part: ([^,]+), packages: "?([^",]*)"?, tests: "([^"]*)" \}', CI)


def needs(target: str) -> list[str]:
    return re.search(rf"^{target}: (.+)$", MAKE, re.M).group(1).split()


class CITests(unittest.TestCase):
    def test_the_parts_are_make_check(self):
        self.assertEqual([t for t in needs("check") if t != "test"], needs("check-rest"))
        self.assertIn("run: make check-rest\n", CI)
        self.assertIn('make test GO_PACKAGES="$PACKAGES" GO_TESTS="$TESTS"', CI)

    def test_every_go_test_runs_in_exactly_one_part(self):
        self.assertEqual(len(PARTS), CI.count("- { part:"))
        split = {p for _, p, _ in PARTS if p}
        for package in split:
            self.assertTrue((ROOT / package).is_dir(), package)
            tests = [t for _, p, t in PARTS if p == package]
            for letter in string.ascii_uppercase:
                runs = 0
                for t in tests:
                    how, _, pattern = t.partition(" ")
                    hit = bool(re.search(pattern, f"Test{letter}x")) if pattern else True
                    runs += hit if how != "-skip" else not hit
                self.assertEqual(runs, 1, f"{package} Test{letter}")
        # What is left is every other package, by name.
        self.assertEqual([t for _, p, t in PARTS if not p], [""])
        left_out = re.search(r"grep -vE '/internal/\(([a-z|]+)\)\$'", CI).group(1).split("|")
        self.assertEqual({f"./internal/{p}" for p in left_out}, split)


class ReleaseFilesTests(unittest.TestCase):
    def test_the_draft_is_gathered_in_a_folder_the_repository_does_not_have(self):
        """It was assets/ once, and assets/brand would have gone into the release with it."""
        flow = (ROOT / ".github/workflows/release.yml").read_text()
        folder = re.search(r'--notes-file "\$notes" ([\w-]+)/\*', flow).group(1)
        self.assertFalse((ROOT / folder).exists(), folder)
        self.assertIn(f"path: {folder}", flow)
        self.assertNotRegex(flow, r"(?<![\w-])assets/")

    def test_the_draft_gets_what_installed_apps_update_from(self):
        """Without the lists and the parts, Restart to update never comes (DECISIONS 406)."""
        flow = (ROOT / ".github/workflows/release.yml").read_text()
        for path in ["apps/desktop/out/latest*.yml", "apps/desktop/out/Semper-*.blockmap", "path: dist/mac/*"]:
            self.assertIn(path, flow)
        self.assertIn("tools/release/release.py mac dist/mac", flow)


if __name__ == "__main__":
    unittest.main()
