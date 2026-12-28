// The mark before every link (DESIGN 7.3, DECISIONS 195): a link never sits
// without one, and every kind of link looks the same, the mark then its
// underlined words. In order:
//   1. a service with a curated mark: its logo (components/ToolIcon.tsx);
//   2. any other site, or an email's domain: the site's own icon, which the
//      daemon fetches and serves at /siteicons/<host>, drawn over the glyph
//      until it loads, while Settings' "Show site icons on links" is on. The
//      host goes to Semper's own daemon only: the daemon asks the site by its
//      registrable domain, so the names an agent put in front of it stay here;
//   3. the glyph of its kind: Semper's own, in the text color, in the same
//      14 px box. A phone and a place have their own glyph and never an icon.
// Pure.
import { PERMITTED_TOOL_MARKS } from "../components/ToolIcon";
import { isMapsHref } from "./linkify";
import { withPass } from "./session";
import { TOOL_KINDS, toolFor, type ToolId, type ToolKind } from "./tools";

/** A glyph of Semper's: a service's kind, or a phone number or a place. */
export type GlyphKind = ToolKind | "phone" | "place";

export interface LinkMarkInfo {
  /** A service with a curated mark: its logo shows. */
  logo?: ToolId;
  /** The glyph that shows when there is no logo, and under a site icon until it loads. */
  glyph: GlyphKind;
  /** The service the link opens, when Semper knows it. */
  tool?: ToolId;
  /** The host whose site's icon to ask the daemon for. Only while site icons are on. */
  site?: string;
}

/** Where the daemon serves a site's icon, with the pass that opens it (lib/session.ts). Never a third party's favicon service. */
export function siteIconUrl(host: string): string {
  return withPass(`/siteicons/${encodeURIComponent(host)}`);
}

/** Endings that never leave this computer or its network, as the daemon refuses them (internal/siteicon). */
const LOCAL = new Set(["localhost", "local", "internal", "lan", "home", "arpa", "intranet", "corp", "private"]);

/** A host the daemon may ask for an icon: a DNS name with a public ending, not an address. */
function fetchable(host: string): boolean {
  const labels = host.split(".");
  if (labels.length < 2 || labels.some((l) => !/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(l))) return false;
  const tld = labels.at(-1) ?? "";
  return !/^\d+$/.test(tld) && !LOCAL.has(tld);
}

function hasLogo(tool: ToolId | undefined): tool is ToolId {
  return tool !== undefined && (PERMITTED_TOOL_MARKS[tool]?.basis.trim() ?? "") !== "";
}

/** The mark for a link, by its href, with site icons on or off. */
export function linkMarkFor(href: string, siteIcons: boolean): LinkMarkInfo {
  if (/^tel:/i.test(href)) return { glyph: "phone" };
  if (isMapsHref(href)) return { glyph: "place" };
  if (/^mailto:/i.test(href)) {
    const address = href.slice("mailto:".length).split("?", 1)[0] ?? "";
    const domain = address.slice(address.lastIndexOf("@") + 1).toLowerCase();
    const tool = domain ? toolFor(domain) : undefined;
    if (hasLogo(tool)) return { logo: tool, glyph: "mail", tool };
    return siteIcons && fetchable(domain) ? { glyph: "mail", site: domain } : { glyph: "mail" };
  }
  let url: URL;
  try {
    url = new URL(href);
  } catch {
    return { glyph: "link" };
  }
  if (url.protocol !== "https:" && url.protocol !== "http:") return { glyph: "link" };
  const tool = toolFor(href);
  if (hasLogo(tool)) return { logo: tool, glyph: TOOL_KINDS[tool], tool };
  const mark: LinkMarkInfo = { glyph: tool ? TOOL_KINDS[tool] : "link" };
  if (tool) mark.tool = tool;
  const host = url.hostname.toLowerCase();
  if (siteIcons && fetchable(host)) mark.site = host;
  return mark;
}
