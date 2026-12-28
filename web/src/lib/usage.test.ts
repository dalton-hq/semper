import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { GetUsageResponseSchema, UsageSection, UsageSecretSchema, UsageToolSchema } from "../gen/semper/v1/semper_pb";
import { callsWords, countLine, demoLine, keychainRows, leadLine, osLine, shownHere } from "./usage";

const now = new Date(2026, 10, 17, 9, 30);

describe("usage words (DECISIONS 183)", () => {
  it("counts in plain words", () => {
    expect(callsWords(1)).toBe("1 call");
    expect(callsWords(1204n)).toBe("1,204 calls");
    expect(countLine(0, undefined, now)).toBe("No calls since Semper started.");
    expect(countLine(3n, new Date(now.getTime() - 4_000), now)).toBe("3 calls since Semper started. Last 4 s ago.");
  });

  it("says when Semper started, and that nothing is kept", () => {
    const u = create(GetUsageResponseSchema, { startedAt: timestampFromDate(new Date(2026, 10, 17, 9, 12)) });
    expect(leadLine(u)).toBe(
      "Every tool Semper uses or talks to, and how often since Semper started at 09:12. Nothing here is kept: the counts start again when Semper does.",
    );
  });

  it("the demo says where its numbers come from", () => {
    const u = create(GetUsageResponseSchema, { demo: true });
    expect(demoLine(u, true)).toBe("Demo: the counts are made up.");
    expect(demoLine(u, false)).toMatch(/fake servers on this computer/);
    expect(demoLine(create(GetUsageResponseSchema, {}), false)).toBeUndefined();
  });

  it("the desktop app's own only shows there, and says where it happens", () => {
    const spell = create(UsageToolSchema, { desktopAppOnly: true, osOnly: ["windows", "linux"], section: UsageSection.SEMPER });
    expect(shownHere(spell, { desktop: false })).toBe(false);
    expect(shownHere(spell, { desktop: true })).toBe(true);
    expect(osLine(spell, "darwin")).toBe("Only on Windows and Linux: not on this computer.");
    expect(osLine(spell, "linux")).toBe("This happens on this computer (Linux).");
  });

  it("names keychain items by service and item, never a value", () => {
    const t = create(UsageToolSchema, {
      name: "Claude Managed Agents",
      keychain: [create(UsageSecretSchema, { service: "semper", item: "claude-api-key", what: "Your Claude API key." })],
    });
    expect(keychainRows([t])).toEqual([{ tool: "Claude Managed Agents", name: "semper / claude-api-key", what: "Your Claude API key." }]);
  });
});
