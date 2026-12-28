#!/usr/bin/env python3
"""Checks the site against its rules. Standard library only, no build step.

Run from the repo root: python3 site/check.py
README.md and the page hold two texts: what is true before the first
release, and what they say from then on (release_day.py). Both are checked.
Exits 1 and lists every broken rule. site/test_check.py proves each rule
catches what it is for (make site-check runs both).
"""

import html as entities
import json
import re
import sys
import xml.etree.ElementTree as ET
from html.parser import HTMLParser
from pathlib import Path

SITE = Path(__file__).resolve().parent
sys.path.insert(0, str(SITE))

import icons  # noqa: E402
import release_day  # noqa: E402

# Where each thing stands, in the README's words (README "Status", DECISIONS
# 106). Every element marked data-status that names a subject says its phrase,
# every subject has one, and the README's status table says the same.
STATUS = [
    ("Hermes Agent", "Tested live"),
    ("Claude Managed Agents", "Later"),
    ("Claude Code routines", "Later"),
    ("Claude Desktop local tasks", "Later"),
    ("Claude Duet", "Soon. Tried live"),
    ("OpenAI dots", "Soon. Tested against stand-ins only"),
    ("Meta Muse", "Soon. Tested against stand-ins only"),
    ("Rakazo", "Later"),
    ("Grok Bot", "tested against stand-ins only"),
    ("Mac app", "Works"),
    ("Windows and Linux apps", "real PC"),
    ("iPhone", "Planned"),
    ("Android", "Planned"),
]
# What Semper offers and what comes next, in one line that the page and the
# README both say (DECISIONS 405).
OFFERED = "Supported now: Hermes Agent and Grok Bot. Soon: Claude Duet, OpenAI dots and Meta Muse."
# Only these may say they work.
WORKS = {"Mac app"}
# Platforms with no app anyone has opened: every mention sits in a data-status element.
ONLY_IN_STATUS = ["Windows", "Linux", "iPhone", "Android", "App Store", "Google Play"]
# Downloads (DECISIONS 130), once there is a release: until release day
# (release_day.py) the page links the code and no download, since every
# download would be a 404. Then every download links the newest
# release by a name without the version, a name docs/RELEASING.md says the
# release makes. The build's commands stay in the README either way.
RELEASES = "https://github.com/dalton-hq/semper/releases/"
DOWNLOAD = RELEASES + "latest/download/"
MAC_DMG = "Semper-mac-arm64.dmg"
# The one command that installs Semper (DECISIONS 375), as the page and the root
# README write it: the script is a file of the newest release, which the
# release workflow puts there.
INSTALL = f"curl -fsSL {DOWNLOAD}install.sh | sh"
SCRIPT = Path("internal") / "install" / "install.sh"
RELEASE = Path(".github") / "workflows" / "release.yml"
# The site's own address: GitHub's for this repository's Pages.
HOME = "https://dalton-hq.github.io/semper/"
NOT_RELEASED = "Not released yet"
BUILD_STEPS = re.compile(r"git clone|\bmake (build|desktop-app|desktop-dist|release)\b|\bpnpm\b|\bgo build\b", re.I)
# Shipped: shown, and never marked as planned.
SHIPPED = ["Inbox", "One thread per bot", "Start a chat with any bot", "Ask Semper", "Mac app"]
# The page, its styles and everything they load, fonts aside.
BUDGET = 300 * 1024
REPO = "https://github.com/dalton-hq/semper"
# The site's own glyphs, the only files in assets/icons (DECISIONS 173).
OWN_ICONS = {"star", "code"}
# The third-party logos Semper took out, shared with the app's tests (DECISIONS 173).
REMOVED = Path("testdata") / "logos" / "removed.json"
# The marks the app may show, under their owners' rules or on the owner's
# decision (DECISIONS 185, 187). The site shows none of them: listing what
# Semper works with is marketing.
PERMITTED = Path("testdata") / "logos" / "permitted.json"
# Site icons arrive in the app at runtime, from the daemon (DECISIONS 195):
# the site loads none, and nothing asks a favicon service.
SITE_ICONS = Path("testdata") / "logos" / "site-icons.json"
# "Works with" is a claim. No real agent on these platforms has used Semper
# yet, and Meta keeps the words for connectors it has reviewed (DECISIONS 303).
WORKS_WITH = re.compile(r"\bworks? with (?:Grok Bot|Claude Duet|OpenAI dots|(?:Meta )?Muse)\b", re.I)
# The footer and the root README say whose the names and logos are, in these
# words (DECISIONS 185), and the footer names who Semper is not affiliated with.
OWNERS = "All product names, logos and brands are property of their respective owners. Semper is not affiliated with or endorsed by them."
NOT_AFFILIATED = ["Anthropic", "OpenAI", "Meta", "Nous Research", "xAI", "SpaceXSI", "Cursor", "Anysphere"]
# What the Pages workflow publishes (site/README.md, "Publish").
PAGES = Path(".github") / "workflows" / "pages.yml"
SITEMAP_NS = "{http://www.sitemaps.org/schemas/sitemap/0.9}"
ABSOLUTE = re.compile(r"\s*(https?:)?//")


