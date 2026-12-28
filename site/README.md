# Semper website

One static page: `index.html`, `styles.css` and `assets/`. No build step, no npm, no scripts, no third-party requests. GitHub Pages publishes it at https://dalton-hq.github.io/semper/ once Pages is on (see Publish and Address).

## Preview

```
python3 -m http.server -d site 5180 --bind 127.0.0.1
```

Then open http://127.0.0.1:5180. Check it at 1440, 1024, 390 and 340 px wide, in dark and light, and with reduced motion on, with no sideways scroll at any width. Desktop Chrome will not go below about 500 px wide, so check phones with its device toolbar (or, headless, `Emulation.setDeviceMetricsOverride` over the DevTools protocol).

## Check

```
make site-check     # python3 site/check.py, then the tests: site/test_*.py
```

`make check` runs it too. It fails on:

- an em dash, the old name, all-caps labels, or a missing license line;
- a color that is not in `web/src/theme/tokens.css`;
- a request to another host, a form, a script file, or a missing local file (in the page or in `url()` in the styles);
- an absolute address that is not the site's own (`HOME` in `check.py`), or one the browser would fetch; a canonical link, `og:url` or `og:image` that is not on that address, or an `og:image` with no file; a `robots.txt` or `sitemap.xml` that does not point to it; a file the page loads that the Pages workflow does not publish;
- before the first release: a link to a download, a hero without its button to the code, a hero, a last section or a root README that does not say "Not released yet", or "notarized", "no warning" or the install command, which are not true yet;
- from the first release on: "Not released yet" left anywhere, a hero, a Download section or a root README without the install command, or a Mac download that does not say it opens with no warning;
- an install command that is not `curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh`, or a release workflow that does not put `internal/install/install.sh` in the release (DECISIONS 375);
- a release-day block that is not whole, or release day done in one file and not in the other;
- an email address, or a GitHub link to an account that is not `dalton-hq`;
- a footer or a root README without the line "All product names, logos and brands are property of their respective owners. Semper is not affiliated with or endorsed by them.", a footer that does not name Anthropic, OpenAI, Meta, Nous Research, xAI, SpaceXSI, Cursor and Anysphere, or a trademark sign next to any name (DECISIONS 185);
- one of the marks the app may show (`testdata/logos/permitted.json`), named or drawn on the site: the site shows no one's logo (DECISIONS 185, 187);
- "works with" Grok Bot, Claude Duet, OpenAI dots or Muse, on the page or in the root README: no real agent there has used Semper yet, and Meta keeps those words for connectors it has reviewed (DECISIONS 303);
- a CSS image (a mask or a background) drawn from a file instead of a `data:` URL, since Chrome draws none of those on a page opened from disk; a glyph in the styles out of step with its file in `assets/icons` (DECISIONS 141);
- a font outside `assets/fonts`, or without its license and credit;
- a page over 300 KB without fonts;
- a skipped heading or an image without `alt`;
- motion outside `prefers-reduced-motion: no-preference`;
- a third-party logo (DECISIONS 173): a file in `assets/icons` that is not one of Semper's own glyphs, a `data-icon` that names anything else, or a logo Semper took out (its file name or the start of its path, from `testdata/logos/removed.json`) anywhere in the page or the styles;
- a glyph without its file, rule or name; a provider row without its monogram tile; a tile that is not one or two capital letters;
- a wordmark that is not the Semper SVG;
- a provider or app whose `data-status` element does not say where it stands in the README's words (`STATUS` in `check.py`), a provider said to work, anything marked "Next", or a list item or table row about something untested without `data-status`;
- a root README whose Status table says something else, or that calls Hermes Agent or Claude "next";
- a shipped feature that is missing or marked "Planned";
- a build command on the page (`git clone`, `make build`, pnpm): they are in the root README only (DECISIONS 130);
- from the first release on: a hero without one "Download for Mac" button to `releases/latest/download/Semper-mac-arm64.dmg`, or a download linked by its version or by a name the table in `docs/RELEASING.md` does not list;
- a mention of Windows, Linux, iPhone, Android, the App Store or Google Play outside a `data-status` element;
- a glyph drawn as an `<img>`, a CSS rule for one glyph that sets anything but its shape, `--icon`, or a rule for one provider's tile (every provider is drawn the same way);
- a phone mockup, or a mention of 127.0.0.1.

## What the page says

The page follows the root README and says nothing it does not (DECISIONS 071, 106).

