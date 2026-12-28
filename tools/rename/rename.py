#!/usr/bin/env python3
"""The product rename sweep: Orus to Semper (DECISIONS 070).

Run from anywhere in the repository, on a clean tree:

    python3 tools/rename/rename.py            # sweep, regenerate, format
    python3 tools/rename/rename.py --check    # say what would change, write nothing

It is safe to run again: a tree already swept has nothing left to change, so
the second run writes nothing. Python 3 standard library only.

What changes, in every tracked text file and every tracked path:
  - Orus to Semper, orus to semper, ORUS to SEMPER, as whole words or as
    parts of identifiers (OrusService, useOrus, orusv1, ORUS_HOME,
    RUN_TRIGGER_ORUS). Words that only contain the name (chorus, torus) stay.
  - "an Orus" becomes "a Semper".
  - A few known sentences about what the old name meant (PHRASES).
  - Paths: cmd/orus to cmd/semper, proto/orus/v1/orus.proto to
    proto/semper/v1/semper.proto, assets named orus-* to semper-*. When the new
    file is already there (new art drawn by tools/brand), the old one is
    deleted instead. A binary file moved without new art is reported.
  - A hash a test pins on purpose (the receipt skill's) is set again when
    the sweep changed the pinned file (PINS).
  - Then `make proto` regenerates gen/ and web/src/gen/ from the moved proto
    (the old generated folders are deleted first) and `make fmt` realigns Go.

What stays, and how the script tells history from the present:
  - History. A DECISIONS row (a table line that starts with "| <number> |")
    and a PROGRESS entry (everything under a "## <yyyy-mm-dd>" heading, up to
    the next heading that is not dated) record what was true on their date,
    in the name of the time: Perch, Oru, Orus. They are never rewritten. The
    title and the introduction of both files are the present and are swept.
  - Lines marked "rename:keep" (in a comment: //, #, <!-- -->). Compatibility
    code uses it for the former names it still reads: the old home, the old
    environment variables, the old receipt marker, the old keychain service.
  - Lines that already name both the old and the new name: they talk about
    the rename itself ("Orus is now Semper").
  - Files that are not ours to edit by hand: generated code (gen/,
    web/src/gen/), lockfiles and go.sum, shipped migrations
    (internal/store/migrations: databases on disk were made from them as
    they are), and this tool.
Every kept line that still holds the old name is listed at the end, so a
person can read them once.
"""

from __future__ import annotations

import argparse
import dataclasses
import hashlib
import os
import re
import subprocess
import sys
from pathlib import Path
from typing import TextIO

OLD, NEW = "Orus", "Semper"

KEEP_MARK = "rename:keep"

# Files the sweep never edits, by path prefix or exact name.
SKIP_PREFIXES = ("gen/", "web/src/gen/", "tools/rename/", "internal/store/migrations/")
SKIP_NAMES = ("go.sum", "pnpm-lock.yaml", "package-lock.json", "yarn.lock")

# Folders of generated code, rebuilt by `make proto` after the proto moves.
GENERATED = ("gen", "web/src/gen")

# Art: drawn by tools/brand, never swept as text. A new file under the new
# name replaces the old one.
ART = (".svg", ".png", ".icns", ".ico", ".jpg", ".jpeg", ".webp", ".gif")

# Files whose dated entries are history.
DECISIONS = "docs/DECISIONS.md"
PROGRESS = "PROGRESS.md"

DECISION_ROW = re.compile(r"^\|\s*\d+\s*\|")
DATED_HEADING = re.compile(r"^## \d{4}-\d{2}-\d{2}")
HEADING = re.compile(r"^## ")

# Sentences about what the old name meant, rewritten whole before the word
# rules run: (pattern with the old name in lower case, replacement). The
# replacement gets the match and the new name in lower case.
def _meaning(m: re.Match, low: str) -> str:
    # "In Japanese, orus is" starts a sentence: "Semper is". "in Japanese,
    # *orus* is" goes on one: "*semper* is".
    word = low.capitalize() if m.group(1) == "I" else low
    return f'{m.group(2)}{word}{m.group(2)} is Latin for "always"'


PHRASES = [
    (r'([Ii])n Japanese, (\*?)orus\2 is a humble way to say "to be here"', _meaning),
]

# Hashes tests pin on purpose. When the sweep changes the pinned file, the pin
# is set to its new SHA-256: (file, test file, pattern with the hash as group 2).
PINS = [
    ("internal/receipt/skill.md", "internal/receipt/skill_test.go", r'(const skillSHA256 = ")([0-9a-f]{64})(")'),
]

VOWEL_SOUND = re.compile(r"^[AEIOaeio]")


