// Active (DECISIONS 186): the agents and group chats that are working now or
// need you, at the top of the sidebar. One moves there the moment it starts
// and goes back to Favorites, Groups or Agents when it settles. Each is listed
// once. Pure.
import { BotHealth } from "../gen/semper/v1/semper_pb";
import type { FavoriteItem, SavedGroups } from "./favorites";
import { orderSidebar, type SidebarAgent, type SidebarGroups } from "./sidebar";

/** One row of Active: the agent's row as it is, and whether it is starred, so its star stays filled. */
export interface ActiveItem {
  agent: SidebarAgent;
  starred: boolean;
}

/** True while the agent works or needs you: it asks for something, missed a deadline, or has an item in the Inbox. */
export function isActive(a: SidebarAgent): boolean {
  if (a.needs > 0) return true;
  return a.bot.health === BotHealth.WORKING || a.bot.health === BotHealth.NEEDS_YOU || a.bot.health === BotHealth.MISSED;
}

interface Split {
  favorites: FavoriteItem[];
  agents: SidebarGroups;
  saved: SavedGroups;
}

/**
 * Takes the active agents and group chats out of Favorites, Group chats and
 * Agents into Active: needs you first, then working, newest first. Agents
 * hidden in their own app stay hidden unless starred. Saved and quick groups stay
 * under Groups: their members show in Active on their own.
 */
export function sidebarActive(split: Split): Split & { active: ActiveItem[] } {
  const starred = split.favorites.flatMap((f) => (f.kind === "agent" && isActive(f.agent) ? [f.agent] : []));
  const loose = [...split.agents.agents, ...split.agents.chats].filter(isActive);
  const keys = new Set([...starred, ...loose].map((a) => a.bot.botKey));
  const starredKeys = new Set(starred.map((a) => a.bot.botKey));
  const active = orderSidebar([...starred, ...loose]).map((agent) => ({ agent, starred: starredKeys.has(agent.bot.botKey) }));
  const rest = (list: readonly SidebarAgent[]) => list.filter((a) => !keys.has(a.bot.botKey));
  return {
    active,
    favorites: split.favorites.filter((f) => f.kind !== "agent" || !keys.has(f.agent.bot.botKey)),
    agents: { agents: rest(split.agents.agents), chats: rest(split.agents.chats), hidden: split.agents.hidden, away: split.agents.away },
    saved: split.saved,
  };
}
