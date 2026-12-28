// Grok Bot's documented deep link (https://docs.x.ai/grok-bot/deep-links,
// DECISIONS 182): grokbot://app/v1/prompt?id=<agent id>&text=<message> opens
// the agent's chat in the Grok Bot app with the text in its message box, only
// if the box is empty, and never sends it: the person presses Send there. Built
// exactly as the documentation's own builder builds it, always with the agent's
// id; without text it opens the agent's chat with nothing filled in. The daemon
// builds the same links (internal/provider/grokofficial/deeplink.go): both are
// tested against testdata/deeplinks/grokbot.json.

/** The most text the link takes, counted as JavaScript counts a string's length. */
export const MAX_LINK_TEXT = 1000;
/** The longest link the documentation's builder makes. */
export const MAX_LINK_LENGTH = 2048;

/** Why a link cannot be made: the documentation builder's own reasons. */
export type LinkProblem = "bot-id" | "empty-text" | "text-too-long" | "link-too-long";

export type GrokBotLink = { ok: true; url: string } | { ok: false; reason: LinkProblem };

const AGENT_ID = /^[A-Za-z0-9_-]{1,128}$/;
const LONE_SURROGATE = /[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/g;

/** Text as Grok Bot fills it in from a link: control characters, line breaks and tabs too, become spaces. */
export function linkText(text: string): string {
  let out = "";
  for (let i = 0; i < text.length; i++) {
    const c = text.charCodeAt(i);
    out += c <= 31 || (c >= 127 && c <= 159) ? " " : text[i];
  }
  return out.replace(LONE_SURROGATE, "\uFFFD");
}

/** The link that opens an agent's chat in Grok Bot, with text in its message box when there is any. */
export function grokBotPromptLink(agentId: string, text = ""): GrokBotLink {
  if (!AGENT_ID.test(agentId)) return { ok: false, reason: "bot-id" };
  const base = `grokbot://app/v1/prompt?id=${encodeURIComponent(agentId)}`;
  if (text === "") return { ok: true, url: base };
  const t = linkText(text);
  if (!/\S/.test(t)) return { ok: false, reason: "empty-text" };
  if (t.length > MAX_LINK_TEXT) return { ok: false, reason: "text-too-long" };
  const url = `${base}&text=${encodeURIComponent(t)}`;
  if (url.length > MAX_LINK_LENGTH) return { ok: false, reason: "link-too-long" };
  return { ok: true, url };
}
