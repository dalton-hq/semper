import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { BatchSchema, SendState, type Batch } from "../gen/semper/v1/semper_pb";
import { BotHealth, InterruptKind, MemberState, bot, group, interrupt, run, snapshot, today } from "../test/build";
import { QUICK_SHOWN, defaultGroupName, groupMarkBot, groupStateWords, quickGroups, quickName, sendable, sidebarGroups, skipped, withNote } from "./groups";
import { sidebarAgents } from "./sidebar";

const now = today(9, 0);

describe("sidebarGroups", () => {
  it("lights each group by its most urgent member and sums what needs you", () => {
    const snap = snapshot({
      bots: [bot("blog", BotHealth.WORKING), bot("social", BotHealth.NEEDS_YOU), bot("research", BotHealth.MISSED), bot("triage")],
      interrupts: [
        interrupt("social", { kind: InterruptKind.APPROVAL, created: now }),
        interrupt("social", { kind: InterruptKind.QUESTION, created: now }),
        interrupt("research", { kind: InterruptKind.MISSED_DUTY, created: now }),
      ],
      runs: [run("triage", { opened: now })],
      groups: [
        group("grp_launch", "Launch team", ["blog", "social"]),
        group("grp_ops", "Ops", ["research", "blog"]),
        group("grp_calm", "Calm", ["triage"]),
        group("grp_old", "Old", ["blog"], { archived: true }),
      ],
    });
    const { active, archived } = sidebarGroups(snap, sidebarAgents(snap));
    expect(active.map((g) => [g.group.name, g.light, g.needs, g.count])).toEqual([
      ["Launch team", "needs", 2, 2],
      ["Ops", "missed", 1, 2],
      ["Calm", "ran", 0, 1],
    ]);
    expect(archived.map((g) => g.group.name)).toEqual(["Old"]);
  });

  it("is quiet for a group whose agents Semper does not show", () => {
    const snap = snapshot({ bots: [], groups: [group("grp_x", "Gone", ["oldie"])] });
    expect(sidebarGroups(snap, sidebarAgents(snap)).active[0]?.light).toBe("quiet");
  });
});

describe("who a group send reaches", () => {
  const g = group("grp_1", "Launch team", [
    "blog",
    ["quiet", MemberState.HIDDEN, "Hidden in Grok Bot. It still gets messages."],
    ["oldie", MemberState.GONE, "Removed from Grok Bot."],
    ["builder", MemberState.CANNOT_SEND, "Semper can read builder but cannot message it."],
  ]);

  it("sends to ready and hidden members, and lists the rest with why", () => {
    expect(sendable(g).map((m) => m.botKey)).toEqual(["hermes:blog", "hermes:quiet"]);
    expect(skipped(g).map((m) => [m.botKey, m.why])).toEqual([
      ["hermes:oldie", "Removed from Grok Bot."],
      ["hermes:builder", "Semper can read builder but cannot message it."],
    ]);
  });

  it("puts the group's note above the message, unless it is left out", () => {
    expect(withNote("Answer in one paragraph.", "Draft the changelog.", false)).toBe("Answer in one paragraph.\n\nDraft the changelog.");
    expect(withNote("Answer in one paragraph.", "Draft the changelog.", true)).toBe("Draft the changelog.");
    expect(withNote("  ", "Draft the changelog.", false)).toBe("Draft the changelog.");
  });
});

describe("words", () => {
  it("says how many agents and how many need you", () => {
    expect(groupStateWords(4, 1)).toBe("4 agents, 1 needs you");
    expect(groupStateWords(1, 0)).toBe("1 agent");
    expect(groupStateWords(3, 2)).toBe("3 agents, 2 need you");
  });

  it("names a new group after its agents, within 60 characters", () => {
    expect(defaultGroupName(["blog"])).toBe("blog");
    expect(defaultGroupName(["muninn", "blog", "social"])).toBe("muninn, blog and social");
    expect(defaultGroupName(["muninn", "blog", "social", "research"])).toBe("muninn, blog and 2 more");
    expect(defaultGroupName(["a".repeat(70)]).length).toBeLessThanOrEqual(60);
  });
});

