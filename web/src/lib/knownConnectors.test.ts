import { describe, expect, it } from "vitest";
import { KNOWN_CONNECTORS, knownAt, knownLine } from "./knownConnectors";

describe("the services Semper knows (DECISIONS 351)", () => {
  it("have one https address and one name each", () => {
    for (const k of KNOWN_CONNECTORS) {
      expect(new URL(k.url).protocol).toBe("https:");
      expect(k.how === "token").toBe(k.where !== undefined);
      expect(knownLine(k)).toMatch(/\.$/);
    }
    expect(new Set(KNOWN_CONNECTORS.map((k) => k.name)).size).toBe(KNOWN_CONNECTORS.length);
    expect(new Set(KNOWN_CONNECTORS.map((k) => k.url)).size).toBe(KNOWN_CONNECTORS.length);
  });

  it("are found by address, with or without the last slash", () => {
    expect(knownAt(" https://api.githubcopilot.com/mcp")?.name).toBe("GitHub");
    expect(knownAt("https://mcp.stripe.com/")?.name).toBe("Stripe");
    expect(knownAt("https://mcp.stripe.com.example.com")).toBeUndefined();
    expect(knownAt("")).toBeUndefined();
  });
});
