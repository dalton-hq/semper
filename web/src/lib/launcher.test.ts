import { describe, expect, it } from "vitest";
import { RunTrigger, type Run } from "../gen/semper/v1/semper_pb";
import { MAX_TARGETS, addTarget, removeTarget, replaceTarget, defaultTarget, dropMention, lastTalkedTo, launchTargets, mentionAt, rankTargets, recentTargets, stepPickable } from "./launcher";
import { BotHealth, InterruptKind, bot, interrupt, run, snapshot, today } from "../test/build";

function mine(r: Run): Run {
  r.trigger = RunTrigger.USER;
  return r;
}

const snap = snapshot({
  bots: [
    bot("muninn", BotHealth.NEEDS_YOU),
    bot("blog"),
    bot("research"),
    bot("ops-team", BotHealth.IDLE, { isGroup: true }),
    bot("oldie", BotHealth.IDLE, { gone: true }),
    bot("quiet", BotHealth.IDLE, { hidden: true }),
  ],
  runs: [
    mine(run("blog", { opened: today(7, 0), closed: today(7, 5) })),
    mine(run("research", { opened: today(8, 0), closed: today(8, 30) })),
    run("muninn", { opened: today(8, 50), closed: today(8, 55) }),
  ],
  interrupts: [interrupt("muninn", { kind: InterruptKind.QUESTION, created: today(8, 55), runId: "x" })],
});

describe("launchTargets", () => {
  it("lists agents, then group chats, that can get messages first, then gone agents with the reason", () => {
    const t = launchTargets(snap);
    expect(t.map((x) => x.bot.name)).toEqual(["muninn", "research", "blog", "ops-team", "quiet", "oldie"]);
    // A platform's group chat takes a message like an agent (DECISIONS 124).
    expect(t.filter((x) => x.pickable).map((x) => x.bot.name)).toEqual(["muninn", "research", "blog", "ops-team", "quiet"]);
    expect(t.find((x) => x.bot.name === "ops-team")?.why).toBe("");
    expect(t.find((x) => x.bot.name === "oldie")?.why).toBe("Removed from Hermes, so it cannot get messages.");
    expect(t.find((x) => x.bot.name === "muninn")?.note).toBe("needs you");
    // It says it is a group chat, so it is not taken for an agent (DECISIONS 146).
    expect(t.find((x) => x.bot.name === "ops-team")?.note).toBe("group chat, has not run yet");
  });
});

describe("rankTargets", () => {
  it("finds agents by letters in order", () => {
    const t = launchTargets(snap);
    expect(rankTargets(t, "mnn").map((x) => x.bot.name)).toEqual(["muninn"]);
    expect(rankTargets(t, "").map((x) => x.bot.name)).toEqual(t.map((x) => x.bot.name));
    expect(rankTargets(t, "zzz")).toEqual([]);
  });

  it("puts a name that starts with the query first, then a word in it, then one that contains it", () => {
    const s = snapshot({ bots: [bot("news"), bot("dashboard-sync"), bot("standup")] });
    expect(rankTargets(launchTargets(s), "s").map((x) => x.bot.name)).toEqual(["standup", "dashboard-sync", "news"]);
  });

  it("keeps agents that cannot be picked after the ones that can", () => {
    expect(rankTargets(launchTargets(snap), "o").map((x) => x.bot.name)).toEqual(["ops-team", "blog", "oldie"]);
  });
});

describe("defaultTarget", () => {
  it("is the agent you talked to last on this browser", () => {
    expect(defaultTarget(launchTargets(snap), snap, "hermes:blog")?.bot.name).toBe("blog");
  });

  it("is otherwise the agent of the newest run you started", () => {
    expect(lastTalkedTo(snap)).toBe("hermes:research");
    expect(defaultTarget(launchTargets(snap), snap, undefined)?.bot.name).toBe("research");
  });

  it("defaults to a group chat you talked to, never to a gone agent, and falls back to the first agent", () => {
    expect(defaultTarget(launchTargets(snap), snap, "hermes:ops-team")?.bot.name).toBe("ops-team");
    expect(defaultTarget(launchTargets(snap), snap, "hermes:oldie")?.bot.name).toBe("research");
    const fresh = snapshot({ bots: [bot("a"), bot("b")] });
    expect(defaultTarget(launchTargets(fresh), fresh, "hermes:gone")?.bot.name).toBe("a");
    expect(defaultTarget([], fresh, undefined)).toBeUndefined();
  });
});

