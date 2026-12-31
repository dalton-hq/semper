// Grok Bot's official mode (DECISIONS 175): Grok Bot's agents report to
// Semper through its MCP server, and the person's words go back through each
// agent's own webhook routine, or wait in Semper until it checks in. Pure:
// the words and rules the screens share.
import type { Bot } from "../gen/semper/v1/semper_pb";
import { MAX_LINK_TEXT, grokBotPromptLink } from "./deeplinks";
import { toDate } from "./proto";
import { isConnectorProvider } from "./connector";
import { LOCAL_PROVIDER } from "./ownBots";

/** The provider id of an agent that reports to Semper. */
export const OFFICIAL_PROVIDER = "grokbot-official";

/** True for an agent whose every row is its own word: what it reported, not what Semper read. The connector's platforms too (DECISIONS 198), and the person's own bots (353). */
export function isReported(provider: string): boolean {
  return provider === OFFICIAL_PROVIDER || provider === LOCAL_PROVIDER || isConnectorProvider(provider);
}

/** Grok Bot's prompt link takes at most this many characters of text (lib/deeplinks.ts). */
export const DEEP_LINK_MAX = MAX_LINK_TEXT;

/**
 * Grok Bot's one documented deep link, by the one builder Semper has
 * (lib/deeplinks.ts, DECISIONS 182): it opens the agent's chat with the text
 * in the message box, and the person presses Send there. Undefined without
 * the agent's id (from its share link) or when the builder refuses the text.
 */
export function deepLink(appBotId: string, text: string): string | undefined {
  const link = grokBotPromptLink(appBotId, text);
  return link.ok ? link.url : undefined;
}

/**
 * Whether a message answers something an agent asked approval for (DECISIONS
 * 408), by the id Semper gave it. "Approved." alone does not say what for, and
 * the whole answer waits in Semper: it goes out that way only, once.
 */
export function answersApproval(replyToEntryId: string): boolean {
  return replyToEntryId.startsWith("apr_");
}

/** What official mode cannot show, said once in Settings. */
export const LIMITS_NOTE =
  "In official mode Semper sees only what your agents report, and what they ask you. They ask for your approval here because the skill tells them to: Semper cannot hold them to it. It does not show transcripts, agents that never report, or Grok Bot's own approval cards, forms and drafts: those stay in Grok Bot.";

export interface OfficialStep {
  id: "on" | "tailscale" | "connector" | "review" | "skill" | "agents" | "test";
  title: string;
}

/** The short guided setup, in order. */
export const OFFICIAL_STEPS: readonly OfficialStep[] = [
  { id: "on", title: "Turn on Semper's MCP server" },
  { id: "tailscale", title: "Reach it through your Tailscale" },
  { id: "connector", title: "Add the Semper connector in Grok Bot" },
  { id: "review", title: "Let Auto Review allow Semper's tools" },
  { id: "skill", title: "Save the Report to Semper skill" },
  { id: "agents", title: "Tell each agent, and add its routine" },
  { id: "test", title: "Test it" },
];

/** Runs and the hourly caps, said where the person sets up a webhook. */
export const RUNS_NOTE =
  "Each answer starts a run and uses some of your Grok Bot usage. Grok Bot allows 300 runs an hour across routines and 200 per routine; Semper stays under that.";

/** The note an answer Semper keeps for the agent carries (the daemon's engine.NoteHeld). */
export const NOTE_HELD = "Waits in Semper until the agent picks it up.";

/** What a message to an agent without a webhook routine does. `here`: it is for one of its chats, which alone takes it (DECISIONS 334). */
export function heldLine(agent: string, here = false): string {
  return here ? `Waits in Semper until ${agent} checks in from this chat.` : `Waits in Semper until ${agent} checks in.`;
}

/**
 * Where the box is, for an agent with chats (DECISIONS 334): in one of them,
 * or on the agent's page, where words are for whichever chat checks in next.
 */
export type BoxPlace = "chat" | "page";

/** The line under the composer for an agent that reports to Semper, by how words reach it. */
export function composerLine(route: string, agent: string, place?: BoxPlace): string | undefined {
  if (route === "webhook") return "Starts a run in Grok Bot through its Semper inbox routine. Uses some of your Grok Bot usage.";
  if (route === "pickup") return place === "page" ? `Waits in Semper. The next chat ${agent} checks in from takes it.` : heldLine(agent, place === "chat");
  // The person's own bot, while it listens (DECISIONS 353): its command starts now.
  if (route === "listening") return place === "page" ? `Goes to ${agent} at once, as a new chat.` : `Goes to ${agent} at once.`;
  // OpenAI dots (DECISIONS 201): held, and one event wakes it.
  if (route === "events") return `Waits in Semper. Semper wakes ${agent} to pick it up.`;
  return undefined;
}

/**
 * What a message to n agents starts, before it goes: "2 runs. 1 agent gets it
 * when it checks in." held: how many only pick words up when they check in
 * (Bot.route "pickup"), where Semper starts nothing.
 */
export function runWords(n: number, held: number): string {
  const starts = n - held;
  const runs = starts === 1 ? "1 run." : `${starts} runs.`;
  if (held === 0) return runs;
  if (starts === 0) return n === 1 ? "It waits in Semper until it checks in." : "It waits in Semper until each of them checks in.";
  return `${runs} ${held === 1 ? "1 agent gets it when it checks in." : `${held} agents get it when they check in.`}`;
}

/** How many of these routes (Bot.route) only pick words up when the agent checks in. */
export function pickupCount(routes: readonly (string | undefined)[]): number {
  return routes.filter((r) => r === "pickup").length;
}

/** The same, for agents by their keys. */
export function pickupsOf(bots: readonly Bot[], keys: readonly string[]): number {
  const picked = new Set(keys);
  return pickupCount(bots.filter((b) => picked.has(b.botKey)).map((b) => b.route));
}

/** The Grok Bot row's line while official mode is on. */
export function officialLine(agents: number): string {
  if (agents === 0) return "Semper's MCP server is on. No agent has reported yet.";
  return agents === 1 ? "1 agent reports to Semper." : `${agents} agents report to Semper.`;
}

/** The first agent that reports to Semper and was active after the click: "Test it". */
export function checkedIn(bots: readonly Bot[], since: Date): { name: string; at: Date } | undefined {
  let first: { name: string; at: Date } | undefined;
  for (const b of bots) {
    if (!isReported(b.provider)) continue;
    const at = toDate(b.lastActivityAt);
    if (!at || at.getTime() <= since.getTime()) continue;
    if (!first || at < first.at) first = { name: b.name, at };
  }
  return first;
}

/** The connector's address when Tailscale has not named this computer yet. */
export const CONNECTOR_PLACEHOLDER = "https://<this Mac's tailnet name>/mcp";