class Page(HTMLParser):
    def __init__(self, home=""):
        super().__init__()
        # The site's own address (HOME): the one absolute URL the page
        # may hold, and only where nothing is fetched.
        self.home = home
        self.canonical = []
        self.meta = {}
        self.headings = []
        self.imgs_without_alt = []
        self.external = []
        # Absolute URLs that are not the site's own.
        self.foreign = []
        self.forbidden = []
        self.landmarks = set()
        self.local = []
        self.phones_marked = 0
        self.text = []
        # Elements marked data-status: [tag, depth, text]; finished ones in status_texts.
        self.status_stack = []
        self.status_texts = []
        self.top_status_texts = []
        # List items and table rows: (marked data-status, their text).
        self.rows = []
        self.row_stack = []

    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        if re.fullmatch(r"h[1-6]", tag):
            self.headings.append(int(tag[1]))
        # alt="" is right for an image inside a mockup that already has a label.
        if tag == "img" and "alt" not in a:
            self.imgs_without_alt.append(a.get("src", "?"))
        if tag in ("form", "input", "iframe", "object", "embed"):
            self.forbidden.append(tag)
        if tag in ("header", "main", "footer", "nav"):
            self.landmarks.add(tag)
        # Anything the browser fetches on its own must be local. Plain links are fine.
        for attr in ("src", "srcset", "poster", "data"):
            if attr in a and ABSOLUTE.match(a[attr] or ""):
                self.external.append(f"<{tag} {attr}={a[attr]}>")
        if tag == "link" and a.get("rel") == "canonical":
            self.canonical.append(a.get("href") or "")
            if ABSOLUTE.match(a.get("href") or "") and not self.own(a["href"]):
                self.foreign.append(f"<link rel=canonical href={a['href']}>")
        elif tag == "link" and ABSOLUTE.match(a.get("href") or ""):
            self.external.append(f"<link href={a['href']}>")
        # The share tags are read by link previews, not the browser: absolute,
        # and on the site's own address only.
        if tag == "meta":
            key = a.get("property") or a.get("name") or ""
            content = a.get("content") or ""
            self.meta[key] = content
            if ABSOLUTE.match(content) and not self.own(content):
                self.foreign.append(f"<meta {key}={content}>")
        # The page has no scripts; a local one still needs a reason, so flag any src.
        if tag == "script" and "src" in a and not re.match(r"\s*(https?:)?//", a["src"]):
            self.external.append(f"<script src={a['src']}>")
        # Every local file the page loads must exist.
        for attr in ("src", "srcset"):
            for part in (a.get(attr) or "").split(","):
                path = part.strip().split(" ")[0]
                if path and not re.match(r"(https?:)?//|data:|#", path):
                    self.local.append(path)
        if tag == "link" and a.get("href") and not re.match(r"(https?:)?//", a["href"]):
            self.local.append(a["href"])
        if "phone" in (a.get("class") or "").split() and "data-status" in a:
            self.phones_marked += 1
        if tag in ("li", "tr"):
            self.row_stack.append(["data-status" in a, []])
        if "data-status" in a:
            self.status_stack.append([tag, 0, []])
        elif self.status_stack and tag == self.status_stack[-1][0]:
            self.status_stack[-1][1] += 1

    def own(self, url):
        return bool(self.home) and url.startswith(self.home)

    def handle_endtag(self, tag):
        if tag in ("li", "tr") and self.row_stack:
            marked, text = self.row_stack.pop()
            self.rows.append((marked, " ".join(" ".join(text).split())))
        if self.status_stack and tag == self.status_stack[-1][0]:
            if self.status_stack[-1][1] == 0:
                _, _, text = self.status_stack.pop()
                joined = " ".join(" ".join(text).split())
                self.status_texts.append(joined)
                if self.status_stack:
                    self.status_stack[-1][2].append(joined)
                else:
                    self.top_status_texts.append(joined)
            else:
                self.status_stack[-1][1] -= 1

    def handle_data(self, data):
        self.text.append(data)
        for row in self.row_stack:
            row[1].append(data)
        if self.status_stack:
            self.status_stack[-1][2].append(data)


