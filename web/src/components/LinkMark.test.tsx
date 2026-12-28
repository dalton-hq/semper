import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, waitFor } from "@testing-library/react";
import { demoData } from "../demo/snapshot";
import { GetSiteIconsResponseSchema } from "../gen/semper/v1/semper_pb";
import { SemperProvider, newQueryClient, type SemperData } from "../lib/data";
import { linkMarkFor } from "../lib/linkMarks";
import { showLoadedSiteIcon, watchSiteIcons } from "../lib/siteIcons";
import { today } from "../test/build";
import { LINK_GLYPHS, Glyph, glyphHtml, linkMarkHtml } from "./LinkGlyphs";
import { LinkMark } from "./LinkMark";

const now = today(9, 4);

/** A source whose daemon fetches site icons, or not. */
function source(enabled: boolean, whyNot = ""): SemperData {
  return { ...demoData(now), getSiteIcons: async () => create(GetSiteIconsResponseSchema, { siteIcons: { enabled, whyNot } }) };
}

function renderMark(href: string, data: SemperData) {
  return render(
    <SemperProvider data={data} since={now} queryClient={newQueryClient()}>
      <a href={href}>
        <LinkMark href={href} />
        words
      </a>
    </SemperProvider>,
  );
}

describe("LinkMark", () => {
  it("shows a site's icon from the daemon over the glyph, and the icon once it loads", async () => {
    const { container } = renderMark("https://talks.example.com/talks", source(true));
    const img = await waitFor(() => {
      const i = container.querySelector<HTMLImageElement>("img.site-icon");
      if (!i) throw new Error("no icon yet");
      return i;
    });
    expect(img.getAttribute("src")).toBe("/siteicons/talks.example.com");
    expect(img.getAttribute("alt")).toBe("");
    const holder = img.closest(".site-mark")!;
    // The glyph is there until the icon loads: a link never sits without a mark.
    expect(holder.querySelector("svg.tool-icon[data-kind='link']")).toBeTruthy();
    expect(holder.hasAttribute("data-loaded")).toBe(false);
    fireEvent.load(img);
    expect(holder.hasAttribute("data-loaded")).toBe(true);
  });

  it("keeps the glyph when the icon never loads", async () => {
    const { container } = renderMark("mailto:dana@talks.example.com", source(true));
    const img = await waitFor(() => {
      const i = container.querySelector("img.site-icon");
      if (!i) throw new Error("no icon yet");
      return i;
    });
    fireEvent.error(img);
    expect(img.closest(".site-mark")!.hasAttribute("data-loaded")).toBe(false);
    expect(container.querySelector("svg[data-kind='mail']")).toBeTruthy();
  });

  it("asks for no icon while the switch is off, in the demo, or before the daemon says", async () => {
    for (const data of [source(false), source(true, "The demo shows no site icons.")]) {
      const { container, unmount } = renderMark("https://talks.example.com", data);
      expect(container.querySelector("svg[data-kind='link']")).toBeTruthy();
      await new Promise((r) => setTimeout(r, 20));
      expect(container.querySelector("img")).toBeNull();
      unmount();
    }
  });

  it("shows a curated logo whatever the switch says", async () => {
    const { container } = renderMark("https://docs.google.com/document/d/1", source(true));
    await new Promise((r) => setTimeout(r, 20));
    expect(container.querySelector(".tool-mark[data-tool='googledocs'][data-mark='logo']")).toBeTruthy();
    expect(container.querySelector("img.site-icon")).toBeNull();
  });

  it("draws a phone and a place with their own glyphs", () => {
    for (const [href, kind] of [
      ["tel:+14155550132", "phone"],
      ["maps://?q=1%20Infinite%20Loop", "place"],
    ] as const) {
      const { container, unmount } = renderMark(href, source(true));
      expect(container.querySelector(`svg.tool-icon[data-kind='${kind}']`), kind).toBeTruthy();
      unmount();
    }
  });
});

describe("the mark as HTML", () => {
  it("is the same mark React draws", () => {
    const holder = document.createElement("div");
    holder.innerHTML = linkMarkHtml(linkMarkFor("https://talks.example.com", true));
    expect(holder.querySelector(".site-mark[data-site='talks.example.com'] > svg.tool-icon[data-kind='link'] + img.site-icon")).toBeTruthy();
    holder.innerHTML = linkMarkHtml(linkMarkFor("https://talks.example.com", false));
    expect(holder.querySelector("img")).toBeNull();
    expect(holder.querySelector("svg[data-kind='link']")).toBeTruthy();
  });

  it("escapes the host", () => {
    expect(linkMarkHtml({ glyph: "link", site: 'a"b<c' })).not.toMatch(/a"b<c/);
  });

  it("shows an icon once it loads, through one listener on the document", () => {
    const stop = watchSiteIcons(document);
    const holder = document.createElement("div");
    holder.innerHTML = linkMarkHtml(linkMarkFor("https://talks.example.com", true));
    document.body.append(holder);
    const img = holder.querySelector("img")!;
    img.dispatchEvent(new Event("load"));
    expect(holder.querySelector(".site-mark")!.hasAttribute("data-loaded")).toBe(true);
    // Any other image is left alone.
    const wrap = document.createElement("span");
    const other = document.createElement("img");
    wrap.append(other);
    document.body.append(wrap);
    other.dispatchEvent(new Event("load"));
    expect(wrap.hasAttribute("data-loaded")).toBe(false);
    showLoadedSiteIcon(new Event("load"));
    stop();
    holder.remove();
    wrap.remove();
  });
});

describe("phone and place glyphs", () => {
  for (const kind of Object.keys(LINK_GLYPHS) as ("phone" | "place")[]) {
    it(`${kind}: 16 px grid, 1.5 px round strokes in the text color, as the kinds' glyphs`, () => {
      const holder = document.createElement("div");
      holder.innerHTML = glyphHtml(kind);
      for (const svg of [render(<Glyph kind={kind} />).container.querySelector("svg")!, holder.querySelector("svg")!]) {
        expect(svg.getAttribute("viewBox")).toBe("0 0 16 16");
        expect(svg.classList.contains("tool-icon")).toBe(true);
        const drawn = [...svg.querySelectorAll("path")];
        expect(drawn.length).toBe(LINK_GLYPHS[kind].length);
        for (const el of drawn) {
          expect(el.getAttribute("stroke")).toBe("currentColor");
          expect(el.getAttribute("stroke-width")).toBe("1.5");
          expect(el.getAttribute("stroke-linecap")).toBe("round");
          expect(el.getAttribute("stroke-linejoin")).toBe("round");
        }
      }
    });
  }
});
