import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { FavoriteSchema } from "../gen/semper/v1/semper_pb";
import { BotHealth, InterruptKind, bot, group, interrupt, run, snapshot, today } from "../test/build";
import { isStarred, sidebarFavorites, withFavorite } from "./favorites";
import { sidebarGroups } from "./groups";
import { sidebarAgents } from "./sidebar";

function split(snap: ReturnType<typeof snapshot>) {
  const agents = sidebarAgents(snap);
  return sidebarFavorites(snap, agents, sidebarGroups(snap, agents));
}

const names = (s: ReturnType<typeof split>) =>
  s.favorites.map((f) => (f.kind === "agent" ? f.agent.bot.name : `group:${f.group.group.name}`));

describe("sidebarFavorites", () => {
  it("lists stars in the order starred, agents and groups together, each once", () => {
    const snap = snapshot({
      bots: [bot("blog"), bot("research"), bot("social"), bot("quiet", BotHealth.IDLE, { hidden: true })],
      groups: [group("grp_1", "Launch team", ["blog", "social"]), group("grp_2", "Writers", ["blog"])],
      favorites: ["social", "group:grp_1", "quiet"],
    });
    const s = split(snap);
    expect(names(s)).toEqual(["social", "group:Launch team", "quiet"]);
    // Not listed twice: the starred leave Agents, Hidden and Groups.
    expect(s.agents.agents.map((a) => a.bot.name)).toEqual(["blog", "research"]);
    expect(s.agents.hidden).toEqual([]);
    expect(s.saved.active.map((g) => g.group.name)).toEqual(["Writers"]);
  });

  it("moves a starred group chat to Favorites and out of Group chats (DECISIONS 146)", () => {
    const snap = snapshot({
      bots: [bot("blog"), bot("launch", BotHealth.IDLE, { isGroup: true }), bot("review", BotHealth.IDLE, { isGroup: true })],
      favorites: ["launch"],
    });
    const s = split(snap);
    expect(names(s)).toEqual(["launch"]);
    expect(s.agents.chats.map((a) => a.bot.name)).toEqual(["review"]);
    expect(s.agents.agents.map((a) => a.bot.name)).toEqual(["blog"]);
  });

  it("keeps a starred agent's light, preview and needs-you count as in Agents", () => {
    const snap = snapshot({
      bots: [bot("blog", BotHealth.NEEDS_YOU), bot("research")],
      runs: [run("blog", { opened: today(6), summary: "Drafted the post" })],
      interrupts: [interrupt("blog", { kind: InterruptKind.QUESTION, title: "which title?", created: today(7) })],
      favorites: ["blog"],
    });
    const before = sidebarAgents(snap).agents.find((a) => a.bot.name === "blog");
    const f = split(snap).favorites[0];
    expect(f?.kind).toBe("agent");
    if (f?.kind !== "agent") return;
    expect(f.agent).toEqual(before);
    expect(f.agent.needs).toBe(1);
    expect(f.agent.preview).toBe("Which title?");
  });

  it("leaves out a gone agent and an archived group, and shows them again when they come back", () => {
    const gone = snapshot({
      bots: [bot("blog", BotHealth.IDLE, { gone: true }), bot("research")],
      groups: [group("grp_1", "Launch team", ["research"], { archived: true })],
      favorites: ["blog", "group:grp_1", "research"],
    });
    const s = split(gone);
    expect(names(s)).toEqual(["research"]);
    expect(s.saved.archived.map((g) => g.group.name)).toEqual(["Launch team"]);
    const back = snapshot({
      bots: [bot("blog"), bot("research")],
      groups: [group("grp_1", "Launch team", ["research"])],
      favorites: ["blog", "group:grp_1", "research"],
    });
    expect(names(split(back))).toEqual(["blog", "group:Launch team", "research"]);
  });

  it("drops a star whose agent or group Semper does not have", () => {
    const snap = snapshot({ bots: [bot("blog")], favorites: ["nobody", "group:grp_none", "blog"] });
    expect(names(split(snap))).toEqual(["blog"]);
  });

  it("is empty with no stars, and leaves the rest as it was", () => {
    const snap = snapshot({ bots: [bot("blog")], groups: [group("grp_1", "Launch team", ["blog"])] });
    const s = split(snap);
    expect(s.favorites).toEqual([]);
    expect(s.agents.agents.map((a) => a.bot.name)).toEqual(["blog"]);
    expect(s.saved.active).toHaveLength(1);
  });
});

describe("isStarred and withFavorite", () => {
  const snap = snapshot({ bots: [bot("blog"), bot("research")], favorites: ["blog", "group:grp_1"] });

  it("says whether an agent or a group is starred", () => {
    expect(isStarred(snap, { botKey: "hermes:blog" })).toBe(true);
    expect(isStarred(snap, { botKey: "hermes:research" })).toBe(false);
    expect(isStarred(snap, { groupId: "grp_1" })).toBe(true);
    expect(isStarred(undefined, { groupId: "grp_1" })).toBe(false);
  });

  it("puts a new star last and takes an unstarred one out", () => {
    const starred = withFavorite(snap.favorites, create(FavoriteSchema, { botKey: "hermes:research", starred: true }));
    expect(starred.map((f) => f.botKey || f.groupId)).toEqual(["hermes:blog", "grp_1", "hermes:research"]);
    const again = withFavorite(starred, create(FavoriteSchema, { botKey: "hermes:blog", starred: true }));
    expect(again.map((f) => f.botKey || f.groupId)).toEqual(["hermes:blog", "grp_1", "hermes:research"]);
    const off = withFavorite(starred, create(FavoriteSchema, { groupId: "grp_1", starred: false }));
    expect(off.map((f) => f.botKey || f.groupId)).toEqual(["hermes:blog", "hermes:research"]);
  });
});
