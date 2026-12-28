// Saved groups (DECISIONS 050): the sidebar's
// rows, who a group send reaches and who it skips, and the words. And quick
// groups (DECISIONS 146): a message sent to several agents at once, listed
// for a week. Pure.
import { create } from "@bufbuild/protobuf";
import { BotSchema, MemberState, type Batch, type Bot, type GetSnapshotResponse, type Group, type GroupMember } from "../gen/semper/v1/semper_pb";
import type { LightState } from "./lights";
import { toDate } from "./proto";
import { everyRow, type SidebarAgent, type SidebarGroups } from "./sidebar";

/** One message reaches at most this many agents, and a group holds at most this many (DECISIONS 050). */
export const MAX_GROUP = 10;

export interface SidebarGroup {
  group: Group;
  /** Its members Semper lists, for its mark. */
  members: Bot[];
  /** Its most urgent member's light. */
  light: LightState;
  /** What needs you, summed over its members. */
  needs: number;
  count: number;
}

// Needs you, then missed, then failed, then working, then the rest.
const URGENCY: LightState[] = ["needs", "missed", "failed", "working", "ran", "quiet"];

function mostUrgent(lights: readonly LightState[]): LightState {
  let best: LightState = "quiet";
  for (const l of lights) if (URGENCY.indexOf(l) < URGENCY.indexOf(best)) best = l;
  return best;
}

/** The sidebar's groups, in the daemon's order (most recently used first), archived ones apart. */
export function sidebarGroups(snap: GetSnapshotResponse, agents: SidebarGroups): { active: SidebarGroup[]; archived: SidebarGroup[] } {
  const byKey = new Map<string, SidebarAgent>(everyRow(agents).map((a) => [a.bot.botKey, a]));
  const rows = snap.groups.map((group): SidebarGroup => {
    const members = group.members.map((m) => byKey.get(m.botKey)).filter((a): a is SidebarAgent => a !== undefined);
    return {
      group,
      members: members.map((a) => a.bot),
      light: mostUrgent(members.map((a) => a.light)),
      needs: members.reduce((n, a) => n + a.needs, 0),
      count: group.members.length,
    };
  });
  return { active: rows.filter((r) => !r.group.archived), archived: rows.filter((r) => r.group.archived) };
}

/** True for a member that gets messages: ready, or hidden in its provider's sidebar. */
export function canGet(m: GroupMember): boolean {
  return m.state === MemberState.READY || m.state === MemberState.HIDDEN;
}

/** Members that get a group's messages: ready ones, and ones hidden in their provider's sidebar. */
export function sendable(g: Pick<Group, "members">): GroupMember[] {
  return g.members.filter(canGet);
}

/** Members a group send skips, each with why. */
export function skipped(g: Pick<Group, "members">): GroupMember[] {
  return g.members.filter((m) => !canGet(m));
}

/** The text each member gets: the group's note above the message, unless it is left out of this send. */
export function withNote(note: string, text: string, leaveOut: boolean): string {
  const n = note.trim();
  return n && !leaveOut ? `${n}\n\n${text}` : text;
}

/** "4 agents, 1 needs you". */
export function groupStateWords(count: number, needs: number): string {
  const agents = count === 1 ? "1 agent" : `${count} agents`;
  if (needs === 0) return agents;
  return `${agents}, ${needs === 1 ? "1 needs you" : `${needs} need you`}`;
}

const MAX_NAME = 60;

/** A new group's name from its agents: "muninn, blog and social", "muninn, blog and 2 more". */
export function defaultGroupName(names: readonly string[]): string {
  let out: string;
  if (names.length <= 1) out = names[0] ?? "";
  else if (names.length <= 3) out = `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
  else out = `${names.slice(0, 2).join(", ")} and ${names.length - 2} more`;
  return out.length > MAX_NAME ? out.slice(0, MAX_NAME).trimEnd() : out;
}

/** How long a quick group stays in the sidebar, and how many show. */
export const QUICK_DAYS = 7;
export const QUICK_SHOWN = 5;

/** A message you sent to several agents at once, as a short-lived group (DECISIONS 146). */
export interface QuickGroup {
  batch: Batch;
  /** "blog, social and 1 more". */
  name: string;
  /** The message's first line. */
  text: string;
  at: Date | undefined;
  /** The agents Semper lists, for its mark. */
  members: Bot[];
  /** Its most urgent agent's light, as for a saved group. */
  light: LightState;
  needs: number;
}

/** "blog", "blog and social", "blog, social and 1 more": up to two names, then a count. */
export function quickName(names: readonly string[]): string {
  if (names.length <= 1) return names[0] ?? "";
  if (names.length === 2) return `${names[0]} and ${names[1]}`;
  return `${names[0]}, ${names[1]} and ${names.length - 2} more`;
}

/**
 * The sidebar's quick groups: messages sent to several agents at once (not
 * to a saved group) in the last week, newest first, at most QUICK_SHOWN.
 * Older ones leave on their own; their page stays at its address.
 */
export function quickGroups(batches: readonly Batch[], agents: SidebarGroups, roster: readonly Bot[], now: Date): QuickGroup[] {
  const rows = new Map<string, SidebarAgent>(everyRow(agents).map((a) => [a.bot.botKey, a]));
  const byKey = new Map(roster.map((b) => [b.botKey, b]));
  const since = now.getTime() - QUICK_DAYS * 24 * 3_600_000;
  const out: QuickGroup[] = [];
  for (const b of batches) {
    const at = toDate(b.at);
    const keys = [...new Set(b.sends.map((s) => s.botKey))];
    if (b.groupId || keys.length < 2 || !at || at.getTime() <= since) continue;
    const listed = keys.map((k) => rows.get(k)).filter((a): a is SidebarAgent => a !== undefined);
    out.push({
      batch: b,
      name: quickName(keys.map((k) => byKey.get(k)?.name || (k.split(":").pop() ?? k))),
      text: b.text.trim().split("\n", 1)[0] ?? "",
      at,
      members: keys.map((k) => byKey.get(k)).filter((x): x is Bot => x !== undefined),
      light: mostUrgent(listed.map((a) => a.light)),
      needs: listed.reduce((n, a) => n + a.needs, 0),
    });
    if (out.length === QUICK_SHOWN) break;
  }
  return out;
}

/** A saved or quick group as a bot for its mark: a group, so AgentMark draws its members. */
export function groupMarkBot(name: string): Bot {
  return create(BotSchema, { name, isGroup: true });
}
