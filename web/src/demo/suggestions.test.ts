import { describe, expect, it, vi } from "vitest";
import { ConnectError } from "@connectrpc/connect";
import { SuggestAskState, SuggestionSource, SuggestionState } from "../gen/semper/v1/semper_pb";
import { suggestPrompt, startText } from "../lib/suggest";
import { demoData } from "./snapshot";
import { today } from "../test/build";

const now = today(9, 4);
const fast = { acceptDelayMs: 1, replyDelayMs: 5, clock: () => new Date(now.getTime() + 60_000) };
const eventually = (check: () => Promise<void>) => vi.waitFor(check, { timeout: 5_000, interval: 10 });

async function refused(p: Promise<unknown>): Promise<string> {
  try {
    await p;
  } catch (e) {
    return e instanceof ConnectError ? e.rawMessage : String(e);
  }
  return "";
}

describe("Suggested tasks on the demo source", () => {
  it("reads the agent's tasks from its reply, starts one and dismisses another", async () => {
    const data = demoData(now, fast);
    expect((await data.getSnapshot({})).suggestions).toEqual([]);
    await data.sendPrompt({ botKey: "claude:demo-blog", text: suggestPrompt("hermes"), suggest: true, clientRequestId: "s1" });
    await eventually(async () => {
      const snap = await data.getSnapshot({});
      expect(snap.suggestions.map((s) => s.title)).toEqual(["Get the launch post reviewed", "Write the v2 changelog", "Refresh the docs screenshots"]);
      expect(snap.suggestions.every((s) => s.source === SuggestionSource.REPLY && s.state === SuggestionState.OPEN)).toBe(true);
      expect(snap.suggestAsks.map((a) => [a.botKey, a.state, a.found])).toEqual([["claude:demo-blog", SuggestAskState.READ, 3]]);
    });
    const [first, second] = (await data.getSnapshot({})).suggestions;
    await data.sendPrompt({ botKey: "claude:demo-blog", text: startText(first!.title, first!.why), suggestionId: first!.id, clientRequestId: "s2" });
    await eventually(async () => {
      const started = (await data.getSnapshot({})).suggestions.find((s) => s.id === first!.id);
      expect(started?.state).toBe(SuggestionState.STARTED);
      expect(started?.startRunId).not.toBe("");
    });
    expect(await refused(data.sendPrompt({ botKey: "claude:demo-blog", text: "again", suggestionId: first!.id, clientRequestId: "s3" }))).toBe(
      "This suggestion was started already.",
    );
    await data.dismissSuggestion({ suggestionId: second!.id });
    expect((await data.getSnapshot({})).suggestions.map((s) => s.id)).not.toContain(second!.id);
    expect(await refused(data.dismissSuggestion({ suggestionId: second!.id }))).toBe("This suggestion was dismissed already.");
  });

  it("says when an agent answered in its own words", async () => {
    const data = demoData(now, fast);
    await data.sendPrompt({ botKey: "hermes:demo-muninn", text: suggestPrompt("hermes"), suggest: true, clientRequestId: "s1" });
    await eventually(async () => {
      expect((await data.getSnapshot({})).suggestAsks.map((a) => a.state)).toEqual([SuggestAskState.OWN_WORDS]);
    });
  });

  it("refuses the words of another kind of agent", async () => {
    const data = demoData(now, fast);
    expect(await refused(data.sendPrompt({ botKey: "claude:demo-blog", text: suggestPrompt("claude-duet"), suggest: true, clientRequestId: "s1" }))).toBe(
      "This message does not ask for suggestions the way this agent answers. Use Suggest tasks.",
    );
  });

  it("starts plain Vite with scout's two, sent through the tool", async () => {
    const snap = await demoData(now, { everyAsk: true }).getSnapshot({});
    expect(snap.suggestions.map((s) => [s.botKey, s.source])).toEqual([
      ["grokbot-official:scout", SuggestionSource.TOOL],
      ["grokbot-official:scout", SuggestionSource.TOOL],
    ]);
  });
});
