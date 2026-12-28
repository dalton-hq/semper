"""Tests for site/check.py: the site passes, and each rule catches what it is for.

Each case copies the site, the root README, docs/RELEASING.md, LICENSE, the Pages
workflow and the app's color tokens into a temporary tree, breaks one thing, and
expects the check to say so.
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
ROOT = HERE.parent
sys.path.insert(0, str(HERE))

import check  # noqa: E402
import release_day  # noqa: E402


class SiteCheckTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.site = self.tmp / "site"
        shutil.copytree(HERE, self.site, ignore=shutil.ignore_patterns("__pycache__"))
        shutil.copy(ROOT / "README.md", self.tmp / "README.md")
        shutil.copy(ROOT / "LICENSE", self.tmp / "LICENSE")
        (self.tmp / "docs").mkdir()
        shutil.copy(ROOT / "docs/RELEASING.md", self.tmp / "docs/RELEASING.md")
        (self.tmp / "web/src/theme").mkdir(parents=True)
        shutil.copy(ROOT / "web/src/theme/tokens.css", self.tmp / "web/src/theme/tokens.css")
        (self.tmp / ".github/workflows").mkdir(parents=True)
        for name in ("pages.yml", "release.yml"):
            shutil.copy(ROOT / ".github/workflows" / name, self.tmp / ".github/workflows" / name)
        (self.tmp / "testdata/logos").mkdir(parents=True)
        shutil.copy(ROOT / "testdata/logos/removed.json", self.tmp / "testdata/logos/removed.json")
        shutil.copy(ROOT / "testdata/logos/permitted.json", self.tmp / "testdata/logos/permitted.json")
        shutil.copy(ROOT / "testdata/logos/site-icons.json", self.tmp / "testdata/logos/site-icons.json")

    def tearDown(self):
        shutil.rmtree(self.tmp)

    def edit(self, path, old, new, count=1):
        f = self.tmp / path
        text = f.read_text(encoding="utf-8")
        self.assertIn(old, text, f"{path} no longer has {old!r}: update this test")
        f.write_text(text.replace(old, new, count), encoding="utf-8")

    def release(self):
        """The files as release day leaves them (site/release_day.py)."""
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            release_day.main(self.tmp)

    def before(self):
        # Once the switch is made, the tests of the time before it can go.
        if not release_day.waits((self.tmp / "README.md").read_text(encoding="utf-8")):
            self.skipTest("release day has passed")

    def assertCaught(self, part):
        errors = check.check(self.site)
        self.assertTrue(any(part in e for e in errors), f"want an error with {part!r}, got {errors}")

    def test_the_site_passes(self):
        self.assertEqual(check.check(self.site), [])

    def test_a_built_provider_marked_next(self):
        self.edit("site/index.html", "Later. Tested against stand-ins only</span>", "Next</span>")
        self.assertCaught("nothing is 'Next' any more")

    def test_hermes_without_its_live_test(self):
        self.edit("site/index.html", "Built. Tested live on one Mac: reads, sends, approvals", "Built, tested against mocks only")
        self.assertCaught("Hermes Agent must say 'Tested live'")

    def test_a_later_platform_said_to_work(self):
        self.edit("site/index.html", "Later. Tested against stand-ins only</span>", "Works. Tested against stand-ins only</span>")
        self.assertCaught("Rakazo does not work yet")
        self.assertCaught("Rakazo must say 'Later'")

    def test_a_provider_with_no_status(self):
        self.edit("site/index.html", "Never run against a real account", "Coming along")
        self.edit("site/index.html", "Built, tested against stand-ins only", "Built")
        self.assertCaught("Grok Bot must say 'tested against stand-ins only'")

    def test_a_platform_that_comes_soon_said_to_be_here(self):
        self.edit("site/index.html", "Soon. Tried live on one account", "Tried live on one account")
        self.assertCaught("Claude Duet must say 'Soon. Tried live'")

    def test_the_line_on_what_is_supported(self):
        self.edit("README.md", "<strong>Supported now:</strong> Hermes Agent and Grok Bot.", "<strong>Supported now:</strong> Hermes Agent, Grok Bot and Claude Duet.")
        self.assertCaught("README.md (root): say 'Supported now: Hermes Agent and Grok Bot. Soon: Claude Duet, OpenAI dots and Meta Muse.'")

    def test_windows_outside_its_status(self):
        self.edit("site/index.html", "Local first and open source.", "Local first and open source, for Mac and Windows.")
        self.assertCaught("'Windows' app yet")

    def test_linux_outside_its_status(self):
        self.edit("site/index.html", "Local first and open source.", "Local first and open source, for Mac and Linux.")
        self.assertCaught("'Linux' app yet")

    def test_a_row_about_an_untested_provider_without_its_mark(self):
        self.edit("site/index.html", '<li class="provider" data-status>\n          <span class="provider-id"><span class="monogram logo" data-letters="CC" data-two data-name="Claude Code routines"', '<li class="provider">\n          <span class="provider-id"><span class="monogram logo" data-letters="CC" data-two data-name="Claude Code routines"')
        self.assertCaught("the row about Claude Code routines needs data-status")

    def test_the_readme_disagrees(self):
        self.edit("README.md", "| Hermes Agent | Built. Tested live on one Mac: reads, sends, approvals |", "| Hermes Agent | Built, tested against mocks only |")
        self.assertCaught("README.md (root): the Status row 'Hermes Agent' must say 'Tested live'")

    def test_the_readme_says_next(self):
        self.edit("README.md", "Free and open source (Apache 2.0).", "Hermes Agent and Claude next.")
        self.assertCaught("Hermes Agent and Claude are built, not next")

    # The two states of the page and the root README (site/release_day.py, DECISIONS 375).
    def test_the_site_passes_from_release_day_on(self):
        self.release()
        self.assertEqual(check.check(self.site), [])

    def test_a_note_that_is_missing_before_the_release(self):
        self.before()
        for name, old, caught in (("site/index.html", "Not released yet: there", "in the hero and in the section download"),
                                  ("site/index.html", "Not released yet. On GitHub", "in the hero and in the section download"),
                                  ("README.md", "Not released yet: you build", 'README.md (root): say "Not released yet"')):
            with self.subTest(old=old):
                text = (self.tmp / name).read_text(encoding="utf-8")
                self.edit(name, old, old.replace("Not released yet", "Out now"))
                self.assertCaught(caught)
                (self.tmp / name).write_text(text, encoding="utf-8")

    def test_what_is_not_true_yet(self):
        self.before()
        for name, old, new in (("site/index.html", "it opens there.", "it opens there. It is notarized."),
                               ("site/index.html", "it opens there.", "it opens with no warning."),
                               ("README.md", "## Why\n", "`curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh`\n\n## Why\n")):
            with self.subTest(new=new):
                text = (self.tmp / name).read_text(encoding="utf-8")
                self.edit(name, old, new)
                self.assertCaught("not true before the first release")
                (self.tmp / name).write_text(text, encoding="utf-8")

    def test_release_day_in_one_file_only(self):
        self.before()
        text = (self.tmp / "README.md").read_text(encoding="utf-8")
        (self.tmp / "README.md").write_text(release_day.that_day(text), encoding="utf-8")
        self.assertCaught("release day is one change, and README.md had it")

    def test_a_broken_release_day_block(self):
        self.before()
        self.edit("site/index.html", "<!-- after the release:", "<!-- after it:")
        self.assertCaught("a block that is not whole")

    def test_not_released_after_the_release(self):
        self.release()
        self.edit("README.md", "## Why\n", "Not released yet.\n\n## Why\n")
        self.assertCaught("Semper is released, take")

    def test_another_install_command(self):
        self.release()
        self.edit("README.md", "https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh", "https://example.com/install.sh | sh")
        self.assertCaught("the install command is")

    def test_a_mac_download_that_does_not_say_how_it_opens(self):
        self.release()
        self.edit("site/index.html", "notarized by Apple, so it opens with no warning", "notarized by Apple")
        self.assertCaught('the Mac download says "opens with no warning"')

    def test_a_site_without_the_install_script(self):
        self.edit(".github/workflows/release.yml", "cp internal/install/install.sh release-files/install.sh", "true")
        self.assertCaught("puts no internal/install/install.sh")

    # Before the first release: the code, and no download (every one is a 404).
    def test_a_download_before_there_is_a_release(self):
        self.before()
        self.edit("site/index.html", 'href="https://github.com/dalton-hq/semper">Get the code', 'href="https://github.com/dalton-hq/semper/releases/latest/download/Semper-mac-arm64.dmg">Get the code')
        self.assertCaught("there is no release yet")
        self.assertCaught("one obvious button to the code")

    def test_the_page_without_the_way_to_the_build_steps(self):
        self.before()
        self.edit("site/index.html", "dalton-hq/semper#", "dalton-hq/semper/", count=-1)
        self.assertCaught("links the README's build steps")

    def test_an_email_address_on_the_page(self):
        self.edit("site/index.html", "Latin for always.", "Latin for always. ada@example.com")
        self.assertCaught("no email address")

    def test_a_github_link_to_another_account(self):
        self.edit("site/index.html", 'href="https://github.com/dalton-hq"', 'href="https://github.com/ada"')
        self.assertCaught("not ada")

    # Build commands stay in the README; downloads come with the release (DECISIONS 130).
    def test_build_steps_on_the_site(self):
        self.edit("site/index.html", ">README</a>", ">Run make build</a>")
        self.assertCaught("no build commands")

    def test_git_clone_on_the_site(self):
        self.edit("site/index.html", "Try it: answer Hermes's question.", "Try it: git clone the code.")
        self.assertCaught("no build commands")

    def test_the_hero_without_download_for_mac(self):
        self.release()
        self.edit("site/index.html", "Semper-mac-arm64.dmg\">Download for Mac", "Semper-mac-arm64.dmg\">Get the app")
        self.assertCaught('"Download for Mac"')

    def test_a_download_with_the_version_in_its_link(self):
        self.release()
        self.edit("site/index.html", "releases/latest/download/Semper-win-x64.exe", "releases/download/v0.1.0/Semper-0.1.0-win-x64.exe")
        self.assertCaught("releases/latest/download/")

    def test_a_download_the_release_does_not_make(self):
        self.release()
        self.edit("site/index.html", "latest/download/Semper-linux-amd64.deb", "latest/download/Semper-linux-amd64.rpm")
        self.assertCaught("the release has no Semper-linux-amd64.rpm")

    def test_an_icon_in_its_own_colors(self):
        self.edit("site/index.html", '<span class="ti" data-icon="star" aria-hidden="true"></span>', '<img src="assets/icons/star.svg" alt="" aria-hidden="true">')
        self.assertCaught("never as an <img>")

    def test_one_icon_styled_apart(self):
        self.edit("site/styles.css", '.ti[data-icon="star"] {\n', '.ti[data-icon="star"] {\n  width: 20px;\n')
        self.assertCaught("one tool icon styled apart from the rest")

    # No third-party logo on the page (DECISIONS 173): providers are Semper's
    # monogram tiles and services Semper's own glyphs by kind.
    def test_a_provider_logo_as_an_image(self):
        self.edit("site/index.html", '<span class="monogram logo" data-letters="CM" data-two data-name="Claude Managed Agents" aria-hidden="true"></span>', '<img class="logo" src="assets/icons/claude-color.svg" alt="" data-name="Claude Managed Agents" aria-hidden="true">')
        self.assertCaught("never as an <img>")
        self.assertCaught("the row about Claude Managed Agents needs its monogram tile")

    def test_a_third_party_logo_file(self):
        (self.site / "assets/icons/grokbot.svg").write_text('<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><path d="M1 1h2v2z"/></svg>', encoding="utf-8")
        self.assertCaught("site/assets/icons/grokbot.svg: only Semper's own glyphs")

    def test_a_provider_drawn_as_an_icon(self):
        self.edit("site/index.html", '<span class="sb-name"><span class="monogram" data-letters="G"></span>scout</span>', '<span class="sb-name"><span class="ti" data-icon="grokbot"></span>scout</span>')
        self.assertCaught('data-icon="grokbot" is not one of Semper\'s own glyphs')

    def test_a_removed_logo_drawn_in_the_styles(self):
        self.edit("site/styles.css", ".btn:active {\n", ".btn:active {\n  --x: 'M12 .297c-6.63 0-12 5.373';\n")
        self.assertCaught("styles.css draws a logo Semper took out")

    def test_a_removed_logo_named_on_the_page(self):
        self.edit("site/index.html", "<title>", '<link rel="preload" href="assets/icons/hermesagent.svg" as="image"><title>')
        self.assertCaught("index.html names hermesagent.svg, a logo Semper took out")

    # The app shows a few marks under their owners' rules (DECISIONS 185). The
    # site shows none of them yet: a page that lists what Semper works with
    # is marketing, and its owners have not said yes to that.
    def test_provider_marks_stay_in_the_app(self):
        self.edit("site/index.html", "<title>", '<img src="claude-icon.svg"><img src="openai-light.svg"><img src="openai-dark.svg"><title>')
        for name in ("claude-icon.svg", "openai-light.svg", "openai-dark.svg"):
            self.assertCaught(f"index.html names {name}: the app may show")

    def test_a_mark_the_app_may_show_named_on_the_page(self):
        self.edit("site/index.html", "<title>", '<link rel="preload" href="assets/GitHub_Invertocat_Black.svg" as="image"><title>')
        self.assertCaught("index.html names GitHub_Invertocat_Black.svg: the app may show GitHub's mark, the site may not yet")

    def test_a_mark_the_app_may_show_drawn_in_the_styles(self):
        self.edit("site/styles.css", ".btn:active {\n", ".btn:active {\n  --x: 'M1.22541 61.5228c-.2225.9485';\n")
        self.assertCaught("styles.css draws Linear's mark: the app may show it, the site may not yet")

    # The owner's decision brought more marks into the app (DECISIONS 187),
    # in full color since 188: Gmail's, Slack's, Notion's, X's, LinkedIn's.
    # Marketing still shows none.
    def test_a_mark_the_owner_decided_on_drawn_on_the_page(self):
        self.edit("site/index.html", "<title>", '<svg viewBox="0 0 192 192"><path d="M8,46v16l18.35,17.76L48,92l4-26.93L48,40" fill="#C5221F"/></svg><title>')
        self.assertCaught("index.html draws Google's mark: the app may show it, the site may not yet")

    def test_linkedins_file_named_in_the_styles(self):
        self.edit("site/styles.css", ".btn:active {\n", ".btn:active {\n  background: url(assets/LI-In-Bug.png);\n")
        self.assertCaught("styles.css names LI-In-Bug.png: the app may show LinkedIn's mark, the site may not yet")

    def test_a_file_whose_name_only_ends_like_a_marks(self):
        # "x.svg" was X's drawing in the app; "box.svg" on the site is not it.
        self.edit("site/index.html", "<title>", '<link rel="preload" href="assets/icons/box.svg" as="image"><title>')
        errors = check.check(self.site)
        self.assertFalse(any("names x.svg" in e for e in errors), errors)

    def test_hermes_agents_icon_as_a_file_on_the_site(self):
        shutil.copy(ROOT / "web/src/assets/marks/hermes-agent/icon-master.svg", self.site / "assets/icons/icon-master.svg")
        self.assertCaught("site/assets/icons/icon-master.svg: only Semper's own glyphs")

    def test_the_one_color_drawings_that_came_out(self):
        # Simple Icons' X drawing left the app for X's own black and white files (DECISIONS 188).
        self.edit("site/index.html", "<title>", '<svg viewBox="0 0 24 24"><path d="M14.234 10.162 22.977 0h-2.07"/></svg><title>')
        self.assertCaught("index.html draws a logo Semper took out")

    # Site icons are the app's, fetched by the daemon at runtime (DECISIONS 195).
    def test_a_favicon_service_on_the_page(self):
        self.edit("site/index.html", "<title>", '<img src="https://www.google.com/s2/favicons?domain=example.com" alt=""><title>')
        self.assertCaught("index.html asks a favicon service (google.com/s2/favicons)")

    def test_a_site_icon_on_the_page(self):
        self.edit("site/styles.css", ".btn:active {\n", ".btn:active {\n  background: url(/siteicons/example.com);\n")
        self.assertCaught("styles.css loads a site icon")

    def test_without_the_site_icon_rules(self):
        (self.tmp / "testdata/logos/site-icons.json").unlink()
        self.assertCaught("cannot read testdata/logos/site-icons.json")

    def test_without_the_list_of_marks_the_app_may_show(self):
        (self.tmp / "testdata/logos/permitted.json").unlink()
        self.assertCaught("cannot read testdata/logos/permitted.json")

    def test_a_provider_row_without_its_tile(self):
        self.edit("site/index.html", '<span class="monogram logo" data-letters="H" data-name="Hermes Agent" aria-hidden="true"></span>', "")
        self.assertCaught("the row about Hermes Agent needs its monogram tile")

    def test_a_monogram_of_three_letters(self):
        self.edit("site/index.html", 'data-letters="CM" data-two data-name="Claude Managed Agents"', 'data-letters="CMA" data-two data-name="Claude Managed Agents"')
        self.assertCaught("one or two capital letters")

    def test_one_glyph_styled_apart(self):
        self.edit("site/styles.css", '.ti[data-icon="code"] {\n', '.ti[data-icon="code"] {\n  width: 20px;\n')
        self.assertCaught("one tool icon styled apart from the rest")

    def test_one_provider_tile_styled_apart(self):
        self.edit("site/styles.css", ".monogram::before {\n", '.monogram[data-letters="G"] {\n  color: var(--needs);\n}\n\n.monogram::before {\n')
        self.assertCaught("one provider's tile styled apart from the rest")

    # "Works with" is a claim no platform's real agent has earned yet (DECISIONS 303).
    def test_works_with_muse_on_the_page(self):
        self.edit("site/index.html", "Local first and open source.", "Local first and open source. Works with Muse.")
        self.assertCaught("index.html: no real agent there has used Semper yet")

    def test_works_with_grok_bot_in_the_readme(self):
        self.edit("README.md", "## Why\n", "## Why\n\nSemper works with Grok Bot.\n")
        self.assertCaught("README.md (root): no real agent there has used Semper yet")

    def test_grok_bot_said_to_work(self):
        self.edit("site/index.html", "Built, tested against stand-ins only. Never run against a real account", "Works, tested against stand-ins only")
        self.assertCaught("Grok Bot does not work yet")

    # Chrome draws no CSS image from a file on a page opened from disk (DECISIONS 141).
    def test_a_css_background_from_a_file(self):
        self.edit("site/styles.css", ".btn:active {\n", '.btn:active {\n  background-image: url("assets/icons/star.svg");\n')
        self.assertCaught("from a file")

    def test_a_css_mask_from_a_file(self):
        self.edit("site/styles.css", "\n.ti {\n", '\n.ti {\n  mask-image: url("assets/icons/code.svg");\n')
        self.assertCaught("from a file")

    def test_an_icon_out_of_step_with_its_file(self):
        self.edit("site/assets/icons/star.svg", "M12 2.6", "M12 3.6")
        self.assertCaught("out of step")

    def test_an_icon_without_its_name(self):
        self.edit("site/index.html", '<p class="foot-latin">Latin for always.</p>', '<p class="foot-latin"><span class="ti" data-icon="star" data-name="Stars" aria-hidden="true"></span>Latin for always.</p>')
        self.assertCaught("icon for Stars is not followed by its name")

    def test_a_color_outside_the_tokens(self):
        self.edit("site/styles.css", "  --alert: #ff9592;\n", "  --alert: #ff0000;\n")
        self.assertCaught("color #ff0000 is not in web/src/theme/tokens.css")

    def test_an_em_dash(self):
        self.edit("site/index.html", "Gray until something needs you, or breaks.", "Gray until something needs you — or breaks.")
        self.assertCaught("em dash")

    def test_motion_outside_reduced_motion(self):
        self.edit("site/styles.css", ".btn:active {\n", ".btn:active {\n  transition: transform 0.1s;\n")
        self.assertCaught("motion outside")

    def test_a_github_link_without_its_star_count(self):
        self.edit("site/index.html", '<span class="gh-stars" hidden>', '<span class="gh-count" hidden>')
        self.assertCaught("star count")

    def test_a_third_party_request(self):
        self.edit("site/index.html", '<link rel="stylesheet" href="styles.css">', '<link rel="stylesheet" href="https://fonts.example.com/a.css">')
        self.assertCaught("external or scripted resource")

    def test_a_shipped_feature_marked_planned(self):
        self.edit("site/index.html", "The Mac app works.", "The Mac app is Planned.")
        self.assertCaught("'Mac app' has shipped, do not mark it Planned")

    # The address (site/README.md, "Address"): only the site's own address is absolute,
    # and only where nothing is fetched.
    def test_a_canonical_link_to_another_host(self):
        self.edit("site/index.html", '<link rel="canonical" href="https://dalton-hq.github.io/semper/">', '<link rel="canonical" href="https://example.com/">')
        self.assertCaught("not the site's own")

    def test_a_stylesheet_from_the_sites_own_address(self):
        self.edit("site/index.html", '<link rel="stylesheet" href="styles.css">', '<link rel="stylesheet" href="https://dalton-hq.github.io/semper/styles.css">')
        self.assertCaught("external or scripted resource")

    def test_the_share_image_by_a_relative_path(self):
        self.edit("site/index.html", 'content="https://dalton-hq.github.io/semper/assets/og.png"', 'content="assets/og.png"')
        self.assertCaught("og:image")

    def test_the_share_image_on_another_host(self):
        self.edit("site/index.html", 'content="https://dalton-hq.github.io/semper/assets/og.png"', 'content="https://cdn.example.com/og.png"')
        self.assertCaught("not the site's own")

    def test_a_share_image_that_is_not_there(self):
        self.edit("site/index.html", 'content="https://dalton-hq.github.io/semper/assets/og.png"', 'content="https://dalton-hq.github.io/semper/assets/share.png"')
        self.assertCaught("missing file site/assets/share.png")

    def test_robots_without_the_sitemap(self):
        self.edit("site/robots.txt", "Sitemap: https://dalton-hq.github.io/semper/sitemap.xml", "")
        self.assertCaught("robots.txt")

    def test_a_sitemap_without_the_page(self):
        self.edit("site/sitemap.xml", "<loc>https://dalton-hq.github.io/semper/</loc>", "<loc>https://example.com/</loc>")
        self.assertCaught("sitemap.xml")

    def test_a_file_the_page_loads_that_is_not_published(self):
        self.edit(".github/workflows/pages.yml", " site/assets ", " ")
        self.assertCaught("publishes no site/assets")

    OWNERS = "All product names, logos and brands are property of their respective owners. Semper is not affiliated with or endorsed by them."

    def test_the_footer_without_the_owners_line(self):
        self.edit("site/index.html", self.OWNERS + " ", "")
        self.assertCaught('index.html: the footer says "All product names, logos and brands are property of their respective owners.')

    def test_the_readme_without_the_owners_line(self):
        self.edit("README.md", self.OWNERS + " ", "")
        self.assertCaught('README.md (root): say "All product names, logos and brands are property of their respective owners.')

    def test_the_footer_without_the_names(self):
        self.edit("site/index.html", " That includes Anthropic, OpenAI, Meta, Nous Research, Rakazo, xAI, SpaceXAI, SpaceXSI, Cursor and Anysphere.", "")
        self.assertCaught("the footer names Anthropic, OpenAI, Meta, Nous Research, xAI, SpaceXSI, Cursor, Anysphere")

    def test_the_footer_without_anysphere(self):
        self.edit("site/index.html", "SpaceXSI, Cursor and Anysphere.", "SpaceXSI and Cursor.")
        self.assertCaught("the footer names Anthropic, OpenAI")

    def test_a_trademark_sign_next_to_a_name(self):
        self.edit("site/index.html", "Local first and open source.", "Local first and open source, for Grok Bot\u2122.")
        self.assertCaught("index.html: no \u2122 or \u00ae next to a name")


if __name__ == "__main__":
    unittest.main()
