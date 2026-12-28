import { describe, expect, it } from "vitest";
import { BotHealth, InterruptKind, bot, group, interrupt, snapshot, today } from "../test/build";
import { isActive, sidebarActive } from "./active";
import { sidebarFavorites } from "./favorites";
import { sidebarGroups } from "./groups";
import { sidebarAgents } from "./sidebar";

function split(snap: ReturnType<typeof snapshot>) {
  const agents = sidebarAgents(snap);
  return sidebarActive(sidebarFavorites(snap, agents, sidebarGroups(snap, agents)));
}

const activeNames = (s: ReturnType<typeof split>) => s.active.map((a) => a.agent.bot.name);

describe("isActive", () => {
  it("is true while an agent works or needs you, false when it rests", () => {
    const snap = snapshot({
      bots: [
        bot("working", BotHealth.WORKING),
        bot("asks", BotHealth.NEEDS_YOU),
        bot("missed", BotHealth.MISSED),
        bot("idle"),
        bot("unread", BotHealth.DEGRADED),
      ],
    });
    const by = new Map(sidebarAgents(snap).agents.map((a) => [a.bot.name, isActive(a)]));
    expect(Object.fromEntries(by)).toEqual({ working: true, asks: true, missed: true, idle: false, unread: false });
  });

  it("is true for an idle agent with something open in the Inbox", () => {
    const snap = snapshot({
      bots: [bot("blog")],
      interrupts: [interrupt("blog", { kind: InterruptKind.QUESTION, title: "which title?", created: today(7) })],
    });
    expect(isActive(sidebarAgents(snap).agents[0]!)).toBe(true);
  });
});

describe("sidebarActive", () => {
  it("moves working and needs-you agents to Active, needs you first, each listed once", () => {
    const snap = snapshot({
      bots: [bot("blog", BotHealth.WORKING), bot("research"), bot("social", BotHealth.NEEDS_YOU), bot("ops")],
    });
    const s = split(snap);
    expect(activeNames(s)).toEqual(["social", "blog"]);
    expect(s.agents.agents.map((a) => a.bot.name)).toEqual(["ops", "research"]);
  });

  it("takes an active group chat out of Group chats", () => {
    const snap = snapshot({
      bots: [bot("launch", BotHealth.WORKING, { isGroup: true }), bot("review", BotHealth.IDLE, { isGroup: true })],
    });
    const s = split(snap);
    expect(activeNames(s)).toEqual(["launch"]);
    expect(s.agents.chats.map((a) => a.bot.name)).toEqual(["review"]);
  });

  it("takes an active starred agent out of Favorites and keeps its star", () => {
    const snap = snapshot({
      bots: [bot("blog", BotHealth.WORKING), bot("social"), bot("research")],
      groups: [group("grp_1", "Launch team", ["blog", "social"])],
      favorites: ["blog", "group:grp_1", "social"],
    });
    const s = split(snap);
    expect(s.active).toEqual([expect.objectContaining({ starred: true })]);
    expect(activeNames(s)).toEqual(["blog"]);
    expect(s.favorites.map((f) => (f.kind === "agent" ? f.agent.bot.name : `group:${f.group.group.name}`))).toEqual(["group:Launch team", "social"]);
  });

  it("keeps an unstarred active agent's star empty", () => {
    const s = split(snapshot({ bots: [bot("blog", BotHealth.WORKING)] }));
    expect(s.active).toEqual([expect.objectContaining({ starred: false })]);
  });

  it("leaves agents hidden in Grok Bot where they are", () => {
    const snap = snapshot({ bots: [bot("quiet", BotHealth.WORKING, { hidden: true })] });
    const s = split(snap);
    expect(s.active).toEqual([]);
    expect(s.agents.hidden.map((a) => a.bot.name)).toEqual(["quiet"]);
  });

  it("leaves saved groups under Groups: their members show in Active", () => {
    const snap = snapshot({
      bots: [bot("blog", BotHealth.WORKING), bot("social")],
      groups: [group("grp_1", "Launch team", ["blog", "social"])],
    });
    const s = split(snap);
    expect(activeNames(s)).toEqual(["blog"]);
    expect(s.saved.active.map((g) => g.group.name)).toEqual(["Launch team"]);
  });

  it("sends an agent back to its place when it settles", () => {
    const working = split(snapshot({ bots: [bot("blog", BotHealth.WORKING)], favorites: ["blog"] }));
    expect(activeNames(working)).toEqual(["blog"]);
    expect(working.favorites).toEqual([]);
    const done = split(snapshot({ bots: [bot("blog")], favorites: ["blog"] }));
    expect(done.active).toEqual([]);
    expect(done.favorites.map((f) => f.kind)).toEqual(["agent"]);
  });
});