@dataclasses.dataclass(frozen=True)
class Names:
    """The old and new name in each case, with their compiled rules."""

    old: str
    new: str
    rules: tuple
    phrases: tuple
    find_old: tuple
    find_new: tuple

    @staticmethod
    def make(old: str, new: str) -> "Names":
        rules = []
        if VOWEL_SOUND.match(old) and not VOWEL_SOUND.match(new):
            # "an Orus" reads "a Semper".
            ol = old.lower()
            rules.append((re.compile(rf"\b([Aa])n(\s+)(?=(?:{old}(?![a-z])|`?{ol}(?![a-z])))"), r"\1\2"))
        find_old = name_patterns(old)
        rules += [(rx, rep) for rx, rep in zip(find_old, (new, new.lower(), new.upper()))]
        phrases = tuple((re.compile(p.replace("orus", old.lower())), (lambda m, f=f: f(m, new.lower()))) for p, f in PHRASES)
        return Names(old, new, tuple(rules), phrases, find_old, name_patterns(new))


def name_patterns(name: str) -> tuple:
    """The patterns of a name capitalized, in lower case and in upper case.

    A name may follow a letter only as part of an escape (\\n, \\t, \\r) or,
    capitalized, at a camelCase seam (useOrus). It may be followed by anything
    but a lower-case letter, except "v<digit>" (orusv1).
    """
    low, up = name.lower(), name.upper()
    after_escape = r"(?<=\\[nrt])"
    return (
        re.compile(rf"(?<![A-Z]){name}(?![a-z])"),
        re.compile(rf"(?:(?<![A-Za-z])|{after_escape}){low}(?=v\d|[^a-z]|$)"),
        re.compile(rf"(?:(?<![A-Za-z])|{after_escape}){up}(?![A-Za-z])"),
    )


def names_in(line: str, patterns: tuple) -> bool:
    return any(rx.search(line) for rx in patterns)


def sweep_line(line: str, n: Names) -> str:
    """The line with the old name replaced by the new one."""
    for rx, rep in n.phrases:
        line = rx.sub(rep, line)
    for rx, rep in n.rules:
        line = rx.sub(rep, line)
    return line


def keeps(line: str, n: Names) -> bool:
    """A line marked rename:keep, or one that names both the old and the new name."""
    return KEEP_MARK in line or (names_in(line, n.find_old) and names_in(line, n.find_new))


def history_lines(path: str, lines: list[str]) -> set[int]:
    """Indexes of the lines that are history in path: DECISIONS rows and PROGRESS entries."""
    out: set[int] = set()
    if path == DECISIONS:
        out = {i for i, line in enumerate(lines) if DECISION_ROW.match(line)}
    elif path == PROGRESS:
        inside = False
        for i, line in enumerate(lines):
            if HEADING.match(line):
                inside = bool(DATED_HEADING.match(line))
            if inside:
                out.add(i)
    return out


def sweep_text(path: str, text: str, n: Names) -> tuple[str, int]:
    """The swept text of one file, and how many lines with the old name were kept."""
    lines = text.splitlines(keepends=True)
    history = history_lines(path, lines)
    kept = 0
    out = []
    for i, line in enumerate(lines):
        if i in history or keeps(line, n):
            if names_in(line, n.find_old) and i not in history:
                kept += 1
            out.append(line)
            continue
        out.append(sweep_line(line, n))
    return "".join(out), kept


def skipped(path: str) -> bool:
    """Files the sweep never edits."""
    return path.startswith(SKIP_PREFIXES) or os.path.basename(path) in SKIP_NAMES


def new_path(path: str, n: Names) -> str:
    """Where a file goes: each part of its path swept like text."""
    return "/".join(sweep_line(part, n) for part in path.split("/"))


def read_text(p: Path) -> str | None:
    """The file as UTF-8 text, or None for a binary file."""
    data = p.read_bytes()
    if b"\0" in data[:8192]:
        return None
    try:
        return data.decode("utf-8")
    except UnicodeDecodeError:
        return None


@dataclasses.dataclass
class Report:
    moved: list = dataclasses.field(default_factory=list)  # (old, new)
    removed: list = dataclasses.field(default_factory=list)  # old files replaced by new art
    needs_art: list = dataclasses.field(default_factory=list)  # binary files moved without new art
    changed: list = dataclasses.field(default_factory=list)  # files whose text changed
    kept: list = dataclasses.field(default_factory=list)  # (path, line number, line) still naming the old name
    pinned: list = dataclasses.field(default_factory=list)  # tests whose pinned hash was updated
    generated: bool = False


def tracked(root: Path) -> list[str]:
    out = subprocess.run(["git", "ls-files", "-z"], cwd=root, capture_output=True, check=True).stdout
    return [p for p in out.decode("utf-8").split("\0") if p and (root / p).is_file()]


def git(root: Path, *args: str) -> None:
    subprocess.run(["git", *args], cwd=root, check=True, capture_output=True)


def move_paths(root: Path, n: Names, write: bool, report: Report) -> None:
    """Renames tracked files whose path holds the old name."""
    for path in tracked(root):
        if skipped(path):
            continue
        dest = new_path(path, n)
        if dest == path:
            continue
        src_file, dest_file = root / path, root / dest
        art = path.endswith(ART) or read_text(src_file) is None
        if dest_file.exists():
            old_text, new_text = read_text(src_file), read_text(dest_file)
            if not art and sweep_text(path, old_text or "", n)[0] != new_text:
                raise SystemExit(f"rename: both {path} and {dest} exist with different text. Merge them by hand, then run again.")
            report.removed.append(path)
            if write:
                git(root, "rm", "-q", "--", path)
            continue
        report.moved.append((path, dest))
        if art:
            report.needs_art.append(dest)
        if write:
            dest_file.parent.mkdir(parents=True, exist_ok=True)
            git(root, "mv", "--", path, dest)
    if write:
        for path in report.removed + [a for a, _ in report.moved]:
            prune(root, (root / path).parent)


