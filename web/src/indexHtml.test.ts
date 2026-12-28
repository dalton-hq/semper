import { describe, expect, it } from "vitest";
import html from "../index.html?raw";

// Every file in the brand folder, by its path from this file.
const brand = new Set(Object.keys(import.meta.glob("../../assets/brand/*", { query: "?url" })));

function icons(): { rel: string; type: string; sizes: string; href: string }[] {
  const doc = new DOMParser().parseFromString(html, "text/html");
  return [...doc.querySelectorAll<HTMLLinkElement>('link[rel~="icon"], link[rel="apple-touch-icon"]')].map((l) => ({
    rel: l.getAttribute("rel") ?? "",
    type: l.getAttribute("type") ?? "",
    sizes: l.getAttribute("sizes") ?? "",
    href: l.getAttribute("href") ?? "",
  }));
}

// The page the daemon serves (DECISIONS 115): Vite turns these into hashed
// files under /assets, so each must point at a file in assets/brand.
describe("index.html icons", () => {
  it("links the SVG favicon, a 32 px PNG for browsers without SVG favicons, and the touch icon", () => {
    const list = icons();
    expect(list.find((l) => l.rel === "icon" && l.type === "image/svg+xml")?.href).toBe("../assets/brand/favicon.svg");
    expect(list.find((l) => l.rel === "icon" && l.type === "image/png")).toMatchObject({ href: "../assets/brand/favicon-32.png", sizes: "32x32" });
    expect(list.find((l) => l.rel === "apple-touch-icon")?.href).toBe("../assets/brand/apple-touch-icon.png");
  });

  it("points every icon at a file that exists", () => {
    for (const l of icons()) expect(brand.has(`../${l.href}`), l.href).toBe(true);
  });

  it("lists the SVG last, so browsers that can show it pick it over the PNG", () => {
    const list = icons().filter((l) => l.rel === "icon");
    expect(list.at(-1)?.type).toBe("image/svg+xml");
  });
});
