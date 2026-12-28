// Favorites (DECISIONS 114): agents and saved groups starred to keep them at
// the top of the sidebar, in the order starred. The stars live in the daemon
// (GetSnapshot.favorites), so every app on this Semper shows the same ones.
// Pure.
import type { Favorite, GetSnapshotResponse } from "../gen/semper/v1/semper_pb";
import type { SidebarGroup } from "./groups";
import { everyRow, type SidebarAgent, type SidebarGroups } from "./sidebar";

/** What a star names: one agent or one saved group. */
export type FavoriteTarget = { botKey: string; groupId?: undefined } | { groupId: string; botKey?: undefined };

/** One row of the Favorites section: exactly the row it has in Agents or Groups. */
export type FavoriteItem = { kind: "agent"; agent: SidebarAgent } | { kind: "group"; group: SidebarGroup };

export interface SavedGroups {
  active: readonly SidebarGroup[];
  archived: readonly SidebarGroup[];
}

function same(f: Pick<Favorite, "botKey" | "groupId">, t: FavoriteTarget): boolean {
  return t.botKey !== undefined ? f.botKey === t.botKey : f.groupId === t.groupId;
}

/** True when the agent or group is starred in this snapshot. */
export function isStarred(snap: GetSnapshotResponse | undefined, t: FavoriteTarget): boolean {
  return (snap?.favorites ?? []).some((f) => f.starred && same(f, t));
}

/**
 * The stars after one change, the way the daemon orders them: a new star
 * goes last, a second star keeps its place, an unstarred one leaves.
 */
export function withFavorite(list: readonly Favorite[], f: Favorite): Favorite[] {
  const t: FavoriteTarget = f.botKey ? { botKey: f.botKey } : { groupId: f.groupId };
  const had = list.some((x) => same(x, t));
  if (f.starred) return had ? [...list] : [...list, f];
  return list.filter((x) => !same(x, t));
}

/**
 * Splits the sidebar into Favorites and the rest. A starred agent or group
 * moves to Favorites with its row as it is (light, preview, needs-you
 * count) and is not listed twice. A star whose agent left its provider, or
 * whose group is archived or unknown, is left out until it comes back.
 */
export function sidebarFavorites(
  snap: GetSnapshotResponse,
  agents: SidebarGroups,
  saved: SavedGroups,
): { favorites: FavoriteItem[]; agents: SidebarGroups; saved: SavedGroups } {
  const byKey = new Map<string, SidebarAgent>(everyRow(agents).map((a) => [a.bot.botKey, a]));
  const byGroup = new Map<string, SidebarGroup>(saved.active.map((g) => [g.group.id, g]));
  const favorites: FavoriteItem[] = [];
  const starredAgents = new Set<string>();
  const starredGroups = new Set<string>();
  for (const f of snap.favorites) {
    if (!f.starred) continue;
    if (f.botKey) {
      const a = byKey.get(f.botKey);
      if (a && !starredAgents.has(f.botKey)) {
        starredAgents.add(f.botKey);
        favorites.push({ kind: "agent", agent: a });
      }
    } else if (f.groupId) {
      const g = byGroup.get(f.groupId);
      if (g && !starredGroups.has(f.groupId)) {
        starredGroups.add(f.groupId);
        favorites.push({ kind: "group", group: g });
      }
    }
  }
  return {
    favorites,
    agents: {
      agents: agents.agents.filter((a) => !starredAgents.has(a.bot.botKey)),
      chats: agents.chats.filter((a) => !starredAgents.has(a.bot.botKey)),
      hidden: agents.hidden.filter((a) => !starredAgents.has(a.bot.botKey)),
      away: agents.away.filter((a) => !starredAgents.has(a.bot.botKey)),
    },
    saved: { active: saved.active.filter((g) => !starredGroups.has(g.group.id)), archived: saved.archived },
  };
}

/** "Add blog to favorites", "Remove Launch team from favorites": the star's label. */
export function starLabel(name: string, starred: boolean): string {
  return starred ? `Remove ${name} from favorites` : `Add ${name} to favorites`;
}
