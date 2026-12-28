// What in plain text becomes a link (DESIGN 7.3, DECISIONS 196): web
// addresses (with a scheme, or a bare domain such as talks.example.com),
// email addresses (mailto:), phone numbers (tel:) and street addresses (the
// maps app). Each kind is found conservatively: a file name, a version, a
// date, a time, an id or a price stays text. Markdown runs the same rules
// (lib/markdown.ts), and never inside code. Pure.
import MarkdownIt, { type MarkdownIt as Md } from "markdown-it";
import { toolFor } from "./tools";

export type LinkKind = "url" | "email" | "phone" | "address";

/** One link found in a text: where it is, its words, where it goes. */
export interface FoundLink {
  start: number;
  end: number;
  text: string;
  href: string;
  kind: LinkKind;
}

type Linkifier = Md["linkify"];
type Match = NonNullable<ReturnType<Linkifier["match"]>>[number];

/**
 * Domain endings people write bare, beyond linkify-it's own (com, org, net,
 * edu, gov, info, ... and every two-letter country), so "semper.dev" and
 * "claude.ai" link.
 */
const MORE_TLDS = [
  "app", "dev", "page", "xyz", "tech", "cloud", "site", "online", "blog", "news", "store", "studio", "design",
  "inc", "art", "live", "life", "world", "today", "email", "chat", "social", "space", "network", "systems",
  "tools", "software", "codes", "run", "agency", "company", "team", "work", "works", "digital", "media",
];

/**
 * Country endings that are also file endings: "README.md", "main.py",
 * "install.sh". Bare, they link only with a path after them ("bun.sh/docs"),
 * or for a service Semper knows ("notion.so").
 */
const FILE_LIKE = new Set(["md", "py", "rs", "sh", "pl", "cc", "so", "ps", "mk", "in", "am", "ac", "cs", "js", "ts", "go", "rb", "cr", "ml", "hs", "jl", "nu", "zip", "mov"]);

/** Sets a linkifier to Semper's rules: bare domains and emails on, IP addresses off. */
export function configureLinkify(l: Linkifier): void {
  l.set({ fuzzyLink: true, fuzzyEmail: true, fuzzyIP: false });
  l.tlds(MORE_TLDS, true);
}

const engine = new MarkdownIt("zero", { linkify: true }).linkify;
configureLinkify(engine);

/** True when a linkifier's match was written without a scheme or "www.": "talks.example.com". */
function bare(raw: string): boolean {
  return !/^[a-z][a-z0-9+.-]*:/i.test(raw) && !/^www\./i.test(raw) && !raw.includes("@");
}

/**
 * Whether a bare domain links: its ending in lower case, and no file ending
 * without a path after it, unless it names a known service.
 */
