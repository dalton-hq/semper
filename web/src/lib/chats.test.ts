import { describe, expect, it } from "vitest";
import { ChatKind } from "../gen/semper/v1/semper_pb";
import { BotHealth, InterruptKind, RunState, bot, chat, interrupt, run, snapshot, today, yesterday } from "../test/build";
import { boxKeyOf, cannotWrite, chatItems, chatRuns, chatTitle, foldedChats, nameOfChat, newWorkLine, ownAccount } from "./chats";

const b = bot("planner", BotHealth.IDLE);

describe("an agent's chats (DECISIONS 334)", () => {
  it("puts the one that needs you first, then the ones at work, then the newest", () => {
    const snap = snapshot({
      bots: [b],
      chats: [
        chat("planner", "old", "Old notes", { run: run("planner", { opened: yesterday(9) }) }),
        chat("planner", "new", "Morning brief", { run: run("planner", { opened: today(9), summary: "Your brief is ready" }) }),
        chat("planner", "work", "Draft the agenda", { run: run("planner", { opened: today(7), state: RunState.RUNNING, summary: "Drafting" }) }),
        chat("planner", "asks", "Move a meeting", { run: run("planner", { id: "r-asks", opened: today(6), state: RunState.WAITING_HUMAN }) }),
      ],
      interrupts: [interrupt("planner", { kind: InterruptKind.QUESTION, title: "which one should I move?", created: today(6), runId: "r-asks", chatId: "asks" })],
    });
    const items = chatItems(snap, b);
    expect(items.map((c) => c.chat.id)).toEqual(["asks", "work", "new", "old"]);
    expect(items.map((c) => c.light)).toEqual(["needs", "working", "ran", "ran"]);
    expect(items[0]!.line).toBe("Which one should I move?");
    expect(items[2]!.line).toBe("Your brief is ready");
  });

  it("says nothing waits in a chat whose question is answered or set aside", () => {
    const snap = snapshot({ bots: [b], chats: [chat("planner", "a", "A", { run: run("planner", { opened: today(6), state: RunState.WAITING_HUMAN, summary: "Asked about the date" }) })] });
    expect(chatItems(snap, b)[0]).toMatchObject({ light: "quiet", needs: 0, line: "Asked about the date" });
  });

  it("does not show an agent Semper no longer reads as working", () => {
    const gone = bot("planner", BotHealth.NOT_CONNECTED);
    const snap = snapshot({ bots: [gone], chats: [chat("planner", "a", "A", { run: run("planner", { opened: today(6), state: RunState.RUNNING }) })] });
    expect(chatItems(snap, gone)[0]!.light).toBe("quiet");
  });

  it("does not say a chat's title twice: not for its question, nor for its check-in", () => {
    const work = chat("planner", "a", "Plan the trip", { run: run("planner", { opened: today(6), state: RunState.RUNNING, summary: "Checked in: Plan the trip" }) });
    expect(chatItems(snapshot({ bots: [b], chats: [work] }), b)[0]!.line).toBe("Working on it.");
    const asks = chat("planner", "q", "Ship it?", { run: run("planner", { id: "r-q", opened: today(6), state: RunState.WAITING_HUMAN }) });
    const it = interrupt("planner", { kind: InterruptKind.QUESTION, title: "Ship it?", created: today(6), runId: "r-q", chatId: "q" });
    expect(chatItems(snapshot({ bots: [b], chats: [asks], interrupts: [it] }), b)[0]!.line).toBe("Waits for your answer.");
  });

  it("says your words wait in the chat you wrote in", () => {
    const snap = snapshot({ bots: [b], chats: [chat("planner", "a", "A", { run: run("planner", { opened: today(6), state: RunState.SENDING }) })] });
    expect(chatItems(snap, b)[0]).toMatchObject({ light: "quiet", line: "Your words wait until it checks in here." });
  });

  it("names a chat by its title, else by what it is", () => {
    expect(chatTitle({ title: " Morning brief ", kind: ChatKind.CHAT })).toBe("Morning brief");
    expect(chatTitle({ title: "", kind: ChatKind.CHAT })).toBe("Untitled chat");
    expect(chatTitle({ title: "", kind: ChatKind.JOB })).toBe("A scheduled job");
  });

  it("finds a chat's name for a match in search, and says when it is an older one", () => {
    const snap = snapshot({ bots: [b], chats: [chat("planner", "a", "Morning brief", {})] });
    expect(nameOfChat(snap, b.botKey, "a")).toBe("Morning brief");
    expect(nameOfChat(snap, b.botKey, "")).toBe("Other");
    expect(nameOfChat(snap, b.botKey, "z")).toBe("An older chat");
  });

  it("folds a long list in the sidebar, and keeps the chat on screen", () => {
    const snap = snapshot({ bots: [b], chats: ["a", "b", "c", "d", "e", "f", "g"].map((id, i) => chat("planner", id, id, { run: run("planner", { opened: today(20 - i) }) })) });
    const all = chatItems(snap, b);
    expect(foldedChats(all, undefined).map((c) => c.chat.id)).toEqual(["a", "b", "c", "d"]);
    expect(foldedChats(all, "f").map((c) => c.chat.id)).toEqual(["a", "b", "c", "d", "f"]);
    // One more than fits is shown: a "Show 1 more" would take its room.
    expect(foldedChats(all.slice(0, 5), undefined)).toHaveLength(5);
  });

  it("counts a job's runs, and not a conversation's", () => {
    expect(chatRuns({ kind: ChatKind.JOB, runCount: 63 })).toBe("63 runs");
    expect(chatRuns({ kind: ChatKind.JOB, runCount: 1 })).toBe("1 run");
    expect(chatRuns({ kind: ChatKind.CHAT, runCount: 5 })).toBe("");
  });

  it("keeps a draft per chat, and the agent's own under the agent", () => {
    expect(boxKeyOf("claude-duet:planner", "k7m2p4")).toBe("claude-duet:planner#k7m2p4");
    expect(boxKeyOf("claude-duet:planner", "")).toBe("claude-duet:planner");
    expect(boxKeyOf("claude-duet:planner", undefined)).toBe("claude-duet:planner");
  });

  it("says whose account a reported chat is, and nothing over one Semper reads in full", () => {
    expect(ownAccount({ name: "planner", provider: "claude-duet" })).toBe("This is planner's own account. The word-for-word chat stays in Claude Duet.");
    expect(ownAccount({ name: "ops", provider: "mcp-agent" })).toBe("This is ops's own account. The word-for-word chat stays in its own app.");
    expect(ownAccount({ name: "hermes", provider: "hermes" })).toBe("");
  });

  it("says why a chat has no box, and where words from the agent's page go", () => {
    expect(cannotWrite({ kind: ChatKind.JOB }, { name: "hermes", provider: "hermes" })).toContain("runs on its schedule");
    expect(cannotWrite({ kind: ChatKind.CHAT }, { name: "hermes", provider: "hermes" })).toBe("Hermes takes messages for this chat only where it started.");
    expect(newWorkLine({ provider: "hermes" })).toBe("Goes to its chat with Semper.");
    expect(newWorkLine({ provider: "semper" })).toBe("Starts a new chat.");
    expect(newWorkLine({ provider: "claude-duet" })).toBeUndefined();
  });
});
