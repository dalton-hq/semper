#!/usr/bin/env python3
"""The one switch between "before the first release" and "after" (DECISIONS 375).

    make release-day      # python3 site/release_day.py

README.md and the page say what is true today. What they say from the first
release on is already beside it, in a comment nobody sees:

    <!-- before the release -->
    Semper is not released yet.
    <!-- after the release:
    curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh
    -->

This script swaps every block, once, on the
day the first release is published (docs/RELEASING.md, step 11). site/check.py
checks the files as they are and as this script would leave them.
"""

import re
import sys
from pathlib import Path

FILES = ["README.md", "site/index.html"]

MARK = re.compile(r"(?:<!--|/\*) (?:before|after) the release\b")
BLOCK = re.compile(
    r"^[ \t]*<!-- before the release -->\n(?P<before>(?:(?!^[ \t]*<!--).*\n)*?)"
    r"^[ \t]*<!-- after the release:\n(?P<after>(?:(?!.*(?:<!--|-->)).*\n)*?)[ \t]*-->\n", re.M)
STYLES = re.compile(r"^/\* before the release \*/\n(?P<before>(?:(?!/\* (?:before|after) the release).*\n)*?)/\* after the release \*/\n", re.M)


def waits(text):
    """Whether text still has something for that day."""
    return MARK.search(text) is not None


def swap(text, page, styles):
    text = STYLES.sub(styles, BLOCK.sub(page, text))
    left = MARK.search(text)
    if left:
        line = text[left.start():].splitlines()[0]
        raise ValueError(f"a block that is not whole, at {line!r}: see site/release_day.py")
    return text


def today(text):
    """What a reader sees now."""
    return swap(text, lambda m: m["before"], lambda m: m["before"])


def that_day(text):
    """What a reader sees from the first release on."""
    return swap(text, lambda m: m["after"], lambda m: "")


def main(root=Path(__file__).resolve().parent.parent):
    texts = {name: (root / name).read_text(encoding="utf-8") for name in FILES}
    if not any(waits(t) for t in texts.values()):
        print("Release day has passed: README.md and the site already say so.", file=sys.stderr)
        return 1
    new = {name: that_day(text) for name, text in texts.items()}
    for name, text in new.items():
        (root / name).write_text(text, encoding="utf-8")
        print(f"{name}: says Semper is released")
    print("Next: make check, read both once, commit and push to main.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
