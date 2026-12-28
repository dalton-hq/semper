import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { TOOL_KINDS, TOOL_NAMES, type ToolId, type ToolKind } from "../lib/tools";
import permitted from "../../../testdata/logos/permitted.json";
import { KIND_GLYPHS, KindIcon, PERMITTED_TOOL_MARKS, ToolChip, ToolIcon, kindIconHtml, toolIconHtml } from "./ToolIcon";

/** An image's file, as the tests import it ("/src/assets/marks/...?no-inline"). */
const srcOf = (img: Element) => (img.getAttribute("src") ?? "").replace(/\?.*$/, "");

const TOOLS = Object.keys(TOOL_NAMES) as ToolId[];

describe("ToolIcon", () => {
  it("draws a service as the glyph of its kind, in the text color, hidden next to its name", () => {
    const { container } = render(<ToolIcon tool="gitlab" />);
    const svg = container.querySelector("svg")!;
    expect(svg.getAttribute("aria-hidden")).toBe("true");
    expect(svg.getAttribute("data-kind")).toBe("code");
    expect(svg.getAttribute("data-tool")).toBe("gitlab");
    for (const path of svg.querySelectorAll("path")) expect(path.getAttribute("stroke")).toBe("currentColor");
  });

  it("takes a label when no name is written next to it", () => {
    render(<ToolIcon tool="linear" label="Linear" />);
    expect(screen.getByRole("img", { name: "Linear" })).toBeTruthy();
  });

  it("marks nine services with their logo, and every other service of a kind with the same glyph (DECISIONS 173, 187)", () => {
    expect(Object.keys(PERMITTED_TOOL_MARKS).sort()).toEqual(["github", "gmail", "googledocs", "googledrive", "linear", "linkedin", "notion", "slack", "x"]);
    // The list on disk says the same: one tool per link mark.
    const listed = permitted.marks.filter((m) => m.shows.startsWith("link:")).map((m) => m.shows.slice(5));
    expect([...new Set(listed)].sort()).toEqual(Object.keys(PERMITTED_TOOL_MARKS).sort());
    const drawn = (tool: ToolId) => {
      const { container, unmount } = render(<ToolIcon tool={tool} />);
      const d = Array.from(container.querySelectorAll("path")).map((p) => p.getAttribute("d"));
      const imgs = container.querySelectorAll("img").length;
      unmount();
      return { d: d.join(" "), imgs };
    };
    for (const tool of TOOLS) {
      if (tool in PERMITTED_TOOL_MARKS) continue;
      const kind = TOOL_KINDS[tool];
      expect(drawn(tool), tool).toEqual({ d: KIND_GLYPHS[kind].join(" "), imgs: 0 });
      expect(toolIconHtml(tool)).toBe(kindIconHtml(kind, tool));
    }
  });

  it("shows GitHub's, Linear's and X's two files, unchanged, one for each theme, in the glyph's small box", () => {
    for (const [tool, light, dark] of [
      ["github", "github/GitHub_Invertocat_Black.svg", "github/GitHub_Invertocat_White.svg"],
      ["linear", "linear/logo-dark.svg", "linear/logo-light.svg"],
      ["x", "wikimedia/X_logo_2023.svg", "wikimedia/X_logo_2023_(white).svg"],
    ] as const) {
      const { container, unmount } = render(<ToolIcon tool={tool} />);
      const mark = container.querySelector(".tool-mark")!;
      expect(mark.classList.contains("tool-icon"), tool).toBe(true); // the same 14 px box as a glyph: smaller than Semper's own marks
      expect(mark.getAttribute("data-tool")).toBe(tool);
      expect(mark.getAttribute("data-mark")).toBe("logo");
      expect(mark.getAttribute("aria-hidden")).toBe("true");
      const imgs = [...mark.querySelectorAll("img")];
      expect(imgs.map((i) => i.className)).toEqual(["on-light", "on-dark"]);
      // Its owner's file as it is: an image, never a redrawn path, a mask or a recolor.
      expect(srcOf(imgs[0]!), tool).toBe(`/src/assets/marks/${light}`);
      expect(srcOf(imgs[1]!), tool).toBe(`/src/assets/marks/${dark}`);
      for (const i of imgs) expect(i.getAttribute("alt")).toBe("");
      expect(container.querySelector("svg, path")).toBeNull();
      expect(container.innerHTML).not.toMatch(/mask|filter|currentColor/i);
      // The same mark in text built outside React (an agent's message).
      const holder = document.createElement("div");
      holder.innerHTML = toolIconHtml(tool);
      const html = holder.querySelector(`.tool-mark[data-tool="${tool}"][data-mark="logo"]`)!;
      expect([...html.querySelectorAll("img")].map((i) => i.getAttribute("src"))).toEqual(imgs.map((i) => i.getAttribute("src")));
      expect([...html.querySelectorAll("img")].map((i) => i.className)).toEqual(["on-light", "on-dark"]);
      unmount();
    }
  });

  it("shows Gmail, Google Docs, Google Drive, LinkedIn, Notion and Slack in full color: one file, as it is, on both themes (DECISIONS 188)", () => {
    for (const [tool, file] of [
      ["gmail", "google/gmail_2020q4/192px.svg"],
      ["googledocs", "google/docs_2020q4/192px.svg"],
      ["googledrive", "google/drive_2020q4/192px.svg"],
      ["linkedin", "linkedin/LI-In-Bug.png"],
      ["notion", "gilbarbara/notion-icon.svg"],
      ["slack", "gilbarbara/slack-icon.svg"],
    ] as const) {
      const { container, unmount } = render(<ToolIcon tool={tool} />);
      const mark = container.querySelector(".tool-mark")!;
      expect(mark.classList.contains("tool-icon"), tool).toBe(true);
      expect(mark.getAttribute("data-tool")).toBe(tool);
      expect(mark.getAttribute("data-mark")).toBe("logo");
      expect(mark.getAttribute("aria-hidden")).toBe("true");
      const imgs = [...mark.querySelectorAll("img")];
      expect(imgs.length, tool).toBe(1);
      // No theme class: the same file shows on light and dark.
      expect(imgs[0]!.className, tool).toBe("");
      expect(srcOf(imgs[0]!), tool).toBe(`/src/assets/marks/${file}`);
      expect(imgs[0]!.getAttribute("alt")).toBe("");
      // Its own colors, in the file: nothing drawn, masked or recolored here.
      expect(container.querySelector("svg, path")).toBeNull();
      expect(container.innerHTML).not.toMatch(/mask|filter|currentColor|style=/i);
      const holder = document.createElement("div");
      holder.innerHTML = toolIconHtml(tool);
      const html = [...holder.querySelectorAll(`.tool-mark[data-tool="${tool}"][data-mark="logo"] img`)];
      expect(html.map((i) => [i.getAttribute("src"), i.className])).toEqual([[imgs[0]!.getAttribute("src"), ""]]);
      unmount();
    }
  });

  it("shows only the files the list on disk names for each service, and draws no mark of its own", () => {
    for (const tool of Object.keys(PERMITTED_TOOL_MARKS) as ToolId[]) {
      const { container, unmount } = render(<ToolIcon tool={tool} />);
      const shown = [...container.querySelectorAll("img")].map(srcOf).sort();
      const listed = permitted.marks.filter((m) => m.shows === `link:${tool}`).map((m) => m.file.replace(/^web/, "")).sort();
      expect(shown, tool).toEqual(listed);
      for (const m of permitted.marks.filter((x) => x.shows === `link:${tool}`)) expect(m.draw, m.file).toBe("as-is");
      unmount();
    }
  });

  it("names each mark's basis: its owner's guideline for GitHub and Linear, common use without approval for the others", () => {
    for (const [tool, mark] of Object.entries(PERMITTED_TOOL_MARKS)) {
      const guideline = tool === "github" || tool === "linear";
      expect(mark.basis, tool).toMatch(guideline ? /^owner's guideline https:\/\/\S+, read 2026-11-17/ : /^common use, not approved by its owner \(DECISIONS 187\)$/);
      // The list on disk names the same basis for the same tool.
      for (const m of permitted.marks.filter((x) => x.shows === `link:${tool}`)) expect(mark.basis.startsWith(m.basis), m.file).toBe(true);
    }
    expect(PERMITTED_TOOL_MARKS.github!.basis).toContain("brand.github.com/foundations/logo");
    expect(PERMITTED_TOOL_MARKS.linear!.basis).toContain("linear.app/brand");
  });

  it("sorts every service into one of seven kinds", () => {
    const kinds: ToolKind[] = ["mail", "issue", "document", "code", "chat", "page", "link"];
    expect(Object.keys(KIND_GLYPHS).sort()).toEqual([...kinds].sort());
    for (const tool of TOOLS) expect(kinds).toContain(TOOL_KINDS[tool]);
    expect(TOOL_KINDS).toMatchObject({
      gmail: "mail",
      linear: "issue",
      jira: "issue",
      github: "code",
      gitlab: "code",
      slack: "chat",
      discord: "chat",
      telegram: "chat",
      googledocs: "document",
      googlesheets: "document",
      notion: "document",
      x: "page",
      linkedin: "page",
      youtube: "page",
      stripe: "link",
    });
  });

  it("draws a kind on its own for a site Semper has no name for", () => {
    const { container } = render(<KindIcon kind="link" />);
    expect(container.querySelector("svg")?.getAttribute("data-kind")).toBe("link");
    expect(kindIconHtml("mail")).toContain('data-kind="mail"');
  });

  it("would draw another service's mark only with a basis on record", () => {
    const own = { onLight: "/discord-on-light.svg", onDark: "/discord-on-dark.svg" };
    try {
      PERMITTED_TOOL_MARKS.discord = { ...own, basis: "" };
      expect(render(<ToolIcon tool="discord" />).container.querySelector("svg")?.getAttribute("data-kind")).toBe("chat");
      PERMITTED_TOOL_MARKS.discord = { ...own, basis: "owner's guideline https://example.com/brand, read 2027-01-01 (DECISIONS 200)" };
      const mark = render(<ToolIcon tool="discord" />).container.querySelector(".tool-mark")!;
      expect(mark.getAttribute("data-mark")).toBe("logo");
      expect(mark.querySelector("img.on-light")?.getAttribute("src")).toBe(own.onLight);
      expect(toolIconHtml("discord")).toContain(`src="${own.onDark}"`);
      // One file for both themes: one image, no theme class.
      PERMITTED_TOOL_MARKS.discord = { file: "/discord.svg", basis: "owner's guideline https://example.com/brand, read 2027-01-01 (DECISIONS 200)" };
      const one = render(<ToolIcon tool="discord" />).container.querySelectorAll(".tool-mark img");
      expect([...one].map((i) => [i.getAttribute("src"), i.className])).toEqual([["/discord.svg", ""]]);
    } finally {
      delete PERMITTED_TOOL_MARKS.discord;
    }
  });

  it("names every tool in its chip, beside its glyph", () => {
    for (const tool of TOOLS) {
      const { container, unmount } = render(<ToolChip tool={tool} />);
      expect(container.textContent).toBe(TOOL_NAMES[tool]);
      expect(container.querySelector(".tool-icon")).toBeTruthy();
      unmount();
    }
  });
});
