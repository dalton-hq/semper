import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { AnswerRowSchema, BotHealth, RunState } from "../gen/semper/v1/semper_pb";
import { SLASH_WORDS, boxMode, defaultMode, hasSlashWord, modeLine, rowLight, rowLink } from "./ask";

describe("boxMode", () => {
  it("asks Semper with no agent picked, sends with agents, and the slash words choose", () => {
    expect(boxMode("who is stuck?", 0)).toEqual({ mode: "ask", text: "who is stuck?" });
    expect(boxMode("Draft the changelog", 2)).toEqual({ mode: "send", text: "Draft the changelog" });
    expect(boxMode("/ask what needs me", 2)).toEqual({ mode: "ask", text: "what needs me" });
    expect(boxMode("/send Check in", 0)).toEqual({ mode: "send", text: "Check in" });
    expect(boxMode("/SEND  Check in", 1)).toEqual({ mode: "send", text: "Check in" });
    // A word that only starts with the slash word is just text.
    expect(boxMode("/asking for a friend", 1)).toEqual({ mode: "send", text: "/asking for a friend" });
    expect(boxMode("  ", 0)).toEqual({ mode: "ask", text: "" });
  });

  it("pins a note with /note, and a mode the person chose wins over the chips", () => {
    expect(boxMode("/note Freeze deploys", 0)).toEqual({ mode: "note", text: "Freeze deploys" });
    expect(boxMode("Freeze deploys", 2, "note")).toEqual({ mode: "note", text: "Freeze deploys" });
    expect(boxMode("Check in", 0, "everyone")).toEqual({ mode: "everyone", text: "Check in" });
    expect(boxMode("who is stuck?", 3, "ask")).toEqual({ mode: "ask", text: "who is stuck?" });
    // A slash word typed after the choice wins: it is the newest thing the person said.
    expect(boxMode("/ask who is stuck?", 0, "everyone")).toEqual({ mode: "ask", text: "who is stuck?" });
    // Send to everyone comes only from a choice, never from a slash word.
    expect(boxMode("/everyone Check in", 0)).toEqual({ mode: "ask", text: "/everyone Check in" });
  });
});

describe("defaultMode", () => {
  it("is Send with agents picked, else Ask Semper: the modes that need no chip", () => {
    expect(defaultMode(1)).toBe("send");
    expect(defaultMode(3)).toBe("send");
    expect(defaultMode(0)).toBe("ask");
  });
});

describe("slash words", () => {
  it("are listed for the modes that have one, and found only as a whole word at the start", () => {
    expect(SLASH_WORDS).toEqual({ ask: "/ask", send: "/send", note: "/note" });
    expect(hasSlashWord("/note Freeze deploys")).toBe(true);
    expect(hasSlashWord("  /ASK who")).toBe(true);
    expect(hasSlashWord("/asking for a friend")).toBe(false);
    expect(hasSlashWord("say /note")).toBe(false);
  });
});

