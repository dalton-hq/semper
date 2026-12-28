import { describe, expect, it } from "vitest";
import { addressChangePlace, addressChangeSteps, addressChangeText, addressChangeWords, addressChangedLine, addressChangedWhen } from "./addressChanges";

// The words of the card that says a platform's address changed (DECISIONS 287).
describe("address change words", () => {
  it("says what changed, who has the old address, and what to do", () => {
    expect(addressChangeWords({ provider: "claude-duet", name: "Claude Duet" })).toEqual({
      title: "Claude Duet's address changed.",
      lead: "Claude still uses the old one, so your agents cannot reach Semper. Give Claude the new address.",
    });
    expect(addressChangeWords({ provider: "openai-dots", name: "OpenAI dots" }).lead).toBe(
      "ChatGPT still uses the old one, so your agents cannot reach Semper. Give ChatGPT the new address.",
    );
    expect(addressChangeWords({ provider: "mcp-agent", name: "Another MCP agent" }).lead).toBe(
      "Your agent's app still uses the old one, so your agents cannot reach Semper. Give your agent's app the new address.",
    );
    expect(addressChangeText({ provider: "claude-duet", name: "Claude Duet" })).toBe("Claude Duet's address changed. Give Claude the new address.");
  });

  it("gives the steps, and the page for them where the platform documents one", () => {
    expect(addressChangeSteps("claude-duet")).toEqual([
      "In Claude, remove the old Semper connector. Claude cannot change its address.",
      "Click Add Semper to Claude, then Continue and Add.",
      "Click Connect in Claude.",
      "In Semper, pick the word its page shows, then click Allow.",
    ]);
    expect(addressChangeSteps("openai-dots")).toEqual([
      "In ChatGPT, change the Semper connector's address to the new one, or remove it and add it again.",
      "Click Connect.",
      "In Semper, pick the word its page shows, then click Allow.",
    ]);
    expect(addressChangePlace("claude-duet")).toEqual({ label: "Open Claude's connectors", href: "https://claude.ai/customize/connectors" });
    expect(addressChangePlace("openai-dots")).toEqual({ label: "Open ChatGPT's plugins", href: "https://chatgpt.com/plugins" });
    expect(addressChangePlace("mcp-agent")).toBeUndefined();
  });

  it("says when, in the Inbox and in the sheet", () => {
    const now = new Date(2026, 11, 14, 21, 24);
    const at = new Date(2026, 11, 14, 21, 20);
    expect(addressChangedWhen(at, now)).toBe("changed 4 min ago");
    expect(addressChangedWhen(at, new Date(2026, 11, 14, 23, 0))).toBe("changed 21:20");
    expect(addressChangedWhen(undefined, now)).toBe("");
    expect(addressChangedLine("claude-duet", at, now)).toBe("The address changed at 21:20. Give Claude the new one.");
    expect(addressChangedLine("openai-dots", new Date(2026, 11, 13, 21, 20), now)).toBe("The address changed at 21:20 yesterday. Give ChatGPT the new one.");
    expect(addressChangedLine("claude-duet", undefined, now)).toBe("The address changed. Give Claude the new one.");
  });
});
