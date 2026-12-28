// The browser tab says when something needs you (DECISIONS 115): the title
// leads with the Inbox count, "(3) Semper", and the favicon gets a small dot
// in the needs-you hue, the one place the favicon spends it. The desktop app
// keeps its plain icon: its Dock badge says it there.
import { useEffect, useState } from "react";
import favicon from "../../../assets/brand/favicon.svg?raw";
import { desktopBridge } from "./desktop";

/** "(3) Semper" while something needs you, "Semper" otherwise. */
export function tabTitle(count: number): string {
  return count > 0 ? `(${count}) Semper` : "Semper";
}

// A color as computed styles give it: a hex value, or rgb() and friends with numbers only.
const SAFE_COLOR = /^(#[0-9a-fA-F]{3,8}|(rgb|rgba|hsl|hsla|oklch|oklab|color)\([0-9a-zA-Z.,%/\s-]+\))$/;

/**
 * The favicon with the needs-you dot in its top right corner, on the brand's
 * own 100 by 100 drawing. The dot is ringed in the tile's color (the
 * drawing's "tile" class, which follows the browser's light or dark chrome),
 * so it stays apart from the mark. Undefined for a color it cannot trust.
 */
export function faviconWithDot(svg: string, color: string): string | undefined {
  const c = color.trim();
  if (!SAFE_COLOR.test(c)) return undefined;
  const dot = `<circle class="tile" cx="78" cy="22" r="23"/><circle cx="78" cy="22" r="16" fill="${c}"/>`;
  return svg.replace(/<\/svg>\s*$/, `${dot}</svg>`);
}

/** The needs-you hue as the page's tokens give it now (--needs, which follows the accent and the theme). */
export function readNeedsColor(): string {
  return getComputedStyle(document.documentElement).getPropertyValue("--needs").trim();
}

const ICON = 'link[rel~="icon"][type="image/svg+xml"]';

/** Bumps when the accent or the theme changes, so the dot is drawn again in the new hue. */
export function useColorVersion(): number {
  const [v, setV] = useState(0);
  useEffect(() => {
    const bump = () => setV((x) => x + 1);
    const obs = new MutationObserver(bump);
    obs.observe(document.documentElement, { attributes: true, attributeFilter: ["data-accent", "data-theme"] });
    const media = window.matchMedia?.("(prefers-color-scheme: light)");
    media?.addEventListener?.("change", bump);
    return () => {
      obs.disconnect();
      media?.removeEventListener?.("change", bump);
    };
  }, []);
  return v;
}

/**
 * Keeps the tab's title and favicon in step with the Inbox count. In the
 * desktop app only the title follows it; the favicon is left alone.
 */
export function useTabBadge(count: number, opts: { readColor?: () => string } = {}): void {
  const read = opts.readColor ?? readNeedsColor;
  const version = useColorVersion();

  useEffect(() => {
    document.title = tabTitle(count);
  }, [count]);

  useEffect(() => {
    if (desktopBridge()) return;
    const link = document.querySelector<HTMLLinkElement>(ICON);
    if (!link) return;
    const plain = link.dataset.plainHref ?? link.getAttribute("href") ?? "";
    link.dataset.plainHref = plain;
    const dotted = count > 0 ? faviconWithDot(favicon, read()) : undefined;
    link.setAttribute("href", dotted ? `data:image/svg+xml,${encodeURIComponent(dotted)}` : plain);
    return () => link.setAttribute("href", plain);
  }, [count, read, version]);
}
