// A platform's address changed (DECISIONS 287). Semper's Cloudflare tunnel
// stopped and Semper started a new one while Claude, ChatGPT or another MCP
// agent has a connection made with the old address, so its agents cannot
// reach Semper until the person gives it the new one. The daemon sends one
// card per platform with the requests to connect, until a connection of the
// platform is made or used after the change, the person dismisses it, or the
// platform is turned off. Pure: the words the Inbox, the notification and the
// setup sheet share.
import type { ConnectorAddressChange } from "../gen/semper/v1/semper_pb";
import { addedIn } from "./connectionRequests";
import { connectorSettings } from "./connector";
import { dayClock } from "./time";

/** "Claude", "ChatGPT" or "your agent's app": who still has the old address. */
function who(provider: string): string {
  return addedIn(provider);
}

function capital(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

/** The card's words: what changed, then why it matters and what to do. */
export function addressChangeWords(a: Pick<ConnectorAddressChange, "provider" | "name">): { title: string; lead: string } {
  const w = who(a.provider);
  return {
    title: `${a.name || "A platform"}'s address changed.`,
    lead: `${capital(w)} still uses the old one, so your agents cannot reach Semper. Give ${w} the new address.`,
  };
}

/** The card in one line pair, as a notification says it. */
export function addressChangeText(a: Pick<ConnectorAddressChange, "provider" | "name">): string {
  const w = addressChangeWords(a);
  return `${w.title} Give ${who(a.provider)} the new address.`;
}

/** The short steps under the card. */
export function addressChangeSteps(provider: string): string[] {
  const w = who(provider);
  // Claude's docs: to change a connector's URL, remove it and add it again (DECISIONS 329).
  if (provider === "claude-duet") {
    return [
      "In Claude, remove the old Semper connector. Claude cannot change its address.",
      "Click Add Semper to Claude, then Continue and Add.",
      "Click Connect in Claude.",
      "In Semper, pick the word its page shows, then click Allow.",
    ];
  }
  return [
    `In ${w}, change the Semper connector's address to the new one, or remove it and add it again.`,
    "Click Connect.",
    "In Semper, pick the word its page shows, then click Allow.",
  ];
}

/** Where the person gives the new address: Claude's connectors page; none Semper could confirm for the others. */
export function addressChangePlace(provider: string): { label: string; href: string } | undefined {
  return connectorSettings(provider);
}

/** "changed 4 min ago", "changed 21:20": when, beside the platform's name. */
export function addressChangedWhen(at: Date | undefined, now: Date): string {
  if (!at) return "";
  const ms = now.getTime() - at.getTime();
  if (ms < 60 * 60_000) return `changed ${Math.max(1, Math.floor(ms / 60_000))} min ago`;
  return `changed ${dayClock(at, now)}`;
}

/** The setup sheet's line near the address: "The address changed at 21:20. Give Claude the new one." */
export function addressChangedLine(provider: string, at: Date | undefined, now: Date): string {
  const w = who(provider);
  return at ? `The address changed at ${dayClock(at, now)}. Give ${w} the new one.` : `The address changed. Give ${w} the new one.`;
}
