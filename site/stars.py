"""Write the GitHub star count into the site's GitHub link (DECISIONS 119).

The page runs no script and makes no request of its own (DECISIONS 071), so
the count is written in when the site is published, not fetched by visitors:

    python3 site/stars.py            # ask GitHub, write the count in
    python3 site/stars.py --clear    # hide the count again

GitHub's public API needs no token for this. When it cannot be read (the
repository is not public yet, no network, a rate limit), the count stays
hidden rather than wrong. Standard library only.
"""

import argparse
import json
import re
import sys
import urllib.request
from pathlib import Path

REPO = "dalton-hq/semper"
PAGE = Path(__file__).resolve().parent / "index.html"

# The count's markup: hidden with no number, or shown with one.
STARS = re.compile(
    r'<span class="gh-stars"( hidden)?><span class="ti" data-icon="star" aria-hidden="true"></span>'
    r'<span class="gh-stars-n">[^<]*</span>(?:<span class="sr-only"> stars</span>)?</span>'
)


def short(n):
    """A count the way GitHub shows it: 999, 1.2k, 12k, 1.3M (halves round up)."""
    if n < 1000:
        return str(n)
    unit, value = ("k", n / 1000) if n < 999_500 else ("M", n / 1_000_000)
    if value < 9.95:
        tenths = int(value * 10 + 0.5)
        text = f"{tenths // 10}.{tenths % 10}".removesuffix(".0")
    else:
        text = str(int(value + 0.5))
    return text + unit


def markup(count):
    if count is None:
        return ('<span class="gh-stars" hidden><span class="ti" data-icon="star" aria-hidden="true"></span>'
                '<span class="gh-stars-n"></span></span>')
    return ('<span class="gh-stars"><span class="ti" data-icon="star" aria-hidden="true"></span>'
            f'<span class="gh-stars-n">{short(count)}</span><span class="sr-only"> stars</span></span>')


def apply(page, count):
    """The page with the count written in, or hidden when count is None."""
    if not STARS.search(page):
        raise ValueError("index.html has no star count in its GitHub link")
    return STARS.sub(markup(count), page, count=1)


def fetch(repo, open_=urllib.request.urlopen):
    """The repository's star count from GitHub's public API, or None."""
    req = urllib.request.Request(f"https://api.github.com/repos/{repo}",
                                 headers={"Accept": "application/vnd.github+json", "User-Agent": "semper-site"})
    try:
        with open_(req, timeout=10) as res:
            n = json.load(res).get("stargazers_count")
    except (OSError, ValueError, AttributeError):
        return None
    return n if isinstance(n, int) and n >= 0 else None


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    p.add_argument("--clear", action="store_true", help="hide the count")
    p.add_argument("--repo", default=REPO)
    args = p.parse_args(argv)
    count = None if args.clear else fetch(args.repo)
    PAGE.write_text(apply(PAGE.read_text(encoding="utf-8"), count), encoding="utf-8")
    print("site: star count hidden" if count is None else f"site: {short(count)} stars")
    return 0


if __name__ == "__main__":
    sys.exit(main())