def strip_blocks(css, opener):
    """Removes every block that starts with opener, braces matched."""
    out, i = [], 0
    while True:
        j = css.find(opener, i)
        if j < 0:
            out.append(css[i:])
            return "".join(out)
        out.append(css[i:j])
        depth, k = 0, css.index("{", j)
        while True:
            if css[k] == "{":
                depth += 1
            elif css[k] == "}":
                depth -= 1
                if depth == 0:
                    break
            k += 1
        i = k + 1


def colors(css):
    css = re.sub(r"/\*.*?\*/", "", css, flags=re.S)
    found = re.findall(r"#[0-9a-fA-F]{3,8}\b|rgba?\([^)]*\)", css)
    return {re.sub(r"\s+", "", c.lower()) for c in found}


def named(subject, text):
    return re.search(rf"\b{re.escape(subject)}\b", text) is not None


def readme_status(readme):
    """The rows of the root README's status table: (first cell, second cell)."""
    section = re.search(r"^## Status\n(.*?)(?=^## )", readme, re.S | re.M)
    rows = []
    for line in (section.group(1) if section else "").splitlines():
        cells = [c.strip() for c in line.strip().strip("|").split("|")]
        if line.startswith("|") and len(cells) >= 2 and not set(cells[0]) <= set("- "):
            rows.append((cells[0], cells[1]))
    return rows[1:] if rows and rows[0][0] == "Area" else rows


def flat(html):
    """What a reader sees of some markup, on one line."""
    return " ".join(entities.unescape(re.sub(r"<[^>]+>", " ", html)).split())


def check(site):
    """Every broken rule, as one line each: in what the files say today, and in
    what they say from the first release on."""
    missing = [f"missing {name}" for name in [*release_day.FILES, "site/styles.css", "site/README.md"] if not (site.parent / name).is_file()]
    if missing:
        return missing
    texts = {name: (site.parent / name).read_text(encoding="utf-8") for name in release_day.FILES}
    waiting = [name for name, text in texts.items() if release_day.waits(text)]
    if not waiting:
        return check_view(site, texts, released=True)
    if len(waiting) < len(texts):
        done = ", ".join(name for name in texts if name not in waiting)
        return [f"release day is one change, and {done} had it while {', '.join(waiting)} did not: make release-day"]
    try:
        now = {name: release_day.today(text) for name, text in texts.items()}
        then = {name: release_day.that_day(text) for name, text in texts.items()}
    except ValueError as err:
        return [str(err)]
    errors = check_view(site, now, released=False)
    return errors + [f"from release day on: {e}" for e in check_view(site, then, released=True) if e not in errors]


