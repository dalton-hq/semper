// The launcher: start a chat with any agent from one box. Which agents can
// get a message, how the picker finds and orders them, which one it starts
// on, and the "@" that opens it from the text. Pure, apart from the two
// storage helpers at the end.
import { RunTrigger, type Bot, type GetSnapshotResponse } from "../gen/semper/v1/semper_pb";
import { agentLight, agentLightWords, awayWords, isAway } from "./agents";
import { SEMPER_PROVIDER } from "./bots";
import { matchRank } from "./fuzzy";
import type { LightState } from "./lights";
import { allRuns } from "./runs";
import { providerName } from "./proto";
import { everyRow, rowNote, sidebarAgents } from "./sidebar";

export interface LaunchTarget {
  bot: Bot;
  light: LightState;
  /** What the light means, or how many things need you. */
  note: string;
  /** False for agents gone from the provider. A group chat takes a message like an agent (DECISIONS 124). */
  pickable: boolean;
  /** Why it cannot be picked; empty when it can. */
  why: string;
}

function refusal(bot: Bot): string {
  if (bot.gone && bot.provider === SEMPER_PROVIDER) return "Archived, so it cannot get messages.";
  if (bot.gone) return `Removed from ${providerName(bot.provider)}, so it cannot get messages.`;
  if (isAway(bot)) return `${awayWords(bot)}, so it cannot get messages.`;
  return "";
}

/** Every agent, then every group chat, in sidebar order: those that can get a message first, then the ones out of reach and gone agents with the reason. */
export function launchTargets(snap: GetSnapshotResponse): LaunchTarget[] {
  const listed = everyRow(sidebarAgents(snap)).map((a): LaunchTarget => {
    const why = refusal(a.bot);
    return { bot: a.bot, light: a.light, note: rowNote(a), pickable: why === "", why };
  });
  const runs = allRuns(snap);
  const gone = snap.bots
    .filter((b) => b.gone)
    .map((bot): LaunchTarget => {
      const last = runs.find((r) => r.botKey === bot.botKey);
      return { bot, light: agentLight(bot, last), note: agentLightWords(bot, last), pickable: false, why: refusal(bot) };
    });
  return [...listed.filter((t) => t.pickable), ...listed.filter((t) => !t.pickable), ...gone];
}

/** The picker's list for a query: matches only, best first, the ones that cannot be picked last. */
export function rankTargets(targets: readonly LaunchTarget[], query: string): LaunchTarget[] {
  return targets
    .map((t, i) => ({ t, i, rank: matchRank(query, t.bot.name) }))
    .filter((x): x is { t: LaunchTarget; i: number; rank: number } => x.rank !== undefined)
    .sort((a, b) => Number(!a.t.pickable) - Number(!b.t.pickable) || a.rank - b.rank || a.i - b.i)
    .map((x) => x.t);
}

/** The agent of the newest run you started (from Semper or the provider's app). */
export function lastTalkedTo(snap: GetSnapshotResponse): string | undefined {
  return allRuns(snap).find((r) => r.trigger === RunTrigger.USER || r.trigger === RunTrigger.SEMPER)?.botKey;
}

/** Where the launcher starts: the agent you last wrote to here, else the newest run you started, else the first agent. */
export function defaultTarget(
  targets: readonly LaunchTarget[],
  snap: GetSnapshotResponse,
  remembered: string | undefined,
): LaunchTarget | undefined {
  const pick = (key: string | undefined) => (key ? targets.find((t) => t.pickable && t.bot.botKey === key) : undefined);
  return pick(remembered) ?? pick(lastTalkedTo(snap)) ?? targets.find((t) => t.pickable);
}

/** A few agents to start with: the ones you talked to, newest first, then the busiest. */
export function recentTargets(
  targets: readonly LaunchTarget[],
  snap: GetSnapshotResponse,
  remembered: string | undefined,
  n: number,
): LaunchTarget[] {
  const keys: string[] = [];
  const add = (key: string | undefined) => {
    if (key && !keys.includes(key) && targets.some((t) => t.pickable && t.bot.botKey === key)) keys.push(key);
  };
  add(remembered);
  for (const r of allRuns(snap)) if (r.trigger === RunTrigger.USER || r.trigger === RunTrigger.SEMPER) add(r.botKey);
  for (const t of targets) add(t.bot.botKey);
  return keys.slice(0, n).flatMap((k) => targets.filter((t) => t.bot.botKey === k));
}