- **Downloads, never build steps** (DECISIONS 130). The hero and the Download section give the one command for Mac and Linux, `curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh` (DECISIONS 375), and every button links `https://github.com/dalton-hq/semper/releases/latest/download/<name>`, the newest release's copy of the app without the version in its name (`docs/RELEASING.md`), so the links never change.
- **Status**, as in the root README's Status table. The Mac app works. From the first release on it is signed and notarized, and the page says what that means: it opens with no warning. The Windows and Linux apps are "built, not opened on a real PC yet". iPhone and Android apps are "Planned". Hermes Agent is built and tested live on one Mac (reads, sends, approvals). Grok Bot is built and tested against stand-ins only. Claude Duet, OpenAI dots and Meta Muse come soon (DECISIONS 405): Duet is tried live on one account, the others are tested against stand-ins only. Rakazo and the Claude platforms say Later. The line on what is supported now and soon, `OFFERED` in `check.py`, is the same here and in the README. Change a line here, on the page, in the README and in `STATUS` in `check.py` in the same change.
- **How each connects.** An official API, files on your Mac, or a connector the person adds in the platform's own app. The page never says a maker is involved.
- **Shipped features carry no mark:** the Inbox, answering a choice with Undo, one thread per bot, Ask Semper, a message to several bots and saving them as a group ("Start a chat with any bot"), deadlines and their record, the keyboard, the Mac app.
- **Words.** Copy follows DESIGN 9: short sentences, plain words, sentence case, no em dashes.

## Design

The page is built from the app's own materials, so it looks like the product.

- **One light.** The page is gray, like the app. The accent appears only where something needs you: the light that ends the headline, needs-you lights, counts and the open ask. Red appears only where something broke. Buttons use the foreground color, not the accent.
- **Type.** The system stack for everything, headlines included, like the app: no webfonts (DECISIONS 400). Monospace only in code.
- **The pond** (DECISIONS 131, 142). The headline's full stop is the needs-you light: the stone. Seven rings spread from it the way ripples do: each gap a sixth wider than the one inside it, each ring fainter, the outer ones a little wider and softer. They lie on the water, seen at a slant (`perspective` and `rotateX(62deg)`), so the far side of every ring is thinner than the near side, and the headline stands on the pond with the window resting on its near edge. Each ring is a `<span>` in `.pond`, sized in `--u` (the headline's em), drawn in the text color at its own strength (`--a`, scaled by `--pond-k`), under the header's text. The Download section closes the page on the same pond, centered on its heading, with only the four widest rings: by then the ripples have travelled out. On phones (560 px and below) the hero keeps its five inner rings and the close its two widest, so neither runs through the words. They are the page's one ornament, with no color of their own: only the light wears the needs-you color.
- **The frame.** The window and the Mac download sit in a quiet shell (`.bezel`: the text color at 3%, a hairline, 8 px, radii 22 and 14), like a tray. Buttons are pills; the download one carries its arrow in a circle of its own, which moves down 2 px on hover (only with motion on).
- **The window is the hero.** The window is HTML and CSS that mirror `web/src/theme/app.css` as the app looks today: the Mac app's one-row sidebar head (window buttons, the wordmark 78 px wide, search and the sidebar button, DECISIONS 129), New chat and the Inbox with its count, Favorites with two starred agents (DECISIONS 114), New group, one needs-you signal per row (DECISIONS 122), the provider's monogram tile before every agent, the box's mode button (DECISIONS 120) above the Inbox, each provider's quiet tile and name in the sidebar's footer (DECISIONS 173). The thread card under "One thread per bot" shows what a run made, a pull request and a page (DECISIONS 123). The agents are made up, after Semper's demos (planner, travel, studio and scout on Grok Bot, Hermes, and builder, triage and daily-review on Hermes Agent), so every light shows at once, on the platforms Semper offers. Never real names. The window is centered at full width under the two-column hero (DECISIONS 116), with "Try it: answer Hermes's question." under it. At 760 px and below the window shows the app's narrow layout: no sidebar, only the Inbox. No phone mockup for now, and Semper is shown as an app with a CLI, never as a page on 127.0.0.1.
- **Answer it in place.** Hermes's question ("Which environment?") can be answered with no script: a `details` element whose summary is the Staging row. Open, it waits 5 s with Undo, then shows "You answered Staging", Hermes's light turns to working and the counts in the window drop by one (`:has()`). Under reduced motion the answer lands at once. Nothing is sent.
- **Every provider the same way.** Every provider is Semper's monogram tile in the text color, the same size in the same place: no logo and no colors of its own for any of them (no preference for any tool in how it looks; DECISIONS 173). The Providers section is one ledger row per provider, its tile, its name in the same type, and where it stands in words.
- **Motion** is only state (the working dot breathes, the needs-you ring pulses), what you do (the answer you click, the download arrow you point at, the Mac steps you unfold) and the pond. On load the headline's light settles and the rings spread from it, once, in 3.4 s: each ends where it rests, so the outer ones travel faster, as ripples do. Then, every 9 s, a faint crest of light runs out through the rings, timed by each ring's distance. Only transform and opacity: at rest Chrome paints nothing for it. All of it sits in `prefers-reduced-motion: no-preference`; with reduced motion the pond is still.
- Colors come from `web/src/theme/tokens.css`. Change them there first, then copy them here. Add no new colors.

## Share image

`assets/og.png` (1200 by 630) is the headline, the wordmark and the six lights, drawn from the same tokens and type by `python3 tools/brand/social_preview.py` (tools/brand/README.md). `og:image` points to it by its full address, `https://dalton-hq.github.io/semper/assets/og.png`, since most link previews need that; `og:url` and the canonical link are `https://dalton-hq.github.io/semper/`. `twitter:card` is `summary_large_image`, and X reads the rest from the `og:` tags. `assets/apple-touch-icon.png` is a copy of `assets/brand/`.

