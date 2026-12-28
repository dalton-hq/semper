// Bot text as markdown (ARCHITECTURE 14, DECISIONS 023): raw HTML off, every
// web link shows its real host and opens in a new tab, images are never
// loaded. Every link starts with its mark (DESIGN 7.3, DECISIONS 195): a
// curated logo, its site's icon, or Semper's glyph. Emails, phone numbers,
// street addresses and bare domains become links by lib/linkify.ts's rules,
// never inside code (DECISIONS 196). A bare URL is shown without its scheme,
// and a paragraph that is only a link to something the run's cards already
// show is left out. The mark and the host stay on the line with the link's
// words (DECISIONS 121).
import MarkdownIt, { type StateCore, type Token } from "markdown-it";
import { linkMarkHtml } from "../components/LinkGlyphs";
import { linkMarkFor } from "./linkMarks";
import { acceptMatch, configureLinkify, placesIn } from "./linkify";
import { hostOf, sameUrl, saysHost, shownHost, webAddress } from "./links";

const md = new MarkdownIt({ html: false, linkify: true, breaks: true });
configureLinkify(md.linkify);

type Env = Record<string, unknown> & {
  /** URLs shown as cards under the message. */
  cards?: ReadonlySet<string>;
  /** Links may show their site's icon (Settings, DECISIONS 195). */
  siteIcons?: boolean;
  /** An address opens Apple Maps. Undefined: as this system is. */
  mac?: boolean;
};

function textToken(state: StateCore, content: string): Token {
  const t = new state.Token("text", "", 0);
  t.content = content;
  return t;
}

/**
 * Semper's rules over markdown-it's linkify (lib/linkify.ts): a bare domain
 * that reads as a file name, or an email in an scp address, goes back to
 * text; a bare domain opens over https. Then phones and street addresses in
 * the text outside links become links too. Code spans and blocks hold no
 * text tokens, so nothing in code is linked.
 */
function linkifyMore(state: StateCore, children: Token[]): Token[] {
  const env = state.env as Env;
  // 1. Judge linkify's links; merge the text around one that goes back to text.
  const judged: Token[] = [];
  const pushText = (content: string) => {
    const last = judged.at(-1);
    if (last?.type === "text") last.content += content;
    else judged.push(textToken(state, content));
  };
  for (let i = 0; i < children.length; i++) {
    const t = children[i]!;
    if (t.type === "link_open" && t.markup === "linkify" && children[i + 1]?.type === "text" && children[i + 2]?.type === "link_close") {
      const raw = children[i + 1]!.content;
      const href = String(t.attrGet("href") ?? "");
      const before = judged.at(-1)?.type === "text" ? judged.at(-1)!.content : "";
      const after = children[i + 3]?.type === "text" ? children[i + 3]!.content : "";
      const ok = acceptMatch(
        { index: before.length, lastIndex: before.length + raw.length, raw, url: href, schema: href.startsWith("mailto:") ? "mailto:" : "" },
        before + raw + after,
      );
      if (!ok) {
        pushText(raw);
        i += 2;
        continue;
      }
      t.attrSet("href", md.normalizeLink(ok.href));
      judged.push(t, children[i + 1]!, children[i + 2]!);
      i += 2;
      continue;
    }
    if (t.type === "text") pushText(t.content);
    else judged.push(t);
  }
  // 2. Phones and addresses in text outside links.
  const out: Token[] = [];
  let depth = 0;
  for (const t of judged) {
    if (t.type === "link_open") depth++;
    if (t.type === "link_close") depth--;
    if (t.type !== "text" || depth > 0) {
      out.push(t);
      continue;
    }
    const found = placesIn(t.content, env.mac === undefined ? {} : { mac: env.mac });
    if (found.length === 0) {
      out.push(t);
      continue;
    }
    let at = 0;
    for (const f of found) {
      if (f.start > at) out.push(textToken(state, t.content.slice(at, f.start)));
      const open = new state.Token("link_open", "a", 1);
      open.attrSet("href", f.href);
      open.markup = "semper";
      open.info = f.kind;
      const close = new state.Token("link_close", "a", -1);
      close.markup = "semper";
      out.push(open, textToken(state, f.text), close);
      at = f.end;
    }
    if (at < t.content.length) out.push(textToken(state, t.content.slice(at)));
  }
  return out;
}

/** One key for an address, however it was written: normalized as markdown-it links it, without a trailing slash. */
function urlKey(url: string): string {
  return sameUrl(md.normalizeLink(url));
}