describe("recentTargets", () => {
  it("lists the agents you talked to, newest first, filled with recent activity", () => {
    expect(recentTargets(launchTargets(snap), snap, "hermes:blog", 3).map((x) => x.bot.name)).toEqual(["blog", "research", "muninn"]);
  });
});

describe("mentionAt and dropMention", () => {
  it("finds an @ at the start of a word before the caret", () => {
    expect(mentionAt("@", 1)).toEqual({ start: 0, query: "" });
    expect(mentionAt("ask @mun", 8)).toEqual({ start: 4, query: "mun" });
    expect(mentionAt("ask @mun please", 8)).toEqual({ start: 4, query: "mun" });
  });

  it("ignores emails, finished words and an @ after the caret", () => {
    expect(mentionAt("me@example.com", 14)).toBeUndefined();
    expect(mentionAt("@mun please", 11)).toBeUndefined();
    expect(mentionAt("hello @x", 3)).toBeUndefined();
  });

  it("takes the @word out and leaves one space at most", () => {
    expect(dropMention("ask @mun please", 4)).toEqual({ text: "ask please", caret: 4 });
    expect(dropMention("@mun ", 0)).toEqual({ text: "", caret: 0 });
    expect(dropMention("write it @bl", 9)).toEqual({ text: "write it ", caret: 9 });
  });
});

describe("stepPickable", () => {
  it("moves to the next agent that can be picked, and stays put at the ends", () => {
    const t = launchTargets(snap); // five can be picked, then oldie
    expect(stepPickable(t, 2, 1)).toBe(3);
    expect(stepPickable(t, 4, 1)).toBe(4);
    expect(stepPickable(t, 0, -1)).toBe(0);
    expect(stepPickable(t, -1, 1)).toBe(0);
  });
});

describe("the target list", () => {
  it("adds an agent once, up to ten", () => {
    expect(MAX_TARGETS).toBe(10);
    expect(addTarget(["a"], "b")).toEqual(["a", "b"]);
    expect(addTarget(["a", "b"], "a")).toEqual(["a", "b"]);
    const ten = Array.from({ length: 10 }, (_, i) => `k${i}`);
    expect(addTarget(ten, "k10")).toEqual(ten);
  });

  it("replaces one agent, without making a duplicate", () => {
    expect(replaceTarget(["a", "b", "c"], 1, "x")).toEqual(["a", "x", "c"]);
    expect(replaceTarget(["a", "b", "c"], 1, "c")).toEqual(["a", "c"]);
    expect(replaceTarget(["a"], 0, "a")).toEqual(["a"]);
  });

  it("removes one agent, or the last one", () => {
    expect(removeTarget(["a", "b", "c"], 1)).toEqual(["a", "c"]);
    expect(removeTarget(["a", "b"], -1)).toEqual(["a"]);
    expect(removeTarget([], -1)).toEqual([]);
  });
});

describe("an agent whose platform is not connected (DECISIONS 321)", () => {
  const s = snapshot({
    bots: [bot("blog", BotHealth.NOT_CONNECTED), bot("social"), bot("old", BotHealth.IDLE, { gone: true, provider: "claude" })],
    runs: [mine(run("blog", { opened: today(8, 0), closed: today(8, 5) }))],
  });
  const t = launchTargets(s);

  it("cannot be picked, and says why", () => {
    expect(t.map((x) => [x.bot.name, x.pickable, x.why])).toEqual([
      ["social", true, ""],
      ["blog", false, "Semper is not connected to Hermes, so it cannot get messages."],
      ["old", false, "Removed from Claude, so it cannot get messages."],
    ]);
  });

  it("is never where a new chat starts, though you wrote to it last", () => {
    expect(defaultTarget(t, s, "hermes:blog")?.bot.name).toBe("social");
    expect(recentTargets(t, s, "hermes:blog", 3).map((x) => x.bot.name)).toEqual(["social"]);
  });
});
