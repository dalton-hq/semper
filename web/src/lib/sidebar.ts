// The sidebar's agents: order, the light, the one-line preview, the count of
// what needs you. And the thread header's "what it is doing now". Pure.
import { BotHealth, type Bot, type GetSnapshotResponse, type Run } from "../gen/semper/v1/semper_pb";
import { WORDS_WAIT, agentLight, agentLightWords, isAway } from "./agents";
import { chatItems, chatsOf, oneThread, type ChatItem } from "./chats";
import { askPreview, capital, waiting } from "./interrupts";
import { membersOf } from "./members";
import type { LightState } from "./lights";
import { toDate } from "./proto";
import { allRuns, isOpen, waitsForAgent } from "./runs";
import { dayClock } from "./time";

export interface SidebarAgent {
  bot: Bot;
  /** A group bot's members, for its mark (DECISIONS 145); empty for an agent. */
  members: Bot[];
  light: LightState;
  /** What the light means, in words. */
  lightWords: string;
  preview: string;
  /** Last activity, for the relative time. */
  when: Date | undefined;
  /** Open items in the Inbox from this agent. */
  needs: number;
  /** Its chats, needs you first (DECISIONS 334); none for an agent with one thread. */
  own?: ChatItem[];
}

export interface SidebarGroups {
  agents: SidebarAgent[];
  /** A platform's own group chats: groups of agents, not agents, in their own list (DECISIONS 146). */
  chats: SidebarAgent[];
  /** Hidden in their own app, agents and group chats: kept, in a collapsed group. */
  hidden: SidebarAgent[];
  /** Agents and group chats whose platform is not connected: history, in a collapsed group (DECISIONS 321). */
  away: SidebarAgent[];
}

/** Every row, wherever it shows. */
export function everyRow(s: SidebarGroups): SidebarAgent[] {
  return [...s.agents, ...s.chats, ...s.hidden, ...s.away];
}

/** No agents yet, before the snapshot. */
export const NO_AGENTS: SidebarGroups = { agents: [], chats: [], hidden: [], away: [] };

/**
 * A row's note in a picker or the jump list: what needs you, else what the
 * light means; a group chat says it is one, so it is not taken for an agent.
 */
export function rowNote(a: SidebarAgent): string {
  const base = a.needs > 0 ? (a.needs === 1 ? "needs you" : `${a.needs} need you`) : a.lightWords;
  return a.bot.isGroup ? `group chat, ${base}` : base;
}

// Needs you first (anything in the Inbox), then agents Semper cannot read, then
// working, then the rest. DESIGN 7.1 orders by recency inside each group.
function rank(a: SidebarAgent): number {
  if (a.needs > 0 || a.bot.health === BotHealth.NEEDS_YOU || a.bot.health === BotHealth.MISSED) return 0;
  if (a.bot.health === BotHealth.DEGRADED) return 1;
  if (a.bot.health === BotHealth.WORKING) return 2;
  return 3;
}

/** Needs you, cannot read, working, then the rest; newest activity first in each; then by name. Returns a new list. */
export function orderSidebar(list: readonly SidebarAgent[]): SidebarAgent[] {
  return [...list].sort((a, b) => {
    const r = rank(a) - rank(b);
    if (r !== 0) return r;
    const ta = a.when?.getTime() ?? 0;
    const tb = b.when?.getTime() ?? 0;
    if (ta !== tb) return tb - ta;
    return a.bot.name.localeCompare(b.bot.name);
  });
}

/** The sidebar from a snapshot: agents, group chats, and the hidden ones apart. Agents removed from the provider are left out. */
/** "blog, social and triage", or "blog, social, triage and 2 more": a group chat's members, for a row with nothing said yet. */
export function memberWords(names: readonly string[]): string {
  if (names.length <= 1) return names[0] ?? "";
  if (names.length <= 3) return `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
  return `${names.slice(0, 3).join(", ")} and ${names.length - 3} more`;
}

export function sidebarAgents(snap: GetSnapshotResponse): SidebarGroups {
  const runs = allRuns(snap);
  const open = waiting(snap);
  const duties = new Map(snap.duties.map((d) => [d.id, d.name]));
  const all = snap.bots
    .filter((b) => !b.gone)
    .map((bot): SidebarAgent => {
      const mine = runs.filter((r) => r.botKey === bot.botKey);
      const last = mine[0];
      const asks = open.filter((i) => i.botKey === bot.botKey);
      const first = asks[0];
      const working = mine.find(isOpen);
      let preview: string;
      if (first) preview = askPreview(first, duties.get(first.dutyId));
      else if (working && waitsForAgent(working)) preview = isAway(bot) ? working.summary : WORDS_WAIT;
      else if (working?.summary) preview = working.summary;
      else if (last?.summary) preview = last.summary;
      else if (last && !isOpen(last)) preview = capital(agentLightWords({ ...bot, health: BotHealth.IDLE }, last));
      else if (isAway(bot)) preview = "";
      else preview = bot.description || (bot.isGroup ? memberWords(membersOf(bot, snap.bots).map((m) => m.name)) : "");
      const activity = toDate(bot.lastActivityAt);
      const lastAt = last ? (toDate(last.lastActivityAt) ?? toDate(last.openedAt)) : undefined;
      const when = activity && lastAt ? (activity > lastAt ? activity : lastAt) : (activity ?? lastAt);
      return {
        bot,
        members: membersOf(bot, snap.bots),
        light: agentLight(bot, last),
        lightWords: agentLightWords(bot, last),
        preview,
        when,
        needs: asks.length,
        own: oneThread(bot, chatsOf(snap, bot.botKey)) ? [] : chatItems(snap, bot),
      };
    });
  const ordered = orderSidebar(all);
  return {
    agents: ordered.filter((a) => !isAway(a.bot) && !a.bot.hidden && !a.bot.isGroup),
    chats: ordered.filter((a) => !isAway(a.bot) && !a.bot.hidden && a.bot.isGroup),
    hidden: ordered.filter((a) => !isAway(a.bot) && a.bot.hidden),
    away: ordered.filter((a) => isAway(a.bot)),
  };
}

/**
 * The line under the agent's name in its thread: what it asks for, what it is
 * working on, or what it last did. Falls back to what it does.
 */
export function agentNow(bot: Bot, snap: GetSnapshotResponse, now: Date): string {
  const asks = waiting(snap).filter((i) => i.botKey === bot.botKey);
  const first = asks[0];
  if (first) {
    const duty = snap.duties.find((d) => d.id === first.dutyId);
    const more = asks.length > 1 ? `, and ${asks.length - 1} more` : "";
    return `${askPreview(first, duty?.name)}${more}`;
  }
  const mine = allRuns(snap).filter((r) => r.botKey === bot.botKey);
  const working = isAway(bot) ? undefined : mine.find(isOpen);
  if (working && waitsForAgent(working)) return WORDS_WAIT;
  if (working) return working.summary || "Working on a run.";
  const last: Run | undefined = mine[0];
  const lastAt = last ? toDate(last.closedAt) ?? toDate(last.openedAt) : undefined;
  if (last && lastAt) return last.summary ? `Last ran ${dayClock(lastAt, now)}: ${last.summary}` : `Last ran ${dayClock(lastAt, now)}.`;
  return isAway(bot) ? "" : bot.description;
}

/** The number of open items, newest snapshot. */
export function inboxCount(snap: GetSnapshotResponse | undefined): number {
  return snap ? waiting(snap).length : 0;
}