def check_view(site, texts, released):
    """Every broken rule in one state of the page and the root README."""
    errors = []
    root_readme, html = (texts[name] for name in ("README.md", "site/index.html"))
    css = (site / "styles.css").read_text(encoding="utf-8")
    readme = (site / "README.md").read_text(encoding="utf-8")
    releasing_file = site.parent / "docs" / "RELEASING.md"
    releasing = releasing_file.read_text(encoding="utf-8") if releasing_file.is_file() else ""
    tokens = site.parent / "web" / "src" / "theme" / "tokens.css"
    home = HOME

    # Copy rules.
    for name, text in (("index.html", html), ("styles.css", css), ("README.md", readme)):
        if "—" in text or "&mdash;" in text:
            errors.append(f"{name}: em dash found, use a hyphen or a colon")
    if re.search(r"text-transform\s*:\s*uppercase", css):
        errors.append("styles.css: no all-caps labels")
    for m in re.finditer(r"[\w.+-]+@[\w-]+\.[\w.]+", html):
        errors.append(f"index.html: no email address on the page, link an issue instead: {m.group(0)!r}")
    # The product is Semper. File names keep their old lowercase "oru-" prefix.
    for name, text in (("index.html", html), ("README.md", readme)):
        for m in re.finditer(r"\bOrus?\b", text):
            errors.append(f"{name}: old name near: {text[max(0, m.start() - 30) : m.end() + 30]!r}")
    license_file = site.parent / "LICENSE"
    if license_file.is_file() and "Apache License" in license_file.read_text(encoding="utf-8")[:400]:
        if "Apache-2.0" not in html:
            errors.append("index.html: say the license, Apache-2.0 (DECISIONS 044)")
    for owner in sorted(set(re.findall(r"github\.com/([\w-]+)", html)) - {"dalton-hq"}):
        errors.append(f"index.html: GitHub links go to https://github.com/dalton-hq, not {owner}")
    # The bar's GitHub link carries the star count that site/stars.py writes in
    # when the site is published (DECISIONS 119): keep its markup intact.
    if not re.search(r'<span class="gh-stars"( hidden)?><span class="ti" data-icon="star" aria-hidden="true"></span>'
                     r'<span class="gh-stars-n">[^<]*</span>', html):
        errors.append("index.html: the GitHub link lost its star count markup (site/stars.py)")

    # Structure and accessibility.
    page = Page(home)
    page.feed(html)
    if page.headings.count(1) != 1:
        errors.append(f"index.html: want exactly one h1, got {page.headings.count(1)}")
    for prev, cur in zip(page.headings, page.headings[1:]):
        if cur > prev + 1:
            errors.append(f"index.html: heading jumps from h{prev} to h{cur}")
    for src in page.imgs_without_alt:
        errors.append(f"index.html: img without alt: {src}")
    for tag in ("header", "main", "footer"):
        if tag not in page.landmarks:
            errors.append(f"index.html: missing <{tag}> landmark")
    if 'lang="en"' not in html:
        errors.append('index.html: <html lang="en"> missing')

    # No third-party requests and nothing that collects data.
    for ext in page.external:
        errors.append(f"index.html: external or scripted resource: {ext}")
    for tag in page.forbidden:
        errors.append(f"index.html: <{tag}> is not allowed")

    # The address (README "Address"): the canonical link and the share tags name
    # the site's own address, and robots.txt and the sitemap point to it.
    for ext in page.foreign:
        errors.append(f"index.html: an absolute address that is not the site's own ({home}): {ext}")
    if page.canonical != [home]:
        errors.append(f'index.html: want one <link rel="canonical" href="{home}">, got {page.canonical}')
    if page.meta.get("og:url") != home:
        errors.append(f'index.html: og:url must be {home}')
    image = page.meta.get("og:image", "")
    if not image.startswith(home):
        errors.append(f"index.html: og:image must be absolute on the site's own address ({home}assets/og.png), since most link previews need that: {image!r}")
    elif not (site / image.removeprefix(home)).is_file():
        errors.append(f"index.html: og:image names a missing file site/{image.removeprefix(home)}")
    if page.meta.get("twitter:card") != "summary_large_image":
        errors.append('index.html: want <meta name="twitter:card" content="summary_large_image">')
    robots = (site / "robots.txt").read_text(encoding="utf-8") if (site / "robots.txt").is_file() else ""
    if f"Sitemap: {home}sitemap.xml" not in robots:
        errors.append(f"site/robots.txt: say where the sitemap is: Sitemap: {home}sitemap.xml")
    try:
        locs = [(e.text or "").strip() for e in ET.parse(site / "sitemap.xml").getroot().iter(SITEMAP_NS + "loc")]
    except (OSError, ET.ParseError) as err:
        locs = [f"unreadable: {err}"]
    if locs != [home]:
        errors.append(f"site/sitemap.xml: want the one page, {home}, got {locs}")
    if re.search(r"@import|url\(\s*['\"]?(https?:)?//", css):
        errors.append("styles.css: external resource")
    css_files = re.findall(r"url\(\s*['\"]?([^'\")]+)['\"]?\s*\)", re.sub(r"/\*.*?\*/", "", css, flags=re.S))
    for path in css_files:
        if not path.startswith(("data:", "#")) and not (site / path).is_file():
            errors.append(f"styles.css: missing file site/{path}")
    # Every image draws however the page is opened (DECISIONS 141): Chrome draws
    # no CSS mask or background from a file on a page opened from disk. Fonts
    # load there, so they stay files.
    for path in re.findall(r"url\(\s*['\"]?([^'\")]+)", strip_blocks(re.sub(r"/\*.*?\*/", "", css, flags=re.S), "@font-face")):
        if not path.startswith(("data:", "#")):
            errors.append(f"styles.css: {path} is drawn from a file, and Chrome draws nothing from a file on a page opened from disk: make it a data: URL (site/icons.py)")
    # The headline face is a local, licensed subset (DECISIONS 071).
    for block in re.findall(r"@font-face\s*\{[^}]*\}", css):
        for path in re.findall(r"url\(\s*['\"]?([^'\")]+)", block):
            if not path.startswith("assets/fonts/"):
                errors.append(f"styles.css: fonts live in site/assets/fonts, not {path}")
        if not (site / "assets" / "fonts" / "OFL.txt").is_file():
            errors.append("site/assets/fonts/OFL.txt: ship the font's license with it")
        if "SIL Open Font License" not in readme:
            errors.append("README.md: credit the font and its license (SIL Open Font License)")

    # Page weight, fonts aside.
    loaded = {"index.html", "styles.css"} | set(page.local) | set(css_files)
    weight = sum(
        (site / p).stat().st_size
        for p in loaded
        if not p.startswith(("data:", "#")) and not p.endswith((".woff2", ".woff")) and (site / p).is_file()
    )
    if weight > BUDGET:
        errors.append(f"site: {weight // 1024} KB without fonts, over the {BUDGET // 1024} KB budget")

    # Where things stand, in the README's words (DECISIONS 106).
    visible = " ".join(page.text)
    for subject, phrase in STATUS:
        marked = [t for t in page.status_texts if named(subject, t)]
        if not marked:
            errors.append(f"index.html: say where {subject} stands in a data-status element ({phrase!r})")
        for text in marked:
            if phrase.lower() not in text.lower():
                errors.append(f"index.html: {subject} must say {phrase!r} where it is marked: {text[:70]}")
            if subject not in WORKS and re.search(r"\bWorks\b", text):
                errors.append(f"index.html: {subject} does not work yet in the README's words: {text[:70]}")
    for text in page.status_texts:
        if re.search(r"\bNext\b", text):
            errors.append(f"index.html: nothing is 'Next' any more, say where it stands: {text[:70]}")
    for name, text in (("index.html", html), ("README.md (root)", root_readme)):
        for m in re.finditer(r"\b(Hermes Agent|Claude)\b[^.\n<]{0,60}\bnext\b", text, re.I):
            errors.append(f"{name}: Hermes Agent and Claude are built, not next: {m.group(0)[:70]!r}")
    marked_text = " ".join(page.top_status_texts)
    for word in ONLY_IN_STATUS:
        pattern = rf"\b{re.escape(word)}\b"
        if len(re.findall(pattern, visible)) > len(re.findall(pattern, marked_text)):
            errors.append(f"index.html: no one has opened a '{word}' app yet, so every mention sits in a data-status element")
    # A list item or a table row about something that does not work yet carries the mark itself.
    for marked, text in page.rows:
        subjects = [s for s, _ in STATUS if s not in WORKS and named(s, text)]
        if subjects and not marked:
            errors.append(f"index.html: the row about {subjects[0]} needs data-status: {text[:60]}")
    for name in SHIPPED:
        if name not in html:
            errors.append(f"index.html: the shipped feature '{name}' is missing")
        elif any(name in t and "Planned" in t for t in page.status_texts):
            errors.append(f"index.html: '{name}' has shipped, do not mark it Planned")
    for name, text in (("index.html", html), ("README.md (root)", root_readme)):
        if OFFERED not in " ".join(re.sub(r"</?strong>", "", text).split()):
            errors.append(f"{name}: say {OFFERED!r}")
    # The README's status table says the same.
    rows = readme_status(root_readme)
    for subject, phrase in STATUS:
        hits = [(a, b) for a, b in rows if named(subject, a)]
        if not hits:
            errors.append(f"README.md (root): the Status table has no row for {subject}")
        for a, b in hits:
            if phrase not in b:
                errors.append(f"README.md (root): the Status row '{a}' must say {phrase!r}, as the site does")

    # The build's commands live in the root README only.
    for m in BUILD_STEPS.finditer(html):
        errors.append(f"index.html: no build commands on the site, they are in the README: {m.group(0)!r}")
    hero = html[: html.find("</header>")]
    section = re.search(r'<section\b[^>]*\bid="download"[^>]*>(.*?)</section>', html, re.S)
    get = section.group(1) if section else ""
    install = INSTALL
    said = {"index.html": flat(html), "README.md (root)": " ".join(root_readme.split())}
    for name, text in said.items():
        for m in re.finditer(r"curl [^|`]*\| *(?:ba|z)?sh\b", text):
            if m.group(0) != install:
                errors.append(f"{name}: the install command is {install!r}, not {m.group(0)!r}")
    if released:
        errors += check_downloads(html, said, hero, get, install, releasing)
    else:
        errors += check_before_the_release(html, said, hero, get, install)
    if "Mac first" in html:
        errors.append('index.html: no "Mac first"')
    if "127.0.0.1" in html:
        errors.append("index.html: Semper is an app, not a page on 127.0.0.1")
    if page.phones_marked or re.search(r'class="phone\b', html):
        errors.append("index.html: no phone mockup for now; the Mac window is the product visual")
    for path in page.local:
        if not (site / path).is_file():
            errors.append(f"index.html: missing file site/{path}")
    # The release holds the script the install command asks for.
    release = site.parent / RELEASE
    if release.is_file() and f"cp {SCRIPT} release-files/install.sh" not in release.read_text(encoding="utf-8"):
        errors.append(f"{RELEASE}: puts no {SCRIPT} in the release as install.sh, which the install command asks for")
    # The Pages workflow publishes every file the page loads.
    workflow = site.parent / PAGES
    if workflow.is_file():
        copied = re.search(r"cp -R ((?:site/\S+ )+)_site/", workflow.read_text(encoding="utf-8"))
        published = {p.removeprefix("site/") for p in (copied.group(1).split() if copied else [])}
        needed = {"index.html", "styles.css", "robots.txt", "sitemap.xml"}
        needed |= {p.split("/")[0] for p in set(page.local) | set(css_files) if not p.startswith(("data:", "#"))}
        for name in sorted(needed - published):
            errors.append(f"{PAGES}: publishes no site/{name}, which the site needs")

    # Marks (DECISIONS 040, 106, 173): no third-party logo. A provider is Semper's
    # monogram tile and a service Semper's own glyph by kind (assets/icons holds
    # only those), a name next to every mark, never in place of a light, and
    # every one drawn the same way: no rule for one alone.
    removed = removed_logos(site.parent)
    if removed is None:
        errors.append(f"cannot read {REMOVED}")
        removed = {"files": [], "paths": []}
    icon_dir = site / "assets" / "icons"
    for f in sorted(icon_dir.glob("*")) if icon_dir.is_dir() else []:
        if f.stem not in OWN_ICONS or f.suffix != ".svg":
            errors.append(f"site/assets/icons/{f.name}: only Semper's own glyphs live here ({', '.join(sorted(OWN_ICONS))}); another's logo needs its owner's written permission first (DECISIONS 173)")
    for name, text in (("index.html", html), ("styles.css", css)):
        for d in removed["paths"]:
            if d in text:
                errors.append(f"{name} draws a logo Semper took out ({d}, DECISIONS 173)")
        for f in removed["files"]:
            if f"/{f}" in text:
                errors.append(f"{name} names {f}, a logo Semper took out (DECISIONS 173)")
    # The app's permitted marks are for the app (DECISIONS 185, 187): not here yet.
    permitted = permitted_marks(site.parent)
    if permitted is None:
        errors.append(f"cannot read {PERMITTED}")
        permitted = []
    for name, text in (("index.html", html), ("styles.css", css)):
        for owner, file, path in permitted:
            if re.search(rf"""(?:^|[/("'\s]){re.escape(file)}""", text):
                errors.append(f"{name} names {file}: the app may show {owner}'s mark, the site may not yet (DECISIONS 185, 187)")
            if path and path in text:
                errors.append(f"{name} draws {owner}'s mark: the app may show it, the site may not yet (DECISIONS 185, 187)")
    # Site icons are the app's, fetched at runtime (DECISIONS 195): none on the site, no favicon service.
    site_icons = site_icon_rules(site.parent)
    if site_icons is None:
        errors.append(f"cannot read {SITE_ICONS}")
        site_icons = {"route": "/siteicons/", "never": []}
    for name, text in (("index.html", html), ("styles.css", css)):
        if site_icons["route"] in text:
            errors.append(f"{name} loads a site icon: they are the app's, fetched at runtime, never on the site (DECISIONS 195)")
        for n in site_icons["never"]:
            if n in text:
                errors.append(f"{name} asks a favicon service ({n}): it would learn every link (DECISIONS 195)")
    used = set(re.findall(r'data-icon="([a-z0-9-]+)"', html))
    for slug in sorted(used - OWN_ICONS):
        errors.append(f"index.html: no third-party logo on the site ({slug}): name the provider or tool in text (DECISIONS 172)")
    icon_dir = site / "assets" / "icons"
    for f in sorted(icon_dir.glob("*.svg")) if icon_dir.is_dir() else []:
        if f.stem not in OWN_ICONS:
            errors.append(f"site/assets/icons/{f.name}: no third-party logo on the site (DECISIONS 172)")
    for slug in sorted(used):
        if slug not in OWN_ICONS:
            errors.append(f"index.html: data-icon=\"{slug}\" is not one of Semper's own glyphs; a provider is a monogram tile (DECISIONS 173)")
        if not (icon_dir / f"{slug}.svg").is_file():
            errors.append(f"site/assets/icons/{slug}.svg is missing")
        if f'[data-icon="{slug}"]' not in css:
            errors.append(f'styles.css: no rule for [data-icon="{slug}"]')
    if re.search(r"<img\b[^>]*src=\"assets/icons/", html):
        errors.append("index.html: draw every glyph as a .ti mask in the text color, never as an <img>")
    for sel, body in re.findall(r"([^{}]+)\{([^{}]*)\}", re.sub(r"/\*.*?\*/", "", css, flags=re.S)):
        if "[data-icon=" in sel:
            props = {p.split(":")[0].strip() for p in body.split(";") if ":" in p}
            if props - {"--icon"}:
                errors.append(f"styles.css: one tool icon styled apart from the rest: {sel.strip()}")
        if "[data-letters" in sel:
            errors.append(f"styles.css: one provider's tile styled apart from the rest: {sel.strip()}")
    # Each icon in styles.css is its file's shape (site/icons.py).
    if icon_dir.is_dir() and icons.block(icon_dir) not in css:
        errors.append("styles.css: the tool icons are out of step with site/assets/icons: run python3 site/icons.py")
    for m in re.finditer(r'<span\b[^>]*\bclass="[^"]*\bmonogram\b[^"]*"[^>]*>', html):
        letters = re.search(r'data-letters="([^"]*)"', m.group(0))
        if not letters or not re.fullmatch(r"[A-Z]{1,2}", letters.group(1)):
            errors.append(f"index.html: a monogram tile is one or two capital letters in data-letters: {m.group(0)}")
        elif (len(letters.group(1)) == 2) != (" data-two" in m.group(0)):
            errors.append(f"index.html: a two-letter tile says data-two, a one-letter tile does not: {m.group(0)}")
    for row in re.finditer(r'<li class="provider"[^>]*>(.*?)</li>', html, re.S):
        name = re.search(r'class="provider-name">([^<]+)<', row.group(1))
        if name and not re.search(rf'<span class="monogram logo"[^>]*data-name="{re.escape(name.group(1))}"', row.group(1)):
            errors.append(f"index.html: the row about {name.group(1)} needs its monogram tile (DECISIONS 173)")
    for m in re.finditer(r"<(?:span|img)\b[^>]*\bdata-name=\"([^\"]+)\"[^>]*>", html):
        tag, name = m.group(0), m.group(1)
        if 'aria-hidden="true"' not in tag:
            errors.append(f"index.html: icon for {name} should be aria-hidden next to its name")
        after = re.sub(r"<[^>]+>", " ", html[m.end() : m.end() + 400])
        if name.lower() not in " ".join(after.split()).lower()[:120]:
            errors.append(f"index.html: icon for {name} is not followed by its name")
    if re.search(r'class="light-slot">\s*<(span|img)[^>]*\b(data-icon|data-letters)=', html):
        errors.append("index.html: an icon sits where a light belongs")
    # No claim a platform has not earned, on the page and in the root README.
    for name, text in (("index.html", html), ("README.md (root)", root_readme)):
        for m in WORKS_WITH.finditer(" ".join(text.split())):
            errors.append(f"{name}: no real agent there has used Semper yet, so say how it connects, not {m.group(0)!r} (DECISIONS 303)")

    # The wordmark is the Semper SVG, light and dark (DESIGN 8.1).
    for f in ("assets/semper-wordmark.svg", "assets/semper-wordmark-white.svg"):
        if f not in html:
            errors.append(f"index.html: wordmark {f} not used")
    if not re.search(r'<img[^>]*src="assets/semper-wordmark[^"]*"[^>]*alt="Semper"', html):
        errors.append('index.html: the hero wordmark needs alt="Semper"')
    footer = re.search(r"<footer\b.*?</footer>", html, re.S)
    foot = " ".join(re.sub(r"<[^>]+>", " ", footer.group(0) if footer else "").split())
    if OWNERS not in foot:
        errors.append(f'index.html: the footer says "{OWNERS}"')
    missing = [n for n in NOT_AFFILIATED if not re.search(rf"\b{re.escape(n)}\b", foot)]
    if missing:
        errors.append(f"index.html: the footer names {', '.join(NOT_AFFILIATED)}")
    if OWNERS not in " ".join(root_readme.split()):
        errors.append(f'README.md (root): say "{OWNERS}"')
    # Anthropic's rules ask for no trademark sign on its marks; Semper puts one on nobody's.
    for name, text in (("index.html", html), ("README.md (root)", root_readme)):
        if "\u2122" in text or "\u00ae" in text or "&trade;" in text or "&reg;" in text:
            errors.append(f"{name}: no \u2122 or \u00ae next to a name (DECISIONS 185)")

    # Colors come from the app's tokens only.
    if not tokens.is_file():
        errors.append(f"cannot read {tokens}")
    else:
        allowed = colors(tokens.read_text(encoding="utf-8"))
        for c in sorted(colors(css) - allowed):
            errors.append(f"styles.css: color {c} is not in web/src/theme/tokens.css")

    # Motion only under no-preference; monospace only for code.
    calm = strip_blocks(css, "@media (prefers-reduced-motion: no-preference)")
    if re.search(r"(?<![-\w])(animation|transition)\s*:", calm):
        errors.append("styles.css: motion outside @media (prefers-reduced-motion: no-preference)")
    for sel, body in re.findall(r"([^{}]+)\{([^{}]*)\}", re.sub(r"/\*.*?\*/", "", css, flags=re.S)):
        if "var(--font-mono)" in body and not re.search(r"\b(code|pre)\b", sel):
            errors.append(f"styles.css: monospace outside code: {sel.strip()}")

    return errors


