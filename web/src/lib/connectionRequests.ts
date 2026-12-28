// A platform asking to connect (DECISIONS 283, 310). When Claude, ChatGPT or
// another MCP agent adds the Semper connector, Semper's page shows a word and
// waits; the request shows here, in the Inbox and the platform's setup sheet,
// with that word among others no page shows. Only the person, who sees their
// own page, can pick the right one: anyone who knows the address can open such
// a page, and the app cannot tell whose is whose.
// Pure: the words and rules the screens and the notifications share.
import type { ConnectionRequest, ExpiredConnectionRequest } from "../gen/semper/v1/semper_pb";
import { toDate } from "./proto";
import { dayClock } from "./time";

/** Where the person adds the connector, by platform. */
const ADDED_IN: Record<string, string> = { "claude-duet": "Claude", "openai-dots": "ChatGPT", "meta-muse": "Muse", rakazo: "Rakazo" };

/** Where the person adds Semper for a platform: "Claude", "ChatGPT", or their agent's app. */
export function addedIn(provider: string): string {
  return ADDED_IN[provider] ?? "your agent's app";
}

/** The item's words: what asks, and what to do. */
export function requestWords(r: ConnectionRequest): { title: string; lead: string } {
  return {
    title: `${r.name || "A platform"} wants to connect.`,
    lead: `If you just added Semper in ${addedIn(r.provider)}, its page shows a word. Pick that word.`,
  };
}

/** The item in one sentence pair, as a notification says it. */
export function requestText(r: ConnectionRequest): string {
  const w = requestWords(r);
  return `${w.title} ${w.lead}`;
}

/** Where Semper's page sends the person back, and when to say no. What the client calls itself is not here: whoever asks picks it. */
export function requestBack(r: ConnectionRequest): string {
  const hosts = r.redirectHosts.join(" or ") || "the app you are connecting";
  return `Back to ${hosts}${r.local ? ", a program on the computer the page is open on" : ""}. If the word is not here, or you did not add Semper, click Deny.`;
}

/** The requests still waiting at `now`: one past its end has gone from Semper's page too. */
export function liveRequests(list: readonly ConnectionRequest[] | undefined, now: Date): ConnectionRequest[] {
  return (list ?? []).filter((r) => {
    const end = toDate(r.expiresAt);
    return end === undefined || end.getTime() > now.getTime();
  });
}

/** "expires in 9 min": the request's own end, which Semper's page keeps too. */
export function requestExpires(r: ConnectionRequest, now: Date): string {
  const end = toDate(r.expiresAt);
  if (!end) return "";
  const min = Math.max(1, Math.ceil((end.getTime() - now.getTime()) / 60_000));
  return `expires in ${min} min`;
}

/** How to make a platform ask again: Claude keeps the connector and asks on Connect; the others are not known to. */
function askAgain(provider: string): string {
  return provider === "claude-duet" ? "In Claude, click Connect on Semper again." : `Add Semper in ${addedIn(provider)} again.`;
}

/** The Inbox's quiet line for a request that ran out before the person allowed it (DECISIONS 330). */
export function ranOutWords(r: Pick<ExpiredConnectionRequest, "provider" | "name" | "expiredAt" | "platformOff">, now: Date): { title: string; lead: string } {
  const at = toDate(r.expiredAt);
  if (r.platformOff) {
    return {
      title: `An app tried to connect as ${r.name || "a platform"}, which is off.`,
      lead: `Semper refused it${at ? ` at ${dayClock(at, now)}` : ""}. If it was yours, turn ${r.name || "the platform"} on in its setup, then connect again. If not, dismiss this.`,
    };
  }
  return {
    title: `A request to connect ${r.name || "a platform"} ran out.`,
    lead: `Nobody allowed it within 10 minutes, so it ended${at ? ` at ${dayClock(at, now)}` : ""}. ${askAgain(r.provider)} If you did not ask for it, dismiss this.`,
  };
}

/** The same in the setup sheet's step 3. */
export function ranOutLine(r: Pick<ExpiredConnectionRequest, "provider" | "expiredAt" | "platformOff">, now: Date): string {
  const at = toDate(r.expiredAt);
  if (r.platformOff) return `An app tried to connect${at ? ` at ${dayClock(at, now)}` : ""}, while this was off. Turn it on, then connect again there.`;
  return `The last request ran out${at ? ` at ${dayClock(at, now)}` : ""}. ${askAgain(r.provider)}`;
}

/** Step 3 of the setup sheet before a request comes. */
export function allowStepLine(provider: string): string {
  return `When you add Semper in ${addedIn(provider)}, its page shows a word and waits. Pick that word here or in your Inbox, then click Allow.`;
}

/**
 * What stands in front of Semper's page on this address, or undefined: ngrok's
 * free plan shows a warning of its own to a browser first, and someone who
 * does not expect it takes it for a problem (DECISIONS 324).
 */
export function firstPageNote(address: string): string | undefined {
  let host = "";
  try {
    host = new URL(address).hostname;
  } catch {
    return undefined;
  }
  return /\.ngrok-free\.(app|dev)$/.test(host) ? "ngrok shows a warning page of its own first. Check that it names your address, press Visit Site, and Semper's page opens." : undefined;
}