/** "https://docs.example.com/" as "docs.example.com". */
function prettyUrl(url: string): string {
  return url.replace(/^https?:\/\//i, "").replace(/\/$/, "");
}

/** The text between a link_open at `open` and its link_close. */
function linkText(children: Token[], open: number): { text: string; close: number } {
  let text = "";
  let i = open + 1;
  for (; i < children.length && children[i]?.type !== "link_close"; i++) text += children[i]?.content ?? "";
  return { text, close: i };
}

md.core.ruler.push("semper_links", (state) => {
  const env = state.env as Env;
  const cards = new Set([...(env.cards ?? [])].map(urlKey));
  const tokens = state.tokens;

  for (const block of tokens) {
    if (block.type !== "inline" || !block.children) continue;
    block.children = linkifyMore(state, block.children);
    const children = block.children;
    for (let i = 0; i < children.length; i++) {
      const open = children[i];
      if (open?.type !== "link_open") continue;
      const href = String(open.attrGet("href") ?? "");
      const { text, close } = linkText(children, i);
      // A bare URL: show it without the scheme. Its host is already in the text.
      if (/^https?:\/\//i.test(href) && sameUrl(text) === sameUrl(href)) {
        for (let j = i + 1; j < close; j++) {
          const t = children[j];
          if (t?.type === "text") t.content = j === i + 1 ? prettyUrl(href) : "";
        }
      }
      i = close;
    }
  }

  // Drop paragraphs that are only one link to a card.
  if (cards.size === 0) return;
  for (let i = tokens.length - 3; i >= 0; i--) {
    if (tokens[i]?.type !== "paragraph_open" || tokens[i + 1]?.type !== "inline" || tokens[i + 2]?.type !== "paragraph_close") continue;
    const kids = (tokens[i + 1]?.children ?? []).filter((t) => !(t.type === "text" && t.content.trim() === "") && t.type !== "softbreak");
    const first = kids[0];
    if (first?.type !== "link_open" || kids.at(-1)?.type !== "link_close") continue;
    if (kids.slice(1, -1).some((t) => t.type === "link_open")) continue;
    if (cards.has(urlKey(String(first.attrGet("href") ?? "")))) tokens.splice(i, 3);
  }
});

/** A link's mark in a span that does not wrap, ending in a word joiner: it stays on the line with the link's first word. */
function markSpan(html: string): string {
  return `<span class="link-icon">${html}\u2060</span>`;
}

md.renderer.rules.link_open = (tokens, idx, options, env: Env | undefined, self) => {
  const token = tokens[idx];
  if (!token) return "";
  // A web link opens in a new tab, at the address its host is shown from. mailto:, tel: and a maps link go to the app that opens them.
  const web = webAddress(String(token.attrGet("href") ?? ""));
  if (web) {
    token.attrSet("href", web);
    token.attrSet("target", "_blank");
    token.attrSet("rel", "noopener noreferrer");
  }
  const href = String(token.attrGet("href") ?? "");
  return self.renderToken(tokens, idx, options) + markSpan(linkMarkHtml(linkMarkFor(href, env?.siteIcons ?? false)));
};

md.renderer.rules.link_close = (tokens, idx, options, _env, self) => {
  // Find the matching link_open and the text between them.
  let open = idx - 1;
  let text = "";
  while (open >= 0 && tokens[open]?.type !== "link_open") {
    const t = tokens[open]!;
    // A line break, or a picture's words with its own host beside them: the text is more than an address.
    text = (t.type === "image" || t.type === "softbreak" || t.type === "hardbreak" ? "\n" : t.content) + text;
    open -= 1;
  }
  const href = String(tokens[open]?.attrGet("href") ?? "");
  const web = webAddress(href);
  const host = web ? shownHost(web) : "";
  // The real host, inside the link and quieter than its text, unless the text is that host's own address.
  // In a span that does not wrap, after a word joiner: the line never breaks between the words and their host.
  const tail = host && !saysHost(text, web) ? `<span class="link-tail">\u2060<span class="link-host">${md.utils.escapeHtml(host)}</span></span>` : "";
  return tail + self.renderToken(tokens, idx, options);
};

md.renderer.rules.image = (tokens, idx) => {
  const token = tokens[idx];
  const alt = token?.content || "image";
  const host = hostOf(String(token?.attrGet("src") ?? ""));
  return `<span class="image-ref">[${md.utils.escapeHtml(alt)}${host ? `, ${md.utils.escapeHtml(host)}` : ""}]</span>`;
};

export function renderBotText(text: string, opts: { cards?: readonly string[]; siteIcons?: boolean; mac?: boolean } = {}): string {
  const env: Env = { cards: new Set(opts.cards ?? []), siteIcons: opts.siteIcons ?? false };
  if (opts.mac !== undefined) env.mac = opts.mac;
  return md.render(text, env);
}

/** Every web address a text links to, bare or written as markdown, once each, in order. Not an email, a phone or a place. */
export function linkedUrls(text: string): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  for (const block of md.parse(text, {})) {
    for (const t of block.children ?? []) {
      if (t.type !== "link_open") continue;
      const href = webAddress(String(t.attrGet("href") ?? ""));
      const k = urlKey(href);
      if (href && !seen.has(k)) {
        seen.add(k);
        out.push(href);
      }
    }
  }
  return out;
}

/**
 * The cards a run shows under its messages, so nothing shows twice (DESIGN
 * 7.3). `reported`: the cards are the report's. A report's card with a title
 * stands for its link, and a paragraph that is only that link is left out of
 * the text. Any other card, a link Semper found in the text (ARCHITECTURE
 * 8.3) or a report's card with no title, is left out when the text already
 * shows its link with its host: a found link's title is only the words the
 * text shows it with (DECISIONS 152), never a name of its own.
 */
export function cardsShown<T extends { url: string; title: string }>(cards: readonly T[], texts: readonly string[], reported: boolean): T[] {
  const inText = new Set(texts.flatMap(linkedUrls).map(urlKey));
  return cards.filter((c) => (reported && c.title.trim() !== "") || !inText.has(urlKey(c.url)));
}
