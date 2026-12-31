import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { BotSchema } from "../gen/semper/v1/semper_pb";
import vectors from "../../../testdata/deeplinks/grokbot.json";
import { MAX_LINK_TEXT } from "./deeplinks";
import {
  DEEP_LINK_MAX,
  LIMITS_NOTE,
  OFFICIAL_PROVIDER,
  OFFICIAL_STEPS,
  checkedIn,
  composerLine,
  deepLink,
  heldLine,
  isReported,
  officialLine,
} from "./official";

const at = (iso: string) => timestampFromDate(new Date(iso));

describe("official mode helpers", () => {
  it("knows an agent that reports to Semper by its provider", () => {
    expect(isReported(OFFICIAL_PROVIDER)).toBe(true);
    expect(isReported("grokbot")).toBe(false);
    expect(isReported("")).toBe(false);
  });

  it("builds Grok Bot's documented prompt link only with an id and text that fits", () => {
    expect(deepLink("bot_abc123", "Use the site repo & ship")).toBe("grokbot://app/v1/prompt?id=bot_abc123&text=Use%20the%20site%20repo%20%26%20ship");
    expect(deepLink("bot_abc123", "")).toBe("grokbot://app/v1/prompt?id=bot_abc123");
    expect(deepLink("", "hi")).toBeUndefined();
    expect(deepLink("bot_abc123", "x".repeat(DEEP_LINK_MAX))).toBeDefined();
    expect(deepLink("bot_abc123", "x".repeat(DEEP_LINK_MAX + 1))).toBeUndefined();
    // Only ids a share link can give: nothing that could change the link's shape.
    expect(deepLink("bot&text=evil", "hi")).toBeUndefined();
  });

  // One builder for every Grok Bot link (lib/deeplinks.ts): the table the
  // send route and the daemon are tested against holds here too.
  it("makes the same links as the send route, for the whole shared table", () => {
    expect(vectors.length).toBeGreaterThanOrEqual(15);
    for (const v of vectors as { name: string; id: string; text: string; link?: string; error?: string }[]) {
      expect(deepLink(v.id, v.text), v.name).toBe(v.error ? undefined : v.link);
    }
    expect(DEEP_LINK_MAX).toBe(MAX_LINK_TEXT);
  });

  it("says once, plainly, what official mode cannot show", () => {
    expect(LIMITS_NOTE).toContain("sees only what your agents report");
    expect(LIMITS_NOTE).toContain("transcripts");
    expect(LIMITS_NOTE).toContain("approval cards, forms and drafts");
    // They ask for a yes here because they are told to (DECISIONS 408): said, not left to find out.
    expect(LIMITS_NOTE).toContain("what they ask you");
    expect(LIMITS_NOTE).toContain("Semper cannot hold them to it");
    expect(LIMITS_NOTE).not.toMatch(/—/);
  });

  it("lists the setup steps in order", () => {
    expect(OFFICIAL_STEPS.map((s) => s.id)).toEqual(["on", "tailscale", "connector", "review", "skill", "agents", "test"]);
    for (const s of OFFICIAL_STEPS) {
      expect(s.title).not.toMatch(/—/);
      expect(s.title).not.toBe(s.title.toUpperCase());
    }
  });

  it("finds the first check-in after the click", () => {
    const click = new Date("2026-11-17T10:00:00Z");
    const bots = [
      create(BotSchema, { botKey: "grokbot:demo-blog", provider: "grokbot", name: "blog", lastActivityAt: at("2026-11-17T10:05:00Z") }),
      create(BotSchema, { botKey: "grokbot-official:old", provider: OFFICIAL_PROVIDER, name: "old", lastActivityAt: at("2026-11-17T09:59:00Z") }),
    ];
    expect(checkedIn(bots, click)).toBeUndefined();
    bots.push(create(BotSchema, { botKey: "grokbot-official:scout", provider: OFFICIAL_PROVIDER, name: "scout", lastActivityAt: at("2026-11-17T10:02:00Z") }));
    const got = checkedIn(bots, click);
    expect(got?.name).toBe("scout");
    expect(got?.at.toISOString()).toBe("2026-11-17T10:02:00.000Z");
  });

  it("says what Enter does for an agent that reports, by its route", () => {
    expect(composerLine("webhook", "blog")).toBe("Starts a run in Grok Bot through its Semper inbox routine. Uses some of your Grok Bot usage.");
    expect(composerLine("pickup", "blog")).toBe("Waits in Semper until blog checks in.");
    expect(composerLine("", "blog")).toBeUndefined();
    expect(heldLine("blog")).toBe("Waits in Semper until blog checks in.");
  });

  it("says how many agents report", () => {
    expect(officialLine(0)).toBe("Semper's MCP server is on. No agent has reported yet.");
    expect(officialLine(1)).toBe("1 agent reports to Semper.");
    expect(officialLine(3)).toBe("3 agents report to Semper.");
  });
});
