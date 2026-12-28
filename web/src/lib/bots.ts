// Semper's own bots (DECISIONS 339): what the form keeps, and a connector's
// state in words and a light. Pure: the hooks are in lib/data.tsx.
import { BotConnectorState, type BotConnector, type BotModel, type ListSemperBotsResponse, type SemperBot } from "../gen/semper/v1/semper_pb";
import type { LightState } from "./lights";

/** The provider of the bots Semper runs itself. */
export const SEMPER_PROVIDER = "semper";

/** The daemon's limits (internal/bots). It is the judge; these keep the boxes honest. */
export const MAX_BOT_NAME = 60;
/** What Do its job now sends: these words start a run of its job, in its Regular work chat (internal/bots, DoJob). */
export const DO_JOB = "Do your job now.";
export const MAX_BOT_JOB = 8_000;

/** What a bot may use in a day, to pick from. */
export const DAILY_TOKENS = [100_000, 250_000, 500_000, 1_000_000, 2_000_000, 5_000_000] as const;

/** What a person sets on a bot. */
export interface BotDraft {
  name: string;
  job: string;
  /** Empty: the daemon's first choice, or the model on this computer. */
  model: string;
  web: boolean;
  seesBots: boolean;
  connectorIds: string[];
  /** 0: the daemon's default. */
  dailyTokens: number;
}

export const NEW_BOT: BotDraft = { name: "", job: "", model: "", web: false, seesBots: false, connectorIds: [], dailyTokens: 0 };

/** A bot as the form starts from it. A connector that was removed is left out. */
export function draftOf(b: SemperBot, connectors: readonly BotConnector[]): BotDraft {
  const known = new Set(connectors.map((c) => c.id));
  return { name: b.name, job: b.job, model: b.model, web: b.web, seesBots: b.seesBots, connectorIds: b.connectorIds.filter((id) => known.has(id)), dailyTokens: Number(b.dailyTokens) };
}

const COUNT = new Intl.NumberFormat("en-US");

/** "500,000 tokens a day". */
export function dailyWords(tokens: number): string {
  return `${COUNT.format(tokens)} tokens a day`;
}

/** "12,300 of 500,000 tokens today". */
export function todayWords(b: SemperBot): string {
  return `${COUNT.format(b.tokensToday)} of ${COUNT.format(b.dailyTokens)} tokens today`;
}

/** The daily limits to pick from, with the one that is set when it is not among them. */
export function dailyChoices(set: number): number[] {
  const out: number[] = [...DAILY_TOKENS];
  if (set > 0 && !out.includes(set)) out.push(set);
  return out.sort((a, b) => a - b);
}

/** A model's name, for a bot whose model the daemon lists; its id otherwise. */
export function botModelName(id: string, models: readonly BotModel[], local: string): string {
  if (!id) return local;
  return models.find((m) => m.id === id)?.name ?? id;
}

/**
 * Where a bot's note goes, and who else can read it (DECISIONS 393): its
 * lines stand in its chats too, which Ask Semper and some bots read.
 */
export function memoryGoesTo(model: string, setup: Pick<ListSemperBotsResponse, "models" | "model">): string {
  const m = setup.model;
  const to = !m?.where ? "the model you set up for your bots" : m.where === "local" ? m.modelName || "the model on this computer" : m.where === "codex" ? `${m.modelName || "Codex"}, at OpenAI` : `${botModelName(model, setup.models, "Claude")}, at Anthropic`;
  return `It goes to ${to}, in every chat and run. Ask Semper, and bots that may see your other agents, can read it too.`;
}

export function connectorLight(c: BotConnector): LightState {
  switch (c.state) {
    case BotConnectorState.READY:
      return "ran";
    case BotConnectorState.SIGNED_OUT:
      return "needs";
    case BotConnectorState.FAILED:
      return "failed";
    default:
      return "quiet";
  }
}

export function connectorState(c: BotConnector): string {
  switch (c.state) {
    case BotConnectorState.READY:
      return "Ready";
    case BotConnectorState.SIGNED_OUT:
      return "Needs you to sign in";
    case BotConnectorState.FAILED:
      return "Not answering";
    default:
      return "Not checked yet";
  }
}

/** Whether a bot asks before it uses the tool: every one that may change something, or every one when the person said so. */
export function asksFirst(c: BotConnector, reads: boolean): boolean {
  return c.askAll || !reads;
}

/** "4 tools. It asks you before 2 of them." */
export function toolsLine(c: BotConnector): string {
  const n = c.tools.length;
  if (n === 0) return "No tools yet.";
  const ask = c.tools.filter((t) => asksFirst(c, t.reads)).length;
  if (n === 1) return ask === 1 ? "1 tool. It asks you before it uses it." : "1 tool. It only reads, so it does not ask.";
  const tools = `${n} tools.`;
  if (ask === 0) return `${tools} They only read, so it does not ask.`;
  if (ask === n) return `${tools} It asks you before each one.`;
  return `${tools} It asks you before ${ask} of them.`;
}

/** The host in a connector's address: "mcp.example.com". */
export function connectorHost(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
}

/**
 * A sign-in page Semper may open: https, or http on this computer, as the
 * daemon checked it (internal/botconn). Undefined for anything else.
 */
export function signInPage(url: string | undefined): string | undefined {
  if (!url) return undefined;
  try {
    const u = new URL(url);
    if (u.protocol === "https:") return u.href;
    if (u.protocol === "http:" && ["127.0.0.1", "localhost", "[::1]"].includes(u.hostname)) return u.href;
  } catch {
    // Not an address.
  }
  return undefined;
}

/** "triage", "triage and digest", "triage, digest and scout": the bots that use a connector. */
export function usedBy(connectorId: string, bots: readonly SemperBot[]): string[] {
  return bots.filter((b) => !b.archived && b.connectorIds.includes(connectorId)).map((b) => b.name);
}

export function andList(names: readonly string[]): string {
  if (names.length < 2) return names[0] ?? "";
  return `${names.slice(0, -1).join(", ")} and ${names.at(-1)!}`;
}
