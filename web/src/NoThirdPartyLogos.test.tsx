// Only listed provider and link marks may ship as images (DECISIONS 188, 401).
// A logo shows only through the permitted-logo switch
// (lib/connections.ts, components/ToolIcon.tsx). internal/web checks the
// built bundle against the same list.
//
// A site's own icon on a link (DECISIONS 195) is the one image that arrives at
// runtime: the daemon fetches it from the site and serves it at /siteicons/,
// shown only as an <img> in its .site-mark. None is in the sources, and
// nothing names a favicon service (testdata/logos/site-icons.json).
import { describe, expect, it } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import permitted from "../../testdata/logos/permitted.json";
import removed from "../../testdata/logos/removed.json";
import siteIcons from "../../testdata/logos/site-icons.json";
import { create } from "@bufbuild/protobuf";
import { GetSiteIconsResponseSchema } from "./gen/semper/v1/semper_pb";
import type { SemperData } from "./lib/data";
import { App } from "./App";
import { demoData } from "./demo/snapshot";
import { today } from "./test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

// Every source file the app is built from, by its path from here, and the page.
const sources = import.meta.glob<string>(["./**/*.{ts,tsx,css}", "!./**/*.test.{ts,tsx}", "!./gen/**"], {
  query: "?raw",
  import: "default",
  eager: true,
});
const page = import.meta.glob<string>("../index.html", { query: "?raw", import: "default", eager: true });
const images = Object.keys(import.meta.glob("./**/*.{svg,png,jpg,jpeg,gif,webp,ico}", { query: "?url" }));
const imageText = import.meta.glob<string>("./**/*.svg", { query: "?raw", import: "default", eager: true });

// A PNG's bytes, as a data address.
const imageData = import.meta.glob<string>("./**/*.png", { query: "?inline", import: "default", eager: true });

/** A file's bytes: an SVG's text, or a PNG decoded from its data address. */
function bytesOf(here: string): Uint8Array | undefined {
  const text = imageText[here];
  if (text !== undefined) return new TextEncoder().encode(text);
  const data = imageData[here];
  if (data === undefined) return undefined;
  return Uint8Array.from(atob(data.slice(data.indexOf(",") + 1)), (c) => c.charCodeAt(0));
}

const LINKS = ["github", "gmail", "googledocs", "googledrive", "linear", "linkedin", "notion", "slack", "x"];