describe("sidebarGroups members", () => {
  it("keeps each saved group's members, for its mark", () => {
    const snap = snapshot({ bots: [bot("blog"), bot("social")], groups: [group("grp_1", "Launch team", ["blog", "social"])] });
    expect(sidebarGroups(snap, sidebarAgents(snap)).active[0]?.members.map((b) => b.name)).toEqual(["blog", "social"]);
  });
});

// Quick groups (DECISIONS 146): a message you sent to several agents at once,
// in the sidebar for a week, then gone on its own unless you save it.
describe("quickGroups", () => {
  const batch = (id: string, keys: string[], at: Date, extra: Partial<Omit<Batch, "$typeName">> = {}): Batch =>
    create(BatchSchema, {
      id,
      text: `Message ${id}\nsecond line`,
      at: timestampFromDate(at),
      sends: keys.map((k) => ({ botKey: `hermes:${k}`, state: SendState.ACCEPTED, batchId: id })),
      ...extra,
    });
  const snap = snapshot({
    bots: [bot("blog", BotHealth.WORKING), bot("social", BotHealth.NEEDS_YOU), bot("research"), bot("triage")],
    interrupts: [interrupt("social", { kind: InterruptKind.APPROVAL, created: now })],
  });
  const day = 24 * 3_600_000;
  const ago = (ms: number) => new Date(now.getTime() - ms);

  it("lists sends to several agents from the last 7 days, newest first, and leaves out saved groups' sends and older ones", () => {
    const list = quickGroups(
      [
        batch("b1", ["blog", "social"], ago(3_600_000)),
        batch("b2", ["research", "triage", "blog"], ago(2 * day)),
        batch("g1", ["blog", "social"], ago(3 * day), { groupId: "grp_1" }),
        batch("one", ["blog"], ago(4 * day)),
        batch("old", ["blog", "social"], ago(7 * day + 1)),
      ],
      sidebarAgents(snap),
      snap.bots,
      now,
    );
    expect(list.map((q) => q.batch.id)).toEqual(["b1", "b2"]);
    const [first, second] = list;
    expect(first?.name).toBe("blog and social");
    expect(first?.text).toBe("Message b1");
    expect(first?.light).toBe("needs");
    expect(first?.needs).toBe(1);
    expect(first?.members.map((b) => b.name)).toEqual(["blog", "social"]);
    expect(second?.name).toBe("research, triage and 1 more");
    expect(second?.light).toBe("working");
  });

  it(`shows at most ${QUICK_SHOWN}`, () => {
    const many = Array.from({ length: 8 }, (_, i) => batch(`b${i}`, ["blog", "social"], ago(i * 60_000)));
    expect(quickGroups(many, sidebarAgents(snap), snap.bots, now)).toHaveLength(QUICK_SHOWN);
  });

  it("names agents Semper no longer lists by their key", () => {
    expect(quickGroups([batch("b1", ["blog", "ghost"], ago(60_000))], sidebarAgents(snap), snap.bots, now)[0]?.name).toBe("blog and ghost");
  });
});

describe("quickName", () => {
  it("names up to two agents, then counts the rest", () => {
    expect(quickName(["blog"])).toBe("blog");
    expect(quickName(["blog", "social"])).toBe("blog and social");
    expect(quickName(["blog", "social", "research"])).toBe("blog, social and 1 more");
    expect(quickName(["a", "b", "c", "d"])).toBe("a, b and 2 more");
  });
});

describe("groupMarkBot", () => {
  it("is a group, so a mark draws its members", () => {
    const b = groupMarkBot("Launch team");
    expect(b.isGroup).toBe(true);
    expect(b.name).toBe("Launch team");
  });
});
