"""Tests for the rename sweep. Run with `make rename-test`."""

import hashlib
import io
import subprocess
import tempfile
import unittest
from pathlib import Path

import rename

N = rename.Names.make("Orus", "Semper")


class WordRules(unittest.TestCase):
    def test_renames_each_form_of_the_name(self):
        cases = {
            "Orus watches your agents.": "Semper watches your agents.",
            "Orus's home": "Semper's home",
            "orus serve --provider mock": "semper serve --provider mock",
            "~/.orus/orus.db": "~/.semper/semper.db",
            "ORUS_HOME=/tmp/x": "SEMPER_HOME=/tmp/x",
            "RUN_TRIGGER_ORUS = 6;": "RUN_TRIGGER_SEMPER = 6;",
            "```orus-receipt": "```semper-receipt",
            '"text\\nORUS-RECEIPT {}"': '"text\\nSEMPER-RECEIPT {}"',
            "OrusService": "SemperService",
            "useOrus()": "useSemper()",
            "window.orusDesktop": "window.semperDesktop",
            "orusv1.GetSnapshotRequest": "semperv1.GetSnapshotRequest",
            "gen/orus/v1/orusv1connect": "gen/semper/v1/semperv1connect",
            "package orus.v1;": "package semper.v1;",
            "github.com/dalton-hq/orus/internal/api": "github.com/dalton-hq/semper/internal/api",
            "ai.daltonhq.orus.helper": "ai.daltonhq.semper.helper",
            "orus_session": "semper_session",
            "Orus.app and Orus.dmg": "Semper.app and Semper.dmg",
        }
        for before, after in cases.items():
            with self.subTest(before):
                self.assertEqual(rename.sweep_line(before, N), after)

    def test_leaves_words_that_only_contain_the_name(self):
        for line in ["a chorus of agents", "a torus", "CHORUS", "Chorus line", "forums", "porous"]:
            with self.subTest(line):
                self.assertEqual(rename.sweep_line(line, N), line)

    def test_fixes_the_article(self):
        cases = {
            "an Orus home": "a Semper home",
            "An Orus group": "A Semper group",
            "as an OrusData source": "as a SemperData source",
            "wraps it in an orus-receipt block": "wraps it in a semper-receipt block",
            "a run Orus started": "a run Semper started",
        }
        for before, after in cases.items():
            with self.subTest(before):
                self.assertEqual(rename.sweep_line(before, N), after)

    def test_keeps_the_article_when_the_sound_does_not_change(self):
        n = rename.Names.make("Orus", "Ember")
        self.assertEqual(rename.sweep_line("an Orus home", n), "an Ember home")

    def test_rewrites_what_the_old_name_meant(self):
        before = 'Name: in Japanese, *orus* is a humble way to say "to be here". Your bots work.'
        self.assertEqual(rename.sweep_line(before, N), 'Name: *semper* is Latin for "always". Your bots work.')
        before = 'Orus, set in Instrument Serif Italic. In Japanese, orus is a humble way to say "to be here". No symbol.'
        self.assertEqual(rename.sweep_line(before, N), 'Semper, set in Instrument Serif Italic. Semper is Latin for "always". No symbol.')


class KeptLines(unittest.TestCase):
    def test_a_marked_line_is_kept(self):
        text = 'old := ".orus" // rename:keep\nnew := ".orus"\n'
        out, kept = rename.sweep_text("x.go", text, N)
        self.assertEqual(out, 'old := ".orus" // rename:keep\nnew := ".semper"\n')
        self.assertEqual(kept, 1)

    def test_a_line_about_the_rename_is_kept(self):
        text = "Orus is now Semper.\n"
        out, kept = rename.sweep_text("README.md", text, N)
        self.assertEqual(out, text)
        self.assertEqual(kept, 1)

    def test_decisions_rows_are_history(self):
        text = (
            "# Decisions\n\nAdd one when Orus deviates.\n\n"
            "| # | Date | Decision |\n| --- | --- | --- |\n"
            "| 043 | 2026-11-14 | Renamed from Oru to **Orus** |\n"
        )
        out, _ = rename.sweep_text("docs/DECISIONS.md", text, N)
        self.assertIn("Add one when Semper deviates.", out)
        self.assertIn("| 043 | 2026-11-14 | Renamed from Oru to **Orus** |", out)

    def test_progress_entries_are_history(self):
        text = (
            "# Progress\n\nNewest first. Orus keeps one entry per task.\n\n"
            "## 2026-11-15: Orus starts\n\nDone:\n- `orus serve` starts.\n\n"
            "## 2026-11-14: Older\n\nOrus again.\n"
        )
        out, _ = rename.sweep_text("PROGRESS.md", text, N)
        self.assertIn("Newest first. Semper keeps one entry per task.", out)
        self.assertIn("## 2026-11-15: Orus starts", out)
        self.assertIn("- `orus serve` starts.", out)
        self.assertIn("Orus again.", out)

    def test_other_markdown_is_not_history(self):
        out, _ = rename.sweep_text("docs/DESIGN.md", "## 2026 plans\n\n| 001 | Orus |\n", N)
        self.assertEqual(out, "## 2026 plans\n\n| 001 | Semper |\n")


