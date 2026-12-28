import { describe, expect, it } from "vitest";
import { askPreview } from "./interrupts";
import { agentNow, everyRow, inboxCount, memberWords, rowNote, sidebarAgents } from "./sidebar";
import {
  BotHealth,
  DutyWindowState,
  InterruptKind,
  RunState,
  bot,
  duty,
  interrupt,
  minutesBefore,
  run,
  snapshot,
  today,
  ts,
  windowAt,
} from "../test/build";

const now = today(9, 4);

function names(list: { bot: { name: string } }[]): string[] {
  return list.map((a) => a.bot.name);
}

describe("sidebarAgents", () => {
  const snap = snapshot({
    bots: [
      bot("research", BotHealth.IDLE, { lastActivityAt: ts(today(2, 43)) }),
      bot("triage", BotHealth.IDLE, { lastActivityAt: ts(today(8, 2)) }),
      bot("inbox", BotHealth.WORKING, { lastActivityAt: ts(today(9, 0)) }),
      bot("social", BotHealth.NEEDS_YOU, { lastActivityAt: ts(today(9, 0)) }),
      bot("standup", BotHealth.MISSED, { lastActivityAt: ts(today(8, 20)) }),
      bot("muninn", BotHealth.IDLE, { lastActivityAt: ts(today(8, 30)) }),
      bot("old", BotHealth.IDLE, { gone: true }),
      bot("quiet", BotHealth.IDLE, { hidden: true, lastActivityAt: ts(today(1, 0)) }),
    ],
    runs: [
      run("triage", { opened: today(8, 0), closed: today(8, 2), summary: "Checked alerts, nothing new" }),
      run("inbox", { opened: today(9, 0), state: RunState.RUNNING, summary: "Drafting a reply" }),
      run("research", { opened: today(2, 0), closed: today(2, 43), summary: "Wrote the brief" }),
    ],
    interrupts: [
      interrupt("social", { kind: InterruptKind.APPROVAL, title: "Publish the post?", created: minutesBefore(now, 4) }),
      interrupt("standup", { kind: InterruptKind.MISSED_DUTY, dutyId: "notes", created: minutesBefore(now, 15) }),
      // muninn reads idle, but a question is open: it still needs you.
      interrupt("muninn", { kind: InterruptKind.QUESTION, title: "merge them?", created: minutesBefore(now, 30) }),
      interrupt("muninn", { kind: InterruptKind.FAILED_RUN, title: "the API timed out", created: minutesBefore(now, 20) }),
    ],
    duties: [duty("standup", "notes", "Team notes in Slack", [windowAt(today(8, 34), DutyWindowState.MISSED)])],
  });

  it("puts agents that need you first, then working, then by recent activity", () => {
    expect(names(sidebarAgents(snap).agents)).toEqual(["social", "muninn", "standup", "inbox", "triage", "research"]);
  });

  it("leaves out removed agents and keeps hidden ones apart", () => {
    const { agents, hidden } = sidebarAgents(snap);
    expect(names(agents)).not.toContain("old");
    expect(names(hidden)).toEqual(["quiet"]);
  });

  // The owner (2026-11-16): some "agents" are groups of bots, not bots. A
  // Grok Bot group chat gets its own list (DECISIONS 146).
  it("keeps Grok Bot group chats apart from agents, and hidden ones with the hidden agents", () => {
    const s = snapshot({
      bots: [
        bot("blog", BotHealth.IDLE, { lastActivityAt: ts(today(8, 0)) }),
        bot("social"),
        bot("launch", BotHealth.NEEDS_YOU, { isGroup: true, memberBotKeys: ["hermes:blog", "hermes:social"] }),
        bot("review", BotHealth.IDLE, { isGroup: true, memberBotKeys: ["hermes:blog"], lastActivityAt: ts(today(9, 0)) }),
        bot("attic", BotHealth.IDLE, { isGroup: true, hidden: true }),
        bot("gone-room", BotHealth.IDLE, { isGroup: true, gone: true }),
      ],
    });
    const { agents, chats, hidden } = sidebarAgents(s);
    expect(names(agents)).toEqual(["blog", "social"]);
    expect(names(chats)).toEqual(["launch", "review"]);
    expect(names(hidden)).toEqual(["attic"]);
    // A group chat's mark is its members' marks.
    expect(chats[0]?.members.map((m) => m.name)).toEqual(["blog", "social"]);
  });

  it("counts what needs you and previews the first ask", () => {
    const byName = new Map(sidebarAgents(snap).agents.map((a) => [a.bot.name, a]));
    expect(byName.get("muninn")?.needs).toBe(2);
    expect(byName.get("muninn")?.preview).toBe("Merge them?");
    expect(byName.get("standup")?.preview).toBe("Missed: Team notes in Slack");
    expect(byName.get("social")?.light).toBe("needs");
  });

  it("previews the working run, else the last run, else what the agent does", () => {
    const byName = new Map(sidebarAgents(snap).agents.map((a) => [a.bot.name, a]));
    expect(byName.get("inbox")?.preview).toBe("Drafting a reply");
    expect(byName.get("triage")?.preview).toBe("Checked alerts, nothing new");
    expect(byName.get("triage")?.needs).toBe(0);
    const lone = sidebarAgents(snapshot({ bots: [bot("new", BotHealth.IDLE, { description: "Sorts mail." })] }));
    expect(lone.agents[0]?.preview).toBe("Sorts mail.");
    expect(lone.agents[0]?.lightWords).toBe("has not run yet");
  });
});

