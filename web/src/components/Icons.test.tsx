// Every glyph is drawn with one pen (DESIGN 8.3, DECISIONS 176): 1.5 px
// strokes, the needs-you ring's weight, with round caps and joins, and 2 px
// corners, on a 16 px grid.
import { render } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import * as Icons from "./Icons";
import { KIND_GLYPHS, KindIcon, kindIconHtml } from "./ToolIcon";
import type { ToolKind } from "../lib/tools";

const glyphs = Object.entries(Icons).filter(([name]) => name.endsWith("Glyph")) as [string, (p: { filled: boolean }) => ReactElement][];

describe("glyphs", () => {
  it("are all here", () => {
    expect(glyphs.length).toBeGreaterThanOrEqual(12);
  });

  for (const [name, Glyph] of glyphs) {
    it(`${name}: 16 px grid, 1.5 px round strokes, 2 px corners`, () => {
      const svg = render(<Glyph filled={false} />).container.querySelector("svg")!;
      expect(svg.getAttribute("viewBox")).toBe("0 0 16 16");
      const drawn = [...svg.querySelectorAll("path, rect, circle")];
      expect(drawn.length).toBeGreaterThan(0);
      for (const el of drawn) {
        expect(el.getAttribute("stroke-width"), `${name} ${el.tagName}`).toBe("1.5");
        expect(el.getAttribute("stroke-linecap")).toBe("round");
        expect(el.getAttribute("stroke-linejoin")).toBe("round");
        if (el.tagName === "rect") expect(el.getAttribute("rx"), name).toBe("2");
      }
    });
  }
});

// The glyphs by kind for services and links (DECISIONS 173) are drawn with
// the same pen, in React and in the markup built for an agent's text.
describe("glyphs by kind", () => {
  const kinds = Object.keys(KIND_GLYPHS) as ToolKind[];

  it("are all here", () => {
    expect(kinds.sort()).toEqual(["chat", "code", "document", "issue", "link", "mail", "page"]);
  });

  for (const kind of kinds) {
    it(`${kind}: 16 px grid, 1.5 px round strokes, 2 px corners`, () => {
      const holder = document.createElement("div");
      holder.innerHTML = kindIconHtml(kind);
      for (const svg of [render(<KindIcon kind={kind} />).container.querySelector("svg")!, holder.querySelector("svg")!]) {
        expect(svg.getAttribute("viewBox")).toBe("0 0 16 16");
        const drawn = [...svg.querySelectorAll("path")];
        expect(drawn.length).toBe(KIND_GLYPHS[kind].length);
        for (const el of drawn) {
          expect(el.getAttribute("stroke-width"), kind).toBe("1.5");
          expect(el.getAttribute("stroke-linecap")).toBe("round");
          expect(el.getAttribute("stroke-linejoin")).toBe("round");
          // A rounded box is drawn as a path here: its corner arcs are 2 px, never the old 2.5.
          expect(el.getAttribute("d"), kind).not.toMatch(/a2\.5 2\.5 /);
        }
      }
    });
  }
});