def check_before_the_release(html, said, hero, get, install):
    """There is no release yet: the page links the code, says so, and offers no download."""
    errors = []
    if not re.search(rf'<a\b[^>]*\bbtn-main\b[^>]*href="{re.escape(REPO)}"', hero):
        errors.append(f"index.html: the hero needs one obvious button to the code, {REPO}")
    if NOT_RELEASED not in said["README.md (root)"]:
        errors.append(f'README.md (root): say "{NOT_RELEASED}" until the first release')
    if NOT_RELEASED not in hero or NOT_RELEASED not in get:
        errors.append(f'index.html: say "{NOT_RELEASED}" in the hero and in the section download, until the first release')
    if f'href="{REPO}#' not in get:
        errors.append("index.html: the section download links the README's build steps")
    for href in re.findall(r'href="([^"]*/releases\b[^"]*)"', html):
        errors.append(f"index.html: there is no release yet, so this link finds nothing: {href}")
    for name, text in said.items():
        for m in re.finditer(r"\bnotarized\b|\bno warning\b|" + re.escape(install), text):
            errors.append(f"{name}: not true before the first release, so it waits in the release-day block: {m.group(0)!r}")
    return errors


def check_downloads(html, said, hero, get, install, releasing):
    """There is a release: the one command, and downloads that keep working (DECISIONS 130, 375)."""
    errors = []
    for name, text in said.items():
        if NOT_RELEASED.lower() in text.lower():
            errors.append(f"{name}: Semper is released, take {NOT_RELEASED!r} off")
    if not re.search(rf'<a\b[^>]*href="{re.escape(DOWNLOAD + MAC_DMG)}"[^>]*>\s*Download for Mac', hero):
        errors.append(f'index.html: the hero needs one obvious "Download for Mac" button, linking {DOWNLOAD}{MAC_DMG}')
    for href in re.findall(r'href="([^"]*/releases\b[^"]*)"', html):
        if href == RELEASES + "latest":
            continue
        if not href.startswith(DOWNLOAD):
            errors.append(f"index.html: link the newest release, releases/latest/download/<name without the version>, not {href}")
        elif href.removeprefix(DOWNLOAD) not in releasing:
            errors.append(f"index.html: the release has no {href.removeprefix(DOWNLOAD)} (the table in docs/RELEASING.md)")
    for where, text in (("the hero", flat(hero)), ("Download", flat(get))):
        if install not in text:
            errors.append(f"index.html: {where} gives the one command: {install}")
    if install not in said["README.md (root)"]:
        errors.append(f"README.md (root): give the one command: {install}")
    # Signed and notarized, so the page says what that means to a person.
    card = get[get.find(MAC_DMG) :]
    if "opens with no warning" not in flat(card[: card.find("<h3")]):
        errors.append('index.html: the Mac download says "opens with no warning", after its button')
    return errors


def removed_logos(root):
    """The logos Semper took out, by file and path (testdata/logos/removed.json), or None."""
    try:
        data = json.loads((root / REMOVED).read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    return {"files": list(data.get("files", [])), "paths": list(data.get("paths", []))}


def permitted_marks(root):
    """The marks the app may show: (owner, file name, start of its path), or None."""
    try:
        data = json.loads((root / PERMITTED).read_text(encoding="utf-8"))
        return [(m["owner"], m["file"].rsplit("/", 1)[-1], m.get("path", "")) for m in data["marks"]]
    except (OSError, ValueError, KeyError, TypeError):
        return None


def site_icon_rules(root):
    """The site icons' route and the favicon services nothing may ask (testdata/logos/site-icons.json), or None."""
    try:
        data = json.loads((root / SITE_ICONS).read_text(encoding="utf-8"))
        return {"route": str(data["route"]), "never": [str(n) for n in data["never"]]}
    except (OSError, ValueError, KeyError, TypeError):
        return None


def main():
    errors = check(SITE)
    if errors:
        print("\n".join(errors))
        return 1
    print("site: all checks pass")
    return 0


if __name__ == "__main__":
    sys.exit(main())