describe("a group chat with nothing said yet", () => {
  it("names its members under its name, so the row is never empty", () => {
    const members = ["Blog", "Social", "Triage"].map((n) => bot(n.toLowerCase(), BotHealth.IDLE, { name: n }));
    const weekly = bot("weekly", BotHealth.IDLE, { name: "Weekly", isGroup: true, memberBotKeys: members.map((m) => m.botKey) });
    const rows = sidebarAgents(snapshot({ bots: [...members, weekly] }));
    expect(rows.chats.find((a) => a.bot.name === "Weekly")?.preview).toBe("Blog, Social and Triage");
  });

  it("says how many more past three", () => {
    expect(memberWords([])).toBe("");
    expect(memberWords(["Blog"])).toBe("Blog");
    expect(memberWords(["Blog", "Social"])).toBe("Blog and Social");
    expect(memberWords(["Blog", "Social", "Triage", "Muninn", "Standup"])).toBe("Blog, Social, Triage and 2 more");
  });
});

describe("rowNote", () => {
  it("says what needs you or what the light means, and calls a group chat one", () => {
    const s = snapshot({
      bots: [bot("blog"), bot("launch", BotHealth.IDLE, { isGroup: true }), bot("room", BotHealth.NEEDS_YOU, { isGroup: true })],
      interrupts: [
        interrupt("room", { kind: InterruptKind.QUESTION, title: "which day?", created: minutesBefore(now, 3) }),
        interrupt("room", { kind: InterruptKind.QUESTION, title: "which image?", created: minutesBefore(now, 2) }),
      ],
    });
    const { agents, chats } = sidebarAgents(s);
    const by = new Map([...agents, ...chats].map((a) => [a.bot.name, a]));
    expect(rowNote(by.get("blog")!)).toBe("has not run yet");
    expect(rowNote(by.get("launch")!)).toBe("group chat, has not run yet");
    expect(rowNote(by.get("room")!)).toBe("group chat, 2 need you");
  });
});

describe("askPreview", () => {
  it("says what each kind of item wants", () => {
    const created = minutesBefore(now, 1);
    expect(askPreview(interrupt("a", { kind: InterruptKind.APPROVAL, title: "publish?", created }))).toBe("Publish?");
    expect(askPreview(interrupt("a", { kind: InterruptKind.QUESTION, created }))).toBe("Blocked, and did not say why");
    expect(askPreview(interrupt("a", { kind: InterruptKind.FAILED_RUN, title: "timed out", created }))).toBe("Failed: timed out");
    expect(askPreview(interrupt("a", { kind: InterruptKind.MISSED_DUTY, created }), "Daily post")).toBe("Missed: Daily post");
  });
});

