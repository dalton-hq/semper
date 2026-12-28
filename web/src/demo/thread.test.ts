import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { GetAgentTokensRequestSchema, SearchThreadRequestSchema, type ThreadHit } from "../gen/semper/v1/semper_pb";
import { demoData } from "./snapshot";
import { hitParts, searchWords } from "./thread";
import { today } from "../test/build";

const marked = (h: ThreadHit) => h.parts.map((p) => (p.match ? `[${p.text}]` : p.text)).join("");

// The demo follows the daemon's rules (internal/engine threadsearch_test.go).
describe("hitParts", () => {
  it("marks every word looked for, the last one by its start", () => {
    const parts = hitParts("Published the launch post on the blog.", searchWords("launch po"));
    expect(parts?.map((p) => (p.match ? `[${p.text}]` : p.text)).join("")).toBe("Published the [launch] [post] on the blog.");
  });

  it("finds nothing when a word is missing", () => {
    expect(hitParts("Published the launch post.", searchWords("launch tweet"))).toBeUndefined();
  });

  it("cuts a long text to the words around the match", () => {
    const text = `${"word ".repeat(40)}needle ${"word ".repeat(40)}`;
    const got = hitParts(text, ["needle"])!.map((p) => p.text).join("");
    expect(got.startsWith("…")).toBe(true);
    expect(got.endsWith("…")).toBe(true);
    expect(got.split(" ").length).toBeLessThan(30);
  });
});

describe("SearchThread and GetAgentTokens on the demo source", () => {
  const data = demoData(today(9, 4), { everyAsk: true });

  it("finds words in one agent's thread, newest first", async () => {
    const res = await data.searchThread(create(SearchThreadRequestSchema, { botKey: "claude:demo-builder", query: "nightly" }));
    expect(res.hits.length).toBeGreaterThan(0);
    expect(res.hits.every((h) => h.runId === "demo-builder-1")).toBe(true);
    expect(marked(res.hits[0]!)).toBe("[Nightly] build passed: 214 tests, no failures.");
    const none = await data.searchThread(create(SearchThreadRequestSchema, { botKey: "claude:demo-builder", query: "  " }));
    expect(none.hits).toEqual([]);
  });

  it("refuses what the daemon refuses", async () => {
    await expect(data.searchThread(create(SearchThreadRequestSchema, { botKey: "nokey", query: "x" }))).rejects.toThrow(/not an agent/);
    await expect(data.searchThread(create(SearchThreadRequestSchema, { botKey: "claude:demo-builder", query: "x", limit: 101 }))).rejects.toThrow(/at most 100/);
  });

  it("sums the tokens an agent's runs reported, and says nothing for one that reported none", async () => {
    const res = await data.getAgentTokens(create(GetAgentTokensRequestSchema, { botKey: "claude:demo-builder" }));
    expect(res.runs7Days).toBe(1);
    expect(res.last7Days?.inputTokens).toBe(17600n);
    const none = await data.getAgentTokens(create(GetAgentTokensRequestSchema, { botKey: "claude:demo-inbox" }));
    expect(none.runs30Days).toBe(0);
    expect(none.last30Days).toBeUndefined();
  });
});
