import type { Bot } from "../gen/semper/v1/semper_pb";

/** A group's members, from the roster, in the group's order; none for a bot. */
export function membersOf(bot: Pick<Bot, "isGroup" | "memberBotKeys">, roster: readonly Bot[]): Bot[] {
  if (!bot.isGroup) return [];
  const byKey = new Map(roster.map((b) => [b.botKey, b]));
  return bot.memberBotKeys.map((k) => byKey.get(k)).filter((b): b is Bot => b !== undefined);
}