def prune(root: Path, d: Path) -> None:
    """Deletes d and its parents while they are empty, up to root."""
    while d != root and d.is_dir() and not any(d.iterdir()):
        d.rmdir()
        d = d.parent


def sweep_files(root: Path, n: Names, write: bool, report: Report) -> None:
    """Rewrites the old name in every tracked text file."""
    if write:
        files = [(p, p) for p in tracked(root)]  # the moves are done
    else:
        moves, removed = dict(report.moved), set(report.removed)
        files = [(p, moves.get(p, p)) for p in tracked(root) if p not in removed]
    for src, path in files:
        if skipped(path):
            continue
        text = read_text(root / src)
        if text is None:
            continue
        out, _ = sweep_text(path, text, n)
        lines = out.splitlines()
        history = history_lines(path, lines)
        for i, line in enumerate(lines):
            if i not in history and names_in(line, n.find_old):
                report.kept.append((path, i + 1, line.strip()))
        if out != text:
            report.changed.append(path)
            if write:
                (root / path).write_text(out, encoding="utf-8")


def update_pins(root: Path, report: Report) -> None:
    """Sets each pinned hash whose file the sweep changed (PINS)."""
    for file, test, pattern in PINS:
        if file not in report.changed or not (root / test).is_file():
            continue
        digest = hashlib.sha256((root / file).read_bytes()).hexdigest()
        text = (root / test).read_text(encoding="utf-8")
        out = re.sub(pattern, lambda m: m.group(1) + digest + m.group(3), text)
        if out != text:
            (root / test).write_text(out, encoding="utf-8")
            if test not in report.changed:
                report.changed.append(test)
            report.pinned.append(test)


def regenerate(root: Path, n: Names, report: Report) -> None:
    """Rebuilds generated code under the new name (make proto) and realigns Go (make fmt)."""
    stale = [g + "/" + n.old.lower() for g in GENERATED if (root / g / n.old.lower()).exists()]
    if stale or any(p.startswith("proto/") for _, p in report.moved):
        for d in stale:
            subprocess.run(["git", "rm", "-r", "-q", "--ignore-unmatch", "--", d], cwd=root, check=True, capture_output=True)
            subprocess.run(["rm", "-rf", "--", d], cwd=root, check=True)
        subprocess.run(["make", "proto"], cwd=root, check=True)
        for g in GENERATED:
            git(root, "add", "-A", "--", g)
        report.generated = True
    if report.generated or any(p.endswith(".go") for p in report.changed):
        subprocess.run(["make", "fmt"], cwd=root, check=True)


def run(root: Path, n: Names, generate: bool = True, write: bool = True, out: TextIO = sys.stdout) -> Report:
    """The whole sweep. With write=False it only reports."""
    report = Report()
    move_paths(root, n, write, report)
    sweep_files(root, n, write, report)
    if write:
        update_pins(root, report)
    if write and generate:
        regenerate(root, n, report)
    say = lambda s="": print(s, file=out)  # noqa: E731
    verb = "Moved" if write else "Would move"
    for a, b in report.moved:
        say(f"{verb} {a} -> {b}")
    for a in report.removed:
        say(f"{'Deleted' if write else 'Would delete'} {a}: the new file is already there")
    say(f"{'Changed' if write else 'Would change'} {len(report.changed)} files.")
    for t in report.pinned:
        say(f"Updated the pinned hash in {t}: the file it pins changed.")
    if report.generated:
        say("Regenerated gen/ and web/src/gen/ with make proto.")
    if report.needs_art:
        say("\nThese files moved but still show the old name. Draw them again (tools/brand):")
        for p in report.needs_art:
            say(f"  {p}")
    if report.kept:
        say(f"\nKept {len(report.kept)} lines that still name {n.old} (rename:keep, the rename itself, or skipped files are not listed):")
        for path, line_no, line in report.kept:
            say(f"  {path}:{line_no}: {line[:140]}")
    return report


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--from", dest="old", default=OLD, help="the old name, capitalized (default %(default)s)")
    ap.add_argument("--to", dest="new", default=NEW, help="the new name, capitalized (default %(default)s)")
    ap.add_argument("--check", action="store_true", help="say what would change and write nothing; exit 1 if anything would")
    ap.add_argument("--no-generate", action="store_true", help="skip make proto and make fmt")
    args = ap.parse_args(argv)
    top = subprocess.run(["git", "rev-parse", "--show-toplevel"], capture_output=True, text=True, check=True).stdout.strip()
    n = Names.make(args.old, args.new)
    report = run(Path(top), n, generate=not args.no_generate, write=not args.check)
    if args.check:
        return 1 if (report.moved or report.removed or report.changed) else 0
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