describe("agentNow", () => {
  it("says what the agent asks, what it works on, or what it last did", () => {
    const snap = snapshot({
      bots: [bot("social", BotHealth.NEEDS_YOU), bot("inbox", BotHealth.WORKING), bot("triage"), bot("new", BotHealth.IDLE, { description: "Sorts mail." })],
      runs: [
        run("inbox", { opened: today(9, 0), state: RunState.RUNNING, summary: "Drafting a reply" }),
        run("triage", { opened: today(8, 0), closed: today(8, 2), summary: "Checked alerts" }),
      ],
      interrupts: [
        interrupt("social", { kind: InterruptKind.APPROVAL, title: "Publish the post?", created: minutesBefore(now, 4) }),
        interrupt("social", { kind: InterruptKind.QUESTION, title: "Which image?", created: minutesBefore(now, 2) }),
      ],
    });
    const at = (name: string) => agentNow(snap.bots.find((b) => b.name === name)!, snap, now);
    expect(at("social")).toBe("Publish the post?, and 1 more");
    expect(at("inbox")).toBe("Drafting a reply");
    expect(at("triage")).toBe("Last ran 08:02: Checked alerts");
    expect(at("new")).toBe("Sorts mail.");
  });
});

describe("agents whose platform is not connected (DECISIONS 321)", () => {
  const snap = snapshot({
    bots: [
      bot("blog", BotHealth.NOT_CONNECTED, { description: "You write the blog. Always do this and that." }),
      bot("new", BotHealth.NOT_CONNECTED, { description: "You sort mail." }),
      bot("review", BotHealth.NOT_CONNECTED, { isGroup: true }),
      bot("tucked", BotHealth.NOT_CONNECTED, { hidden: true }),
      bot("social"),
    ],
    runs: [run("blog", { opened: today(8, 0), closed: today(8, 2), summary: "Posted the changelog" })],
    interrupts: [interrupt("blog", { kind: InterruptKind.APPROVAL, title: "Publish it?", created: today(8, 1) })],
  });

  it("are apart from the ones Semper reads, whatever they asked last", () => {
    const s = sidebarAgents(snap);
    expect(names(s.agents)).toEqual(["social"]);
    expect(s.chats).toEqual([]);
    expect(names(s.hidden)).toEqual([]);
    expect(names(s.away).sort()).toEqual(["blog", "new", "review", "tucked"]);
    expect(names(everyRow(s))).toHaveLength(5);
  });

  it("say so, with what they last did and never what they were told to be", () => {
    const by = new Map(sidebarAgents(snap).away.map((a) => [a.bot.name, a]));
    const blog = by.get("blog")!;
    expect([blog.needs, blog.light, blog.preview, rowNote(blog)]).toEqual([0, "quiet", "Posted the changelog", "Semper is not connected to Hermes"]);
    expect(by.get("new")!.preview).toBe("");
    expect(inboxCount(snap)).toBe(0);
  });

  it("the line under the name says it is not live", () => {
    const at = (name: string) => agentNow(snap.bots.find((b) => b.name === name)!, snap, now);
    expect(at("blog")).toBe("Last ran 08:02: Posted the changelog");
    expect(at("new")).toBe("");
  });
});

describe("words the agent has not taken (DECISIONS 328)", () => {
  it("says they wait, never that it works", () => {
    const b = bot("blog", BotHealth.IDLE);
    const snap = snapshot({ bots: [b], runs: [run("blog", { opened: today(9), state: RunState.SENDING, summary: "" }), run("blog", { opened: today(8), summary: "Posted the changelog" })] });
    const row = sidebarAgents(snap).agents[0]!;
    expect([row.light, row.preview, row.lightWords]).toEqual(["quiet", "Your words wait until it checks in.", "has not taken your words yet"]);
    expect(agentNow(b, snap, today(9, 4))).toBe("Your words wait until it checks in.");
  });
});

describe("a run that said nothing", () => {
  it("says how it ended, never the agent's own setup words", () => {
    const line = (state: RunState, extra = {}) =>
      sidebarAgents(
        snapshot({
          bots: [bot("a", BotHealth.IDLE, { description: "You are a helpful agent." })],
          runs: [run("a", { opened: today(8, 0), closed: today(8, 2), state, summary: "", ...extra })],
        }),
      ).agents[0]!.preview;
    expect(line(RunState.FAILED)).toBe("Last run failed");
    expect(line(RunState.SETTLED)).toBe("Last run ended without a report");
    // An agent that never ran says what it is for.
    expect(sidebarAgents(snapshot({ bots: [bot("a", BotHealth.IDLE, { description: "Sorts mail." })] })).agents[0]!.preview).toBe("Sorts mail.");
  });
});