## Logo

`assets/semper-wordmark.svg` (black, for light) and `assets/semper-wordmark-white.svg` (white, for dark) are copies of `assets/brand/`, written by `make brand`. They appear in the top bar, the window's sidebar and the footer, swapped by `prefers-color-scheme`. The favicon is the logo's S (DESIGN 8.1).

## Open source

Semper is open source under Apache-2.0 (DECISIONS 044), in the Dalton AI organization on GitHub: https://github.com/dalton-hq. The page links the code and the README to `https://github.com/dalton-hq/semper`, the address the README's quick start uses.

## Marks and glyphs

The page shows no one else's logo (DECISIONS 173). The names of the tools Semper works with are written in plain text, which says what Semper connects to; a logo would need its owner's written permission, and Anthropic's terms, for one, ask for it. States stay lights: a mark never replaces one. Every mark sits next to the tool's name and is `aria-hidden`.

- **Providers** are Semper's monogram tile, as in the app: the provider's initial, or two letters where providers share one (Claude Duet CU, OpenAI dots OD, Meta Muse M, Hermes Agent H, Claude Managed Agents CM, Claude Code routines CC, Claude Desktop local tasks CD, Grok Bot G). `<span class="monogram" data-letters="CM" data-two>`: a hairline square in the text color, the letters drawn by CSS from `data-letters` so they stay out of the text. The same size in the same place for every provider, and no rule for one alone.
- **Services** are Semper's own glyphs by kind, the app's drawings (`web/src/components/ToolIcon.tsx`): `code.svg` for GitHub (the bar, the footer, the pull request card), beside its name. `star.svg` is the star count's. These two are the only files in `assets/icons`.
- **Drawn from the styles, not the files** (DECISIONS 141). Chrome draws no CSS mask or background from a file when the page is opened from disk (file://), so every glyph would vanish there. `site/icons.py` writes each file's shape (its viewBox and paths, without its title, size or colors) into `styles.css` as a `data:` URL in one custom property, `--icon`, which `.ti` masks with: one copy per glyph. The files stay the record. After adding or changing one, run `python3 site/icons.py`; `check.py` fails while the styles and the files differ.
- **A logo comes back** only with its owner's written permission, in one change: the file and its notice (`THIRD_PARTY_NOTICES.md`), its name in `OWN_ICONS` in `check.py` with the reason, its entry out of `testdata/logos/removed.json`, and a DECISIONS line.
- **Names.** Every platform's name belongs to its owner. Semper is independent of all of them, and the footer says so.

## The GitHub star count

The bar's GitHub link shows the repository's star count. The page runs no script and makes no request, so the count is written in when the site is published, not fetched by each visitor (DECISIONS 119):

```
python3 site/stars.py          # ask GitHub's public API, write the count in
python3 site/stars.py --clear  # hide it again
```

When GitHub cannot be read (no network, a rate limit), the count stays hidden rather than wrong. The committed page has it hidden; the Pages workflow runs `stars.py` on its copy (see Publish), so the count is as fresh as the last deploy. `site/check.py` fails if the link loses the count's markup.

## Publish

`.github/workflows/pages.yml` publishes the site to GitHub Pages on every push to `main` that touches `site/` or the workflow, and from the Actions tab (pages, Run workflow). It runs `make site-check`, writes the star count in (`stars.py`), copies only the page's files (`index.html`, `styles.css`, `assets/`, `robots.txt`, `sitemap.xml`) and deploys them with GitHub's own actions, each pinned to a commit. The checks, the scripts and this README are not published. A new file the page loads goes in the workflow's list too: `check.py` fails until it does. The job that runs the repository's code can only read it; only the deploy job, which runs GitHub's actions and nothing else, can write to Pages.

The workflow runs from `main` in `dalton-hq/semper`. It is skipped while the repository's Pages are off. A fork should drop the name: see `TRADEMARKS.md`.

## Address

The site lives at https://dalton-hq.github.io/semper/, GitHub's own address for this repository's Pages. `HOME` in `check.py` holds it, and the only absolute addresses on the page are on it.

A maintainer turns it on once:

1. **Let the organization publish a public site.** On GitHub: dalton-hq, Settings, Member privileges, "Pages creation": tick Public, Save. Only an organization owner can.
2. **Set up Pages in the repository.** dalton-hq/semper, Settings, Pages: under "Build and deployment", Source: **GitHub Actions**. Run the workflow once (Actions, pages, Run workflow).
3. Open https://dalton-hq.github.io/semper/.

For a domain of its own later: buy it, verify it for the organization, set it in the repository's Pages settings before any DNS record points at GitHub, then change `HOME`: `check.py` names every place that follows. GitHub sends visitors of the old address to the new one.

## On release day

Until the first release, `index.html` and the root README said "Not released yet", with the words for the day after waiting beside them in a comment. `make release-day` (`release_day.py`) made that switch for v0.1.0. A later release changes nothing on the page: every button links the newest one.