class Paths(unittest.TestCase):
    def test_new_paths(self):
        cases = {
            "cmd/orus/main.go": "cmd/semper/main.go",
            "proto/orus/v1/orus.proto": "proto/semper/v1/semper.proto",
            "assets/brand/orus-wordmark@4x.png": "assets/brand/semper-wordmark@4x.png",
            "apps/desktop/build/orus.icns": "apps/desktop/build/semper.icns",
            "docs/chorus.md": "docs/chorus.md",
        }
        for before, after in cases.items():
            with self.subTest(before):
                self.assertEqual(rename.new_path(before, N), after)

    def test_skipped_files(self):
        for path in [
            "gen/orus/v1/orus.pb.go",
            "web/src/gen/orus/v1/orus_pb.ts",
            "tools/rename/rename.py",
            "internal/store/migrations/0001_init.sql",
            "web/pnpm-lock.yaml",
            "go.sum",
        ]:
            with self.subTest(path):
                self.assertTrue(rename.skipped(path))
        self.assertFalse(rename.skipped("internal/store/store.go"))


def git(root, *args):
    subprocess.run(["git", *args], cwd=root, check=True, capture_output=True)


class Sweep(unittest.TestCase):
    """The sweep on a small repository: once, then again with nothing left to do."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        files = {
            "cmd/orus/main.go": 'package main // the orus binary\n\nconst home = ".orus" // rename:keep\n',
            "assets/brand/orus-wordmark.svg": "<svg>old</svg>\n",
            "assets/brand/semper-wordmark.svg": "<svg>new</svg>\n",
            "assets/brand/orus-mark.png": "\x89PNG\x00old",
            "README.md": "# Orus\n\nRun `orus serve`.\n",
            "gen/orus/v1/orus.pb.go": "package orusv1\n",
            "internal/store/migrations/0001_init.sql": "-- Orus schema v1.\n",
        }
        for name, body in files.items():
            p = self.root / name
            p.parent.mkdir(parents=True, exist_ok=True)
            p.write_bytes(body.encode("latin-1"))
        git(self.root, "init", "-q")
        git(self.root, "add", "-A")
        git(self.root, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "start")

    def tearDown(self):
        self.tmp.cleanup()

    def run_sweep(self):
        return rename.run(self.root, N, generate=False, out=io.StringIO())

    def test_sweeps_contents_and_paths(self):
        report = self.run_sweep()
        main = (self.root / "cmd/semper/main.go").read_text()
        self.assertEqual(main, 'package main // the semper binary\n\nconst home = ".orus" // rename:keep\n')
        self.assertFalse((self.root / "cmd/orus").exists())
        self.assertEqual((self.root / "README.md").read_text(), "# Semper\n\nRun `semper serve`.\n")
        # New art was already drawn: the old file goes, the new one stays.
        self.assertFalse((self.root / "assets/brand/orus-wordmark.svg").exists())
        self.assertEqual((self.root / "assets/brand/semper-wordmark.svg").read_text(), "<svg>new</svg>\n")
        # No new art: the file moves, and the report says to draw it.
        self.assertTrue((self.root / "assets/brand/semper-mark.png").exists())
        self.assertIn("assets/brand/semper-mark.png", report.needs_art)
        # Generated code and shipped migrations are left alone.
        self.assertEqual((self.root / "gen/orus/v1/orus.pb.go").read_text(), "package orusv1\n")
        self.assertEqual((self.root / "internal/store/migrations/0001_init.sql").read_text(), "-- Orus schema v1.\n")

    def test_runs_again_with_nothing_to_do(self):
        self.run_sweep()
        git(self.root, "add", "-A")
        git(self.root, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "swept")
        report = self.run_sweep()
        self.assertEqual(report.changed, [])
        self.assertEqual(report.moved, [])
        status = subprocess.run(["git", "status", "--porcelain"], cwd=self.root, capture_output=True, text=True, check=True)
        self.assertEqual(status.stdout, "")

    def test_updates_a_pinned_hash(self):
        skill = self.root / "internal/receipt/skill.md"
        pin = self.root / "internal/receipt/skill_test.go"
        skill.parent.mkdir(parents=True)
        skill.write_text("Write a fenced block with the language `orus-receipt`.\n")
        pin.write_text('const skillSHA256 = "' + "0" * 64 + '"\n')
        git(self.root, "add", "-A")
        self.run_sweep()
        want = hashlib.sha256(b"Write a fenced block with the language `semper-receipt`.\n").hexdigest()
        self.assertEqual(pin.read_text(), f'const skillSHA256 = "{want}"\n')

    def test_check_mode_writes_nothing(self):
        report = rename.run(self.root, N, generate=False, write=False, out=io.StringIO())
        self.assertIn("README.md", report.changed)
        self.assertTrue((self.root / "cmd/orus/main.go").exists())
        self.assertEqual((self.root / "README.md").read_text(), "# Orus\n\nRun `orus serve`.\n")


if __name__ == "__main__":
    unittest.main()
