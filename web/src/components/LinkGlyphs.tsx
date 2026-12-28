// Semper's glyphs and markup for a link's mark (DESIGN 7.3, DECISIONS 195):
// the phone and place glyphs beside the kinds' (ToolIcon.tsx), and the mark
// as HTML for bot text, which markdown renders outside React. No data here,
// so lib/markdown.ts can use it.
import { siteIconUrl, type GlyphKind, type LinkMarkInfo } from "../lib/linkMarks";
import type { ToolId, ToolKind } from "../lib/tools";
import { KIND_GLYPHS, KindIcon, kindIconHtml, toolIconHtml } from "./ToolIcon";

/** A phone and a place, on the glyphs' 16 px grid, with their pen. */
export const LINK_GLYPHS: Record<"phone" | "place", readonly string[]> = {
  // A handset: the earpiece top left, the mouthpiece bottom right.
  phone: ["M6 2.25H3.75a1.5 1.5 0 0 0-1.5 1.6c.6 5.3 4.6 9.3 9.9 9.9a1.5 1.5 0 0 0 1.6-1.5V10l-2.75-1-1.5 1.5a7.5 7.5 0 0 1-3.5-3.5L7.5 5.5z"],
  // A map pin.
  place: ["M8 14.25s4.75-4.1 4.75-7.75a4.75 4.75 0 0 0-9.5 0c0 3.65 4.75 7.75 4.75 7.75z", "M8 8.25a1.75 1.75 0 1 0 0-3.5 1.75 1.75 0 0 0 0 3.5z"],
};

const STROKE = { stroke: "currentColor", strokeWidth: 1.5, strokeLinecap: "round", strokeLinejoin: "round" } as const;
const STROKE_ATTRS = 'stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"';

function isToolKind(kind: GlyphKind): kind is ToolKind {
  return kind in KIND_GLYPHS;
}

/** A glyph as markup, for HTML built outside React (bot text links). */
export function glyphHtml(kind: GlyphKind, tool?: ToolId): string {
  if (isToolKind(kind)) return kindIconHtml(kind, tool);
  const paths = LINK_GLYPHS[kind].map((d) => `<path d="${d}" ${STROKE_ATTRS}/>`).join("");
  return `<svg class="tool-icon" data-kind="${kind}" viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">${paths}</svg>`;
}

/** A glyph, 14 px in the text color. */
export function Glyph({ kind, tool }: { kind: GlyphKind; tool?: ToolId }) {
  if (isToolKind(kind)) return <KindIcon kind={kind} tool={tool} />;
  return (
    <svg className="tool-icon" data-kind={kind} viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      {LINK_GLYPHS[kind].map((d) => (
        <path key={d} d={d} {...STROKE} />
      ))}
    </svg>
  );
}

function escapeAttr(s: string): string {
  return s.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

/** A link's mark as markup, for HTML built outside React. lib/siteIcons.ts shows an icon once it loads. */
export function linkMarkHtml(info: LinkMarkInfo): string {
  if (info.logo) return toolIconHtml(info.logo);
  const glyph = glyphHtml(info.glyph, info.tool);
  if (!info.site) return glyph;
  const site = escapeAttr(info.site);
  return `<span class="site-mark" data-site="${site}">${glyph}<img class="site-icon" src="${escapeAttr(siteIconUrl(info.site))}" alt="" draggable="false" loading="lazy" decoding="async" referrerpolicy="no-referrer"></span>`;
}