/** A permitted file's path from here ("./assets/marks/..."), and its last name. */
const fromHere = (file: string) => file.replace(/^web\/src\//, "./");
const lastName = (file: string) => file.slice(file.lastIndexOf("/") + 1);
const PERMITTED = permitted.marks.map((m) => ({ ...m, here: fromHere(m.file), name: lastName(m.file) }));
/** Grok Bot's tile is its mark once SpaceXSI's kit file is listed (DECISIONS 188); until then, its letters. */
const GROK_ON = PERMITTED.some((m) => m.shows === "provider:grokbot");
const claudePlatforms = ["duet", "claude", "claudecode", "claudedesktop", "cowork", "chat", "chrome"];
const ownIcon = (platform: string) => claudePlatforms.includes(platform) || platform === "semper" || platform === "dots" || platform === "hermesagent" || (GROK_ON && platform === "grokbot");
/** What a platform shows: a logo, Semper's terminal for the person's own scripts, or its letters. */
const kindOf = (platform: string) => (ownIcon(platform) ? "logo" : platform === "own" ? "glyph" : "monogram");

describe("the app's sources", () => {
  it("hold no image file of another's but the permitted ones", () => {
    expect([...images].sort()).toEqual(PERMITTED.map((m) => m.here).sort());
  });

  it("hold each permitted file as recorded, byte for byte", async () => {
    expect(PERMITTED.filter((m) => m.shows !== "provider:grokbot").length).toBe(16);
    for (const m of PERMITTED) {
      const bytes = bytesOf(m.here);
      expect(bytes, m.file).toBeTruthy();
      const digest = await crypto.subtle.digest("SHA-256", new Uint8Array(bytes!));
      const hex = [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, "0")).join("");
      expect(hex, m.file).toBe(m.sha256);
      // Where it comes from, what its owner's rules say and the day they were read are on record.
      expect(m.source, m.file).toMatch(/^https:\/\//);
      expect(m.rule.length, m.file).toBeGreaterThan(10);
      expect(m.read, m.file).toMatch(/^\d{4}-\d{2}-\d{2}$/);
    }
  });

  it("permit the marks of nine services on links, and four makers on provider tiles", () => {
    const providers = ["provider:claude", "provider:dots", "provider:hermesagent", ...(GROK_ON ? ["provider:grokbot"] : [])];
    expect([...new Set(PERMITTED.map((m) => m.shows))].sort()).toEqual([...LINKS.map((t) => `link:${t}`), ...providers].sort());
    expect(PERMITTED.filter((m) => m.shows === "provider:claude").map((m) => m.here)).toEqual(["./assets/marks/gilbarbara/claude-icon.svg"]);
    expect(PERMITTED.filter((m) => m.shows === "provider:dots").map((m) => m.here).sort()).toEqual([
      "./assets/marks/svgl/openai-dark.svg", "./assets/marks/svgl/openai-light.svg",
    ]);
    // A Grok mark only as Grok Bot's tile, only SpaceXSI's own file from its kit, under assets/marks/grok (DECISIONS 188).
    for (const m of PERMITTED.filter((x) => /grok|x\.ai|spacex/i.test(`${x.owner} ${x.file} ${x.shows}`))) {
      expect(m.shows, m.file).toBe("provider:grokbot");
      expect(m.from, m.file).toBe("owner");
      expect(m.file, m.file).toMatch(/^web\/src\/assets\/marks\/grok\//);
      expect(m.source, m.file).toMatch(/^https:\/\/([a-z0-9-]+\.)*x\.ai\//);
    }
  });

  it("name each mark's basis: its owner's guideline, or common use without approval", () => {
    for (const m of PERMITTED) {
      const guideline = m.owner === "GitHub" || m.owner === "Linear" || m.owner === "SpaceXSI";
      expect(m.basis, m.file).toMatch(guideline ? /^owner's guideline https:\/\/\S+$/ : /^common use, not approved by its owner$/);
      // Every mark is a file shown as it is, in its own colors (DECISIONS 188, 401): its owner's, or a free set's.
      if (m.shows === "provider:dots") expect(m.source).toMatch(/^https:\/\/svgl\.app\/library\/openai(_dark)?\.svg .*MIT/);
      else expect(["owner", "gilbarbara/logos", "Wikimedia Commons"], m.file).toContain(m.from);
      expect(m.draw, m.file).toBe("as-is");
      if (m.from !== "owner" && m.from !== "svgl") expect(m.source, m.file).toMatch(/CC0|public domain/);
    }
  });

  it("name no favicon service, and hold no site icon: those come from the daemon at runtime", () => {
    const texts = { ...sources, ...page };
    for (const [path, text] of Object.entries(texts)) {
      for (const n of siteIcons.never) expect(text.includes(n), `${path} asks ${n}`).toBe(false);
    }
    expect(images.filter((i) => i.includes("siteicons"))).toEqual([]);
  });

  it("draw none of the logos Semper took out, and name none of their files", () => {
    const texts = { ...sources, ...page };
    expect(Object.keys(texts).length).toBeGreaterThan(50);
    for (const [path, text] of Object.entries(texts)) {
      for (const d of removed.paths) expect(text.includes(d), `${path} draws ${d}`).toBe(false);
      for (const f of removed.files) expect(text.includes(`/${f}`), `${path} loads ${f}`).toBe(false);
      expect(text.includes("assets/connections"), path).toBe(false);
    }
  });
});

/** Where a permitted mark may sit: its tool's link mark, or its platform's tile. Nowhere else. */
function permittedHere(img: Element): boolean {
  // As the tests import it ("/src/assets/marks/.../name.svg?no-inline").
  const src = (img.getAttribute("src") ?? "").replace(/\?.*$/, "");
  // By its whole path: three of Google's files share the name 192px.svg.
  const mark = PERMITTED.find((m) => src === m.file.replace(/^web/, ""));
  if (!mark) return false;
  const [where, id] = mark.shows.split(":");
  if (where === "link") return img.closest(`.tool-mark[data-tool="${id}"][data-mark="logo"]`) !== null;
  if (id === "claude") return claudePlatforms.includes(img.closest('.logo[data-mark="logo"]')?.getAttribute("data-platform") ?? "");
  return img.closest(`.logo[data-platform="${id}"][data-mark="logo"]`) !== null;
}

/** A site's icon from the daemon, in its place over a glyph (DECISIONS 195). */
function siteIconHere(img: Element): boolean {
  const src = img.getAttribute("src") ?? "";
  return img.classList.contains("site-icon") && src.startsWith(siteIcons.route) && img.parentElement?.matches(".site-mark") === true && img.parentElement.querySelector(":scope > svg.tool-icon") !== null;
}

/** Semper's own mark, only as the logo of a bot made in Semper (DECISIONS 404). */
function semperHere(img: Element): boolean {
  return /assets\/brand\/semper-bot\.svg/.test(img.getAttribute("src") ?? "") && img.closest('.logo[data-platform="semper"][data-mark="logo"]') !== null;
}

/** Every image and mask on the screen that is not Semper's own wordmark or mark, a permitted mark or a site's icon in its place. */
function thirdPartyImages(root: HTMLElement): string[] {
  const found: string[] = [];
  for (const img of root.querySelectorAll("img")) {
    const src = img.getAttribute("src") ?? "";
    if (!/semper-wordmark(-white)?\.svg(\?no-inline)?$/.test(src) && !semperHere(img) && !permittedHere(img) && !siteIconHere(img)) found.push(`img ${src}`);
  }
  for (const el of root.querySelectorAll<HTMLElement>("[style]")) {
    const style = el.getAttribute("style") ?? "";
    if (/mask|url\(/i.test(style)) found.push(`style ${style}`);
  }
  for (const el of root.querySelectorAll("image, use[href], object, embed")) found.push(el.outerHTML.slice(0, 80));
  return found;
}

/**
 * Every service drawing on the screen that is not Semper's glyph for a kind,
 * and every mark that is not an image: a link's mark is its file in its own
 * colors, never paths drawn in the text color (DECISIONS 188).
 */
function strayDrawings(root: HTMLElement): string[] {
  const found: string[] = [];
  for (const svg of root.querySelectorAll("svg[data-tool], svg[data-mark]")) {
    const tool = svg.getAttribute("data-tool") ?? "";
    // A glyph by kind, and only for a service with no mark.
    if (svg.getAttribute("data-mark") === "logo" || !svg.getAttribute("data-kind") || LINKS.includes(tool)) found.push(`drawing ${tool}`);
  }
  for (const mark of root.querySelectorAll(".tool-mark")) {
    const tool = mark.getAttribute("data-tool") ?? "";
    if (!LINKS.includes(tool)) found.push(`mark ${tool}`);
    if (mark.tagName !== "SPAN" || mark.querySelectorAll("img").length === 0 || mark.querySelector("svg, path")) found.push(`mark ${tool} is not its file`);
  }
  return found;
}

// The demo with every provider: Grok Bot, Hermes, Claude and the connector's platforms.
// `icons`: as a Semper that fetches site icons, not the demo, which asks no site.
function renderAt(path: string, icons = false) {
  const history = createMemoryHistory({ initialEntries: [path] });
  const data: SemperData = demoData(now, { everyAsk: true });
  if (icons) data.getSiteIcons = async () => create(GetSiteIconsResponseSchema, { siteIcons: { enabled: true, whyNot: "" } });
  return render(<App data={data} since={since} now={now} history={history} demo />);
}

describe("the app on screen", () => {
  it("shows no logo but the permitted ones in the Inbox, the sidebar and its footer", async () => {
    const { container } = renderAt("/");
    await screen.findByRole("list", { name: "Agents" });
    expect(thirdPartyImages(container)).toEqual([]);
    expect(strayDrawings(container)).toEqual([]);
    const marks = container.querySelectorAll(".logo");
    expect(marks.length).toBeGreaterThan(0);
    const platforms = new Set<string>();
    for (const m of marks) {
      const platform = m.getAttribute("data-platform") ?? "";
      platforms.add(platform);
      expect(m.getAttribute("data-mark"), platform).toBe(kindOf(platform));
    }
    expect([...platforms]).toEqual(expect.arrayContaining(["grokbot", "claude"]));
  });

  it.each(["hermes:demo-social", "claude:demo-inbox", "hermes:demo-research", "claude:demo-builder"])(
    "shows none but those in %s's thread and its Details, outputs and links included",
    async (botKey) => {
      const { container } = renderAt(`/agent/${encodeURIComponent(botKey)}`);
      fireEvent.click(await screen.findByRole("button", { name: "Details" }));
      expect(thirdPartyImages(container)).toEqual([]);
      // A link's mark is a permitted one, as its file has it. Any other service is Semper's glyph for its kind.
      expect(strayDrawings(container)).toEqual([]);
    },
  );

  it("shows a site's icon only from the daemon, in its place over a glyph, when site icons are on", async () => {
    let shown = 0;
    for (const botKey of ["hermes:demo-social", "claude:demo-inbox", "hermes:demo-research", "claude:demo-builder"]) {
      const { container, unmount } = renderAt(`/agent/${encodeURIComponent(botKey)}`, true);
      fireEvent.click(await screen.findByRole("button", { name: "Details" }));
      await screen.findByText("Recent runs");
      await new Promise((r) => setTimeout(r, 30));
      expect(thirdPartyImages(container)).toEqual([]);
      expect(strayDrawings(container)).toEqual([]);
      for (const img of container.querySelectorAll("img.site-icon")) {
        shown += 1;
        expect(siteIconHere(img), img.outerHTML).toBe(true);
        // A curated mark never sits beside one: the logo wins.
        expect(img.closest(".tool-mark")).toBeNull();
      }
      unmount();
    }
    expect(shown).toBeGreaterThan(0);
  });

  it("marks the links in a thread with their services' logos, all in the glyph's box", async () => {
    const shown = new Set<string>();
    for (const botKey of ["hermes:demo-social", "claude:demo-inbox", "hermes:demo-research", "claude:demo-builder", "claude-duet:standup"]) {
      const { container, unmount } = renderAt(`/agent/${encodeURIComponent(botKey)}`);
      fireEvent.click(await screen.findByRole("button", { name: "Details" }));
      await screen.findByText("Recent runs");
      for (const m of container.querySelectorAll(".tool-mark")) {
        shown.add(m.getAttribute("data-tool") ?? "");
        // The file in its own colors, in the glyph's class, so its 14 px box.
        expect(m.classList.contains("tool-icon")).toBe(true);
        expect(m.querySelectorAll("img").length).toBeGreaterThan(0);
        expect(m.getAttribute("data-mark")).toBe("logo");
      }
      unmount();
    }
    // The demo's threads link to a Google Doc and to Slack.
    expect([...shown].sort()).toEqual(["googledocs", "slack"]);
  });

  it("shows none but those in Settings, Connections, or on the Updates page", async () => {
    const settings = renderAt("/settings");
    await screen.findAllByText("Grok Bot");
    expect(thirdPartyImages(settings.container)).toEqual([]);
    const tiles = [...settings.container.querySelectorAll(".logo[data-variant='tile']")];
    expect(tiles.length).toBeGreaterThan(4);
    for (const t of tiles) {
      const platform = t.getAttribute("data-platform");
      expect(t.getAttribute("data-mark"), platform ?? "").toBe(kindOf(platform ?? ""));
    }
    expect(tiles.some((t) => t.getAttribute("data-platform") === "hermesagent")).toBe(true);
    settings.unmount();
    const updates = renderAt("/updates");
    await screen.findByRole("list", { name: "Agents" });
    expect(thirdPartyImages(updates.container)).toEqual([]);
  });
});
