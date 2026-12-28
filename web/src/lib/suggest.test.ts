import { describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { BotSchema, SuggestAskSchema, SuggestAskState, SuggestionSchema, SuggestionSource, SuggestionState, type Suggestion } from "../gen/semper/v1/semper_pb";
import {
  FORMAT_LINE,
  START_PREFIX,
  SUGGEST_ASK,
  TOOL_LINE,
  agentFor,
  askLine,
  countLine,
  forAnother,
  openSuggestions,
  shownSuggestions,
  sourceWords,
  startText,
  suggestCost,
  suggestPrompt,
  usesSuggestTool,
} from "./suggest";

// The daemon checks a Suggest tasks send holds these words, and reads replies by them:
// they are pinned to the Go package's (internal/suggest, testdata/golden/suggest/words.json).
const words = JSON.parse(readFileSync("../testdata/golden/suggest/words.json", "utf8")) as Record<string, string>;

const at = (min: number) => timestampFromDate(new Date(Date.UTC(2026, 11, 14, 9, min)));

function sug(id: string, botKey: string, min: number, init: Partial<Pick<Suggestion, "state" | "source" | "startedAt">> = {}) {
  return create(SuggestionSchema, { id, botKey, title: id, state: SuggestionState.OPEN, source: SuggestionSource.REPLY, at: at(min), ...init });
}

describe("the words", () => {
  it("are the daemon's", () => {
    expect(SUGGEST_ASK).toBe(words.ask);
    expect(TOOL_LINE).toBe(words.toolLine);
    expect(FORMAT_LINE).toBe(words.formatLine);
    expect(START_PREFIX).toBe(words.startPrefix);
    expect(suggestPrompt("claude-duet")).toBe(words.promptTool);
    expect(suggestPrompt("hermes")).toBe(words.promptFormat);
    expect(startText("Write the post", "The draft is half done")).toBe(words.startExample);
  });

  it("ask an agent that calls Semper for the tool, and the others for lines", () => {
    for (const p of ["grokbot-official", "claude-duet", "openai-dots", "meta-muse", "rakazo", "mcp-agent"]) expect(usesSuggestTool(p)).toBe(true);
    for (const p of ["hermes", "claude"]) expect(usesSuggestTool(p)).toBe(false);
  });

  it("start a task with its title and why", () => {
    expect(startText("Ship it!", "")).toBe("Go ahead with this task: Ship it!");
    expect(startText(" Fix the test ", " It failed twice ")).toBe("Go ahead with this task: Fix the test. It failed twice");
  });
});

describe("agentFor (DECISIONS 307)", () => {
  const bot = (botKey: string, name: string) => create(BotSchema, { botKey, name });
  const bots = [bot("claude-duet:planner", "planner"), bot("openai-dots:travel", "travel"), bot("meta-muse:studio", "Photo Studio"), bot("hermes:writer", "Writer"), bot("mcp-agent:writer", "writer")];
  const task = (forAgent: string) => create(SuggestionSchema, { id: "s", botKey: "claude-duet:planner", title: "t", forAgent });

  it("finds the agent by its name, in any case, or by its id", () => {
    expect(agentFor(task("travel"), bots)?.botKey).toBe("openai-dots:travel");
    expect(agentFor(task(" @Travel "), bots)?.botKey).toBe("openai-dots:travel");
    expect(agentFor(task("photo studio"), bots)?.botKey).toBe("meta-muse:studio");
    expect(agentFor(task("studio"), bots)?.botKey).toBe("meta-muse:studio");
  });

  it("takes its own name for itself, unless another agent goes by it", () => {
    expect(forAnother(task("Planner"), bots)).toBe(false);
    expect(forAnother(task(""), bots)).toBe(false);
    expect(forAnother(task("travel"), bots)).toBe(true);
    expect(forAnother(task("ledger"), bots)).toBe(true);
    expect(forAnother(task("planner"), [...bots, bot("hermes:planner", "planner")])).toBe(true);
  });

  it("guesses nothing: no such agent, two of that name, or the one that suggested it", () => {
    expect(agentFor(task("ledger"), bots)).toBeUndefined();
    expect(agentFor(task("writer"), bots)).toBeUndefined();
    expect(agentFor(task("planner"), bots)).toBeUndefined();
    expect(agentFor(task(""), bots)).toBeUndefined();
  });
});

describe("suggestCost", () => {
  it("says what asking costs before anything goes", () => {
    expect(suggestCost("blog", undefined)).toBe("Asks blog for ideas. Starts one run.");
    expect(suggestCost("scout", "webhook")).toBe("Asks scout for ideas. Starts one run.");
    expect(suggestCost("planner", "pickup")).toBe("Asks planner for ideas. It waits in Semper until planner checks in.");
    expect(suggestCost("dot", "events")).toBe("Asks dot for ideas. Semper wakes it: one run.");
  });
});

describe("the list", () => {
  const list = [
    sug("old", "hermes:blog", 1),
    sug("a", "hermes:blog", 5),
    sug("b", "hermes:blog", 5),
    sug("done", "hermes:blog", 2, { state: SuggestionState.STARTED, startedAt: at(30) }),
    sug("theirs", "hermes:builder", 9),
  ];

  it("shows the newest ask first, each in the agent's order, then what started", () => {
    expect(shownSuggestions(list, ["hermes:blog"]).map((s) => s.id)).toEqual(["a", "b", "old", "done"]);
    expect(openSuggestions(list, ["hermes:blog", "hermes:builder"]).map((s) => s.id)).toEqual(["theirs", "a", "b", "old"]);
  });

  it("says how many stay", () => {
    expect(countLine(1)).toBe("1 suggestion. It stays until you start or dismiss it.");
    expect(countLine(4)).toBe("4 suggestions. Each stays until you start or dismiss it.");
  });

  it("says how Semper knows each", () => {
    expect(sourceWords(sug("x", "k", 1, { source: SuggestionSource.TOOL }))).toBe("Suggested through Semper's tool");
    expect(sourceWords(sug("x", "k", 1))).toBe("Read from its reply");
  });
});

describe("askLine", () => {
  const ask = (state: SuggestAskState) => create(SuggestAskSchema, { botKey: "hermes:blog", state, at: at(1) });
  it("says when the agent answered in its own words, or has not answered yet", () => {
    expect(askLine(ask(SuggestAskState.OWN_WORDS), "blog")).toBe("blog answered in its own words. Read it in the thread.");
    expect(askLine(ask(SuggestAskState.ASKED), "blog")).toBe("Asked blog for ideas. They show here when it answers.");
    expect(askLine(ask(SuggestAskState.READ), "blog")).toBe("");
    expect(askLine(ask(SuggestAskState.NOT_SENT), "blog")).toBe("");
    expect(askLine(undefined, "blog")).toBe("");
  });
});
