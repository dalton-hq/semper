import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render } from "@testing-library/react";
import favicon from "../../../assets/brand/favicon.svg?raw";
import { faviconWithDot, tabTitle, useTabBadge } from "./tabBadge";

const SVG_ICON = "/assets/favicon-abc.svg";

function Badge({ count, readColor }: { count: number; readColor?: () => string }) {
  useTabBadge(count, readColor ? { readColor } : {});
  return null;
}

function iconLink(): HTMLLinkElement {
  const link = document.head.querySelector<HTMLLinkElement>('link[rel="icon"][type="image/svg+xml"]');
  if (!link) throw new Error("no icon link");
  return link;
}

const decoded = (href: string) => decodeURIComponent(href.replace(/^data:image\/svg\+xml,/, ""));

describe("faviconWithDot", () => {
  it("keeps the brand's drawing and adds a dot in the needs-you color, ringed in the tile's color", () => {
    const out = faviconWithDot(favicon, "#8d9eff");
    expect(out).toBeDefined();
    expect(out!.startsWith(favicon.replace(/<\/svg>\s*$/, ""))).toBe(true);
    expect(out).toContain('fill="#8d9eff"');
    expect(out).toContain('class="tile"');
    expect(out!.trimEnd().endsWith("</svg>")).toBe(true);
  });

  it("draws no dot from a color it cannot trust", () => {
    expect(faviconWithDot(favicon, "")).toBeUndefined();
    expect(faviconWithDot(favicon, 'red"/><script>alert(1)</script>')).toBeUndefined();
    expect(faviconWithDot(favicon, "rgb(141, 158, 255)")).toContain('fill="rgb(141, 158, 255)"');
  });
});

describe("tabTitle", () => {
  it("leads with the Inbox count, and is the plain name at zero", () => {
    expect(tabTitle(3)).toBe("(3) Semper");
    expect(tabTitle(0)).toBe("Semper");
  });
});

describe("useTabBadge", () => {
  beforeEach(() => {
    delete window.semperDesktop;
    document.title = "Semper";
    document.head.innerHTML = `<link rel="icon" href="/assets/favicon-32.png" sizes="32x32" type="image/png"><link rel="icon" type="image/svg+xml" href="${SVG_ICON}">`;
  });
  afterEach(() => {
    delete window.semperDesktop;
    document.head.innerHTML = "";
  });

  it("puts the count in the title and the dot on the favicon while something needs you, and takes both off at zero", () => {
    const { rerender } = render(<Badge count={3} readColor={() => "#8d9eff"} />);
    expect(document.title).toBe("(3) Semper");
    const href = iconLink().getAttribute("href") ?? "";
    expect(href.startsWith("data:image/svg+xml,")).toBe(true);
    expect(decoded(href)).toContain('fill="#8d9eff"');

    rerender(<Badge count={0} readColor={() => "#8d9eff"} />);
    expect(document.title).toBe("Semper");
    expect(iconLink().getAttribute("href")).toBe(SVG_ICON);

    rerender(<Badge count={1} readColor={() => "#8d9eff"} />);
    expect(document.title).toBe("(1) Semper");
    expect(decoded(iconLink().getAttribute("href") ?? "")).toContain('fill="#8d9eff"');
  });

  it("puts the favicon back when the app closes", () => {
    const { unmount } = render(<Badge count={2} readColor={() => "#8d9eff"} />);
    unmount();
    expect(iconLink().getAttribute("href")).toBe(SVG_ICON);
  });

  it("leaves the PNG fallback alone", () => {
    render(<Badge count={2} readColor={() => "#8d9eff"} />);
    expect(document.head.querySelector('link[type="image/png"]')?.getAttribute("href")).toBe("/assets/favicon-32.png");
  });

  it("keeps the plain favicon when the needs-you color cannot be read", () => {
    render(<Badge count={2} readColor={() => ""} />);
    expect(document.title).toBe("(2) Semper");
    expect(iconLink().getAttribute("href")).toBe(SVG_ICON);
  });

  it("changes nothing on the favicon in the desktop app, which has the Dock badge", () => {
    window.semperDesktop = { notify: vi.fn(), onOpen: vi.fn(() => () => {}) };
    render(<Badge count={4} readColor={() => "#8d9eff"} />);
    expect(iconLink().getAttribute("href")).toBe(SVG_ICON);
    expect(document.title).toBe("(4) Semper");
  });

  it("draws the dot again in the new color when the accent changes", async () => {
    let color = "#8d9eff";
    render(<Badge count={2} readColor={() => color} />);
    color = "#3ccbc2";
    document.documentElement.dataset.accent = "teal";
    await vi.waitFor(() => expect(decoded(iconLink().getAttribute("href") ?? "")).toContain('fill="#3ccbc2"'));
    delete document.documentElement.dataset.accent;
  });
});
