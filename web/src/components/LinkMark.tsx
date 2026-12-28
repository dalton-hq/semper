// The one mark every link shows (DESIGN 7.3, DECISIONS 195, 197): in
// threads' markdown, run cards and their rows, the Outputs list and ask
// cards. A curated logo, a site's own icon, or Semper's glyph, always in the
// glyph's 14 px box, so rows and chips line up. lib/linkMarks.ts picks which;
// LinkGlyphs.tsx draws the glyphs and the same mark as HTML.
//
// A site's icon is an <img> from the daemon (/siteicons/<host>), never inline
// SVG: an SVG drawn as an image runs nothing. It sits over the glyph, unseen
// until it loads; a site with no icon leaves the glyph.
import { useMemo, useState, type ReactNode } from "react";
import { useSiteIconsOn } from "../lib/data";
import { linkMarkFor, siteIconUrl, type GlyphKind, type LinkMarkInfo } from "../lib/linkMarks";
import { linksIn } from "../lib/linkify";
import { useFilePass } from "../lib/session";
import type { ToolId } from "../lib/tools";
import { Glyph } from "./LinkGlyphs";
import { ToolIcon } from "./ToolIcon";

/** A site's icon over its glyph: the glyph until the icon loads, and for good if it never does. */
function SiteMark({ site, glyph, tool }: { site: string; glyph: GlyphKind; tool?: ToolId }) {
  useFilePass(); // the address changes with it
  const src = siteIconUrl(site);
  const [loaded, setLoaded] = useState<string>("");
  return (
    <span className="site-mark" data-site={site} data-loaded={loaded === src ? "" : undefined} aria-hidden="true">
      <Glyph kind={glyph} tool={tool} />
      <img
        className="site-icon"
        src={src}
        alt=""
        draggable={false}
        loading="lazy"
        decoding="async"
        referrerPolicy="no-referrer"
        onLoad={() => setLoaded(src)}
      />
    </span>
  );
}

/** The mark a resolved link shows. */
export function LinkMarkView({ info }: { info: LinkMarkInfo }) {
  if (info.logo) return <ToolIcon tool={info.logo} />;
  if (info.site) return <SiteMark site={info.site} glyph={info.glyph} tool={info.tool} />;
  return <Glyph kind={info.glyph} tool={info.tool} />;
}

/** The mark before a link to `href`, with site icons as Settings has them. */
export function LinkMark({ href }: { href: string }) {
  const on = useSiteIconsOn();
  return <LinkMarkView info={linkMarkFor(href, on)} />;
}

/** True for a link to the web: it opens in a new tab. mailto:, tel: and maps go to their app. */
function webHref(href: string): boolean {
  return /^https?:\/\//i.test(href);
}

/**
 * Plain text with its links made links (lib/linkify.ts, DECISIONS 196): web
 * addresses, emails, phone numbers and street addresses, each with its mark
 * and the same underline as a link in an agent's message. For text that is
 * not markdown, such as an ask's question.
 */
export function LinkedText({ text }: { text: string }) {
  const parts = useMemo(() => linksIn(text), [text]);
  if (parts.length === 0) return <>{text}</>;
  const out: ReactNode[] = [];
  let at = 0;
  for (const p of parts) {
    if (p.start > at) out.push(text.slice(at, p.start));
    const web = webHref(p.href);
    out.push(
      <a key={p.start} className="inline-link" href={p.href} {...(web ? { target: "_blank", rel: "noopener noreferrer" } : {})}>
        <span className="link-icon">
          <LinkMark href={p.href} />
          {"⁠"}
        </span>
        {p.text}
      </a>,
    );
    at = p.end;
  }
  if (at < text.length) out.push(text.slice(at));
  return <>{out}</>;
}
