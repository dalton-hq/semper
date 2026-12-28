import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { BotConnectorSchema, BotConnectorState, SemperBotSchema } from "../gen/semper/v1/semper_pb";
import { andList, connectorHost, connectorLight, connectorState, dailyChoices, draftOf, signInPage, toolsLine } from "./bots";

const conn = (reads: boolean[], askAll = false, state = BotConnectorState.READY) =>
  create(BotConnectorSchema, { id: "c1", name: "Tracker", state, askAll, tools: reads.map((r, i) => ({ name: `t${i}`, reads: r })) });

describe("a connector in words (DECISIONS 341)", () => {
  it("counts its tools and how many ask first", () => {
    expect(toolsLine(conn([]))).toBe("No tools yet.");
    expect(toolsLine(conn([true]))).toBe("1 tool. It only reads, so it does not ask.");
    expect(toolsLine(conn([false]))).toBe("1 tool. It asks you before it uses it.");
    expect(toolsLine(conn([true, true]))).toBe("2 tools. They only read, so it does not ask.");
    expect(toolsLine(conn([true, false, false]))).toBe("3 tools. It asks you before 2 of them.");
    expect(toolsLine(conn([false, false]))).toBe("2 tools. It asks you before each one.");
    expect(toolsLine(conn([true, true], true))).toBe("2 tools. It asks you before each one.");
  });

  it("has a light and words for each state", () => {
    const states = [BotConnectorState.READY, BotConnectorState.SIGNED_OUT, BotConnectorState.FAILED, BotConnectorState.UNSPECIFIED];
    expect(states.map((s) => connectorLight(conn([], false, s)))).toEqual(["ran", "needs", "failed", "quiet"]);
    expect(states.map((s) => connectorState(conn([], false, s)))).toEqual(["Ready", "Needs you to sign in", "Not answering", "Not checked yet"]);
  });

  it("shows only the host of its address", () => {
    expect(connectorHost("https://mcp.example.com/mcp/v1")).toBe("mcp.example.com");
    expect(connectorHost("not an address")).toBe("not an address");
  });
});

describe("a sign-in page", () => {
  it("opens over https, or http on this computer, and nothing else", () => {
    expect(signInPage("https://sign-in.example.com/authorize?state=x")).toBe("https://sign-in.example.com/authorize?state=x");
    expect(signInPage("http://127.0.0.1:9999/authorize")).toBe("http://127.0.0.1:9999/authorize");
    for (const bad of [undefined, "", "javascript:alert(1)", "http://example.com/", "file:///etc/hosts", "data:text/html,x", "nonsense"]) {
      expect(signInPage(bad)).toBeUndefined();
    }
  });
});

describe("a bot's settings", () => {
  it("leave out a connector that is gone", () => {
    const b = create(SemperBotSchema, { name: "triage", job: "Read.", connectorIds: ["c1", "gone"], dailyTokens: 250_000n });
    expect(draftOf(b, [conn([true])])).toMatchObject({ connectorIds: ["c1"], dailyTokens: 250_000 });
  });

  it("keep a daily limit that is not one of the choices", () => {
    expect(dailyChoices(500_000)).toHaveLength(6);
    expect(dailyChoices(750_000)).toEqual([100_000, 250_000, 500_000, 750_000, 1_000_000, 2_000_000, 5_000_000]);
  });

  it("list names the way people do", () => {
    expect([andList([]), andList(["a"]), andList(["a", "b"]), andList(["a", "b", "c"])]).toEqual(["", "a", "a and b", "a, b and c"]);
  });
});