describe("modeLine", () => {
  it("says which mode Enter uses and how many agents it wakes, before anything is sent", () => {
    expect(modeLine("ask", [], 5_000)).toBe("Semper answers from what it has seen. No agent is woken.");
    expect(modeLine("send", [{ name: "blog", provider: "Grok Bot" }], 5_000)).toBe("Sends to blog in Grok Bot in 5 s. 1 run.");
    expect(modeLine("send", [{ name: "blog", provider: "Grok Bot" }], 0)).toBe("Sends to blog in Grok Bot now. 1 run.");
    expect(modeLine("send", [{ name: "a", provider: "Grok Bot" }, { name: "b", provider: "Hermes" }, { name: "c", provider: "Grok Bot" }], 3_000)).toBe(
      "Sends to 3 agents in 3 s, each on its own. 3 runs.",
    );
    expect(modeLine("send", [], 5_000)).toBe("Pick an agent to send to. Without one, Enter asks Semper.");
  });

  it("promises no run to an agent that only picks words up when it checks in", () => {
    const duet = { name: "duet", provider: "Claude Duet", route: "pickup" };
    const dot = { name: "dot", provider: "OpenAI dots", route: "events" };
    const blog = { name: "blog", provider: "Hermes" };
    expect(modeLine("send", [duet], 5_000)).toBe("Waits in Semper until duet checks in.");
    expect(modeLine("send", [dot], 5_000)).toBe("Waits in Semper. Semper wakes dot to pick it up.");
    expect(modeLine("send", [duet, dot, blog], 5_000)).toBe("Sends to 3 agents in 5 s, each on its own. 2 runs. 1 agent gets it when it checks in.");
    expect(modeLine("send", [duet, { ...duet, name: "muse" }], 5_000)).toBe("Sends to 2 agents in 5 s, each on its own. It waits in Semper until each of them checks in.");
    expect(modeLine("everyone", [], 5_000, { everyone: 9, held: 4 })).toBe("Sends to all 9 agents after a review. 5 runs. 4 agents get it when they check in.");
    expect(modeLine("everyone", [], 5_000, { everyone: 1, held: 1 })).toBe("Sends to your 1 agent after a review. It waits in Semper until it checks in.");
  });

  it("says a note sends nothing now, and who it is for", () => {
    expect(modeLine("note", [], 5_000)).toBe("Pins a note for everyone. Nothing is sent now. Each agent gets it with your next message to it.");
    expect(modeLine("note", [{ name: "blog", provider: "Grok Bot" }, { name: "triage", provider: "Grok Bot" }], 5_000)).toBe(
      "Pins a note for blog and triage. Nothing is sent now. Each agent gets it with your next message to it.",
    );
  });

  it("says how many agents everyone is, and refuses past the cap", () => {
    expect(modeLine("everyone", [], 5_000, { everyone: 9 })).toBe("Sends to all 9 agents after a review. 9 runs.");
    expect(modeLine("everyone", [], 5_000, { everyone: 1 })).toBe("Sends to your 1 agent after a review. 1 run.");
    expect(modeLine("everyone", [], 5_000, { everyone: 14 })).toBe("You have 14 agents. Semper sends to at most 10 at once. Pick 10, or pin a note.");
    expect(modeLine("everyone", [], 5_000, { everyone: 0 })).toBe("None of your agents can get messages now.");
  });
});

describe("answer rows", () => {
  it("draw each row as a light and lead to its run, its agent or what it made", () => {
    const run = create(AnswerRowSchema, { botKey: "hermes:a", runId: "r1", runState: RunState.SUCCEEDED });
    expect(rowLight(run)).toBe("ran");
    expect(rowLight({ ...run, inferred: true })).toBe("quiet");
    expect(rowLight({ ...run, runState: RunState.FAILED })).toBe("failed");
    expect(rowLight({ ...run, runState: RunState.WAITING_HUMAN })).toBe("needs");
    expect(rowLight(create(AnswerRowSchema, { botKey: "hermes:a", interruptId: "i1", health: BotHealth.MISSED }))).toBe("missed");
    expect(rowLight(create(AnswerRowSchema, { botKey: "hermes:a", interruptId: "i1", health: BotHealth.NEEDS_YOU }))).toBe("needs");
    expect(rowLink(run)).toEqual({ kind: "run", runId: "r1" });
    expect(rowLink(create(AnswerRowSchema, { botKey: "hermes:a", url: "https://github.com/x/y/pull/1", runId: "r1" }))).toEqual({
      kind: "url",
      url: "https://github.com/x/y/pull/1",
    });
    expect(rowLink(create(AnswerRowSchema, { botKey: "hermes:a" }))).toEqual({ kind: "agent", botKey: "hermes:a" });
    // Only web links leave the app.
    expect(rowLink(create(AnswerRowSchema, { botKey: "hermes:a", url: "javascript:alert(1)" }))).toEqual({ kind: "agent", botKey: "hermes:a" });
  });
});