/** The index of the next agent that can be picked from `from`, by `step`; `from` when there is none. */
export function stepPickable(list: readonly LaunchTarget[], from: number, step: 1 | -1): number {
  for (let i = from + step; i >= 0 && i < list.length; i += step) {
    if (list[i]?.pickable) return i;
  }
  return Math.max(0, Math.min(from, list.length - 1));
}

/** An "@word" being typed right before the caret: where it starts and what follows the @. */
export function mentionAt(text: string, caret: number): { start: number; query: string } | undefined {
  const before = text.slice(0, caret);
  const m = /(^|\s)@([^\s@]*)$/.exec(before);
  if (!m) return undefined;
  return { start: before.length - m[2]!.length - 1, query: m[2]! };
}

/** The text without the "@word" that starts at `start`, keeping one space at most where it was. */
export function dropMention(text: string, start: number): { text: string; caret: number } {
  const rest = text.slice(start);
  const end = start + (rest.search(/\s/) === -1 ? rest.length : rest.search(/\s/));
  let before = text.slice(0, start);
  let after = text.slice(end);
  if (after.startsWith(" ") && (before === "" || before.endsWith(" "))) after = after.slice(1);
  if (before.endsWith(" ") && after === "" && before.trim() === "") before = "";
  return { text: before + after, caret: before.length };
}

/** The launcher's own draft key, apart from each agent's: its text, files and citations. */
export const LAUNCHER_DRAFT = "launcher";

/** The most agents one message can go to from the launcher. */
export const MAX_TARGETS = 10;

/** Adds an agent at the end, once, while there is room. */
export function addTarget(keys: readonly string[], key: string, max = MAX_TARGETS): string[] {
  if (keys.includes(key) || keys.length >= max) return [...keys];
  return [...keys, key];
}

/** Puts another agent in one place; if it was already elsewhere, it moves here. */
export function replaceTarget(keys: readonly string[], index: number, key: string): string[] {
  const out: string[] = [];
  keys.forEach((k, i) => {
    if (i === index) out.push(key);
    else if (k !== key) out.push(k);
  });
  return out;
}

/** Takes one agent out; -1 is the last. */
export function removeTarget(keys: readonly string[], index: number): string[] {
  const at = index < 0 ? keys.length + index : index;
  return keys.filter((_, i) => i !== at);
}

const LAST_AGENT_KEY = "semper.lastAgent";

/** The agent you last wrote to in this browser. */
export function readLastAgent(): string | undefined {
  try {
    return window.localStorage.getItem(LAST_AGENT_KEY) ?? undefined;
  } catch {
    return undefined;
  }
}

export function rememberLastAgent(botKey: string): void {
  try {
    window.localStorage.setItem(LAST_AGENT_KEY, botKey);
  } catch {
    // Storage is blocked: the launcher falls back to the newest run you started.
  }
}

const PICKS_KEY = "semper.launcherPicks";

/** The agents to put back in the launcher's chips once, after Undo on a message to several agents. */
export function rememberPicks(botKeys: readonly string[]): void {
  try {
    window.sessionStorage.setItem(PICKS_KEY, JSON.stringify(botKeys));
  } catch {
    // Storage is blocked: the launcher starts on its suggestion instead.
  }
}

/** The agents to put back, once; undefined when there are none. */
export function takePicks(): string[] | undefined {
  try {
    const raw = window.sessionStorage.getItem(PICKS_KEY);
    window.sessionStorage.removeItem(PICKS_KEY);
    const keys = raw ? (JSON.parse(raw) as unknown) : undefined;
    return Array.isArray(keys) && keys.length > 0 && keys.every((k) => typeof k === "string") ? (keys as string[]) : undefined;
  } catch {
    return undefined;
  }
}