export function bareDomainLinks(raw: string): boolean {
  const host = raw.split(/[/?#:]/, 1)[0] ?? "";
  const tld = host.slice(host.lastIndexOf(".") + 1);
  if (tld === "" || tld !== tld.toLowerCase()) return false;
  if (/^\d+$/.test(host.split(".")[0] ?? "")) return false;
  if (!FILE_LIKE.has(tld)) return true;
  const path = raw.slice(host.length);
  return /^\/[^/\s]/.test(path) || toolFor(host) !== undefined;
}

/**
 * Semper's judgment of one linkifier match in `text`: a link, its href made
 * https for a bare domain, or undefined when it stays text.
 */
export function acceptMatch(m: Pick<Match, "index" | "lastIndex" | "raw" | "url" | "schema">, text: string): FoundLink | undefined {
  const after = text.charAt(m.lastIndex);
  if (m.schema === "mailto:" || m.url.startsWith("mailto:")) {
    // git@github.com:org/repo is no email.
    if (after === ":" || after === "/") return undefined;
    return { start: m.index, end: m.lastIndex, text: m.raw, href: m.url, kind: "email" };
  }
  if (bare(m.raw)) {
    if (!bareDomainLinks(m.raw)) return undefined;
    // A file name with a dot before it ("lib/main.rs" reads as "main.rs"), or a word on either side.
    const before = text.charAt(m.index - 1);
    if (/[\p{L}\p{N}_/\\.-]/u.test(before)) return undefined;
    return { start: m.index, end: m.lastIndex, text: m.raw, href: m.url.replace(/^http:\/\//i, "https://"), kind: "url" };
  }
  // "www.example.org" is written without a scheme: it opens over https, as a bare domain does.
  const href = /^www\./i.test(m.raw) ? m.url.replace(/^http:\/\//i, "https://") : m.url;
  return { start: m.index, end: m.lastIndex, text: m.raw, href, kind: "url" };
}

// ---------- Phones ----------

/** Nothing that makes a number part of a word, an id, a price or a handle may touch it. */
const NOT_BEFORE = String.raw`(?<![\p{L}\p{N}_+$#@/=.:-])`;
const NOT_AFTER = String.raw`(?![\p{L}\p{N}_]|[-.:/]\d)`;

/**
 * An international number: +, a country code, then groups of digits with
 * spaces, dots, dashes or an area code in brackets. 8 to 15 digits (E.164).
 */
const INTERNATIONAL = String.raw`\+[1-9]\d{0,3}(?:[ .-]?\(\d{1,4}\))?(?:[ .-]?\d{1,5}){1,5}`;
/** A North American number: (415) 555-0132, 415-555-0132 or 415.555.0132, the same mark between groups. */
const NANP = String.raw`\([2-9]\d\d\) ?[2-9]\d\d-\d{4}|[2-9]\d\d(?<sep>[-.])[2-9]\d\d\k<sep>\d{4}`;
const PHONE = new RegExp(`${NOT_BEFORE}(?:${INTERNATIONAL}|${NANP})${NOT_AFTER}`, "gu");

/** A phone number's tel: link: its + and digits only. */
export function telHref(raw: string): string {
  return `tel:${raw.startsWith("+") ? "+" : ""}${raw.replace(/\D/g, "")}`;
}

function phonesIn(text: string): FoundLink[] {
  const out: FoundLink[] = [];
  for (const m of text.matchAll(PHONE)) {
    const raw = m[0];
    const digits = raw.replace(/\D/g, "").length;
    if (raw.startsWith("+")) {
      // Compact, it needs a whole number's length; written in groups, 8 digits will do.
      const grouped = /[ .()-]/.test(raw);
      if (digits > 15 || digits < (grouped ? 8 : 10)) continue;
      // One kind of mark between groups, besides an area code's brackets.
      const marks = new Set(raw.replace(/[\d+()]/g, "").replace(/\) /g, ")"));
      if (marks.size > 1 && !(marks.size === 2 && marks.has(" ") && marks.has("-") && /\(\d+\)/.test(raw))) continue;
    }
    const start = m.index ?? 0;
    out.push({ start, end: start + raw.length, text: raw, href: telHref(raw), kind: "phone" });
  }
  return out;
}

// ---------- Street addresses ----------

const STATES =
  "AL|AK|AZ|AR|CA|CO|CT|DE|DC|FL|GA|HI|ID|IL|IN|IA|KS|KY|LA|ME|MD|MA|MI|MN|MS|MO|MT|NE|NV|NH|NJ|NM|NY|NC|ND|OH|OK|OR|PA|RI|SC|SD|TN|TX|UT|VT|VA|WA|WV|WI|WY|PR";
const SUFFIXES =
  "Street|St|Avenue|Ave|Road|Rd|Boulevard|Blvd|Lane|Ln|Drive|Dr|Way|Court|Ct|Place|Pl|Parkway|Pkwy|Square|Sq|Terrace|Ter|Highway|Hwy|Circle|Cir|Plaza|Trail|Trl|Loop|Alley|Row";
const DIRECTION = String.raw`(?:[NSEW]\.?|North|South|East|West|NE|NW|SE|SW)`;
const NAME = String.raw`(?:[A-Z][a-z']+|\d{1,3}(?:st|nd|rd|th))`;
const STREET = String.raw`(?:(?:${DIRECTION} )?${NAME}(?: ${NAME}){0,3} (?:${SUFFIXES})\.?(?: ${DIRECTION})?|Broadway)`;
const UNIT = String.raw`(?:,? (?:Suite|Ste\.?|Apt\.?|Unit|Floor|Fl\.?|#) ?[A-Za-z0-9-]{1,6})?`;
const CITY = String.raw`[A-Z][a-z']+(?:[ -][A-Z][a-z']+){0,3}`;
/**
 * A United States street address, whole: a number, a street with its
 * suffix, a city, a state and a ZIP code. Anything less stays text.
 */
const ADDRESS = new RegExp(
  String.raw`(?<![\p{L}\p{N}])\d{1,6}(?:-\d{1,4})? ${STREET}${UNIT}, ${CITY}, (?:${STATES}) \d{5}(?:-\d{4})?(?![\p{L}\p{N}])`,
  "gu",
);

/** True on a Mac, an iPhone or an iPad: an address opens Apple Maps. */
export function onApple(): boolean {
  if (typeof navigator === "undefined") return false;
  return /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent || "");
}

/** Where an address opens: Apple Maps on Apple systems, a maps page elsewhere. */
export function mapsHref(address: string, mac = onApple()): string {
  const q = encodeURIComponent(address);
  return mac ? `maps://?q=${q}` : `https://www.google.com/maps/search/?api=1&query=${q}`;
}

/** True for an href mapsHref made. */
export function isMapsHref(href: string): boolean {
  return href.startsWith("maps://?q=") || href.startsWith("https://www.google.com/maps/search/?api=1&query=");
}

function addressesIn(text: string, mac: boolean): FoundLink[] {
  return [...text.matchAll(ADDRESS)].map((m) => {
    const start = m.index ?? 0;
    return { start, end: start + m[0].length, text: m[0], href: mapsHref(m[0], mac), kind: "address" as const };
  });
}

// ---------- All of them ----------

/** Phones and addresses in a text, without overlaps: an address before the numbers in it. */
export function placesIn(text: string, opts: { mac?: boolean } = {}): FoundLink[] {
  const addresses = addressesIn(text, opts.mac ?? onApple());
  const phones = phonesIn(text).filter((p) => !addresses.some((a) => p.start < a.end && a.start < p.end));
  return [...addresses, ...phones].sort((a, b) => a.start - b.start);
}

/** Every link in a plain text, in order and without overlaps. */
export function linksIn(text: string, opts: { mac?: boolean } = {}): FoundLink[] {
  const web = (engine.match(text) ?? []).map((m) => acceptMatch(m, text)).filter((l): l is FoundLink => l !== undefined);
  const places = placesIn(text, opts).filter((p) => !web.some((w) => p.start < w.end && w.start < p.end));
  // An address's or a phone's digits are never a bare domain.
  const kept = web.filter((w) => !places.some((p) => p.start < w.end && w.start < p.end));
  return [...kept, ...places].sort((a, b) => a.start - b.start);
}
