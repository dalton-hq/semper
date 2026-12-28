import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";
import { ConnectorConnectionSchema, ConnectorLogEntrySchema, ConnectorReachSchema } from "../gen/semper/v1/semper_pb";
import { connectionLines, handedLine, logLight, logWhen, reachLine, reachState } from "./reach";

const now = new Date(2026, 11, 15, 15, 21);
const yesterday = new Date(2026, 11, 14, 19, 45);
const changed = new Date(2026, 11, 15, 9, 31);
const ts = (d: Date | undefined) => (d ? timestampFromDate(d) : undefined);
const reach = (o: { provider?: string; blocked?: string; last?: Date; changed?: Date; asks?: boolean }) =>
  create(ConnectorReachSchema, {
    provider: o.provider ?? "claude-duet",
    name: "Claude Duet",
    blocked: o.blocked ?? "",
    lastReachedAt: ts(o.last),
    addressChangedAt: ts(o.changed),
    asksToConnect: o.asks ?? false,
  });

// DECISIONS 301: what Semper knows, and only that.
describe("reach", () => {
  it("says the morning after in words: the last call, and that messages wait", () => {
    expect(reachLine(reach({ blocked: "address_changed", last: yesterday, changed }), now)).toEqual({
      light: "needs",
      blocked: true,
      text: "Claude has not reached Semper since 19:45 yesterday. Your messages wait until it does. Give Claude Semper's new address.",
    });
    expect(reachLine(reach({ blocked: "address_changed", last: yesterday, changed, asks: true }), now)?.text).toBe(
      "Claude has not reached Semper since 19:45 yesterday. Your messages wait until it does. Claude asks to connect: Allow it in your Inbox.",
    );
    expect(reachLine(reach({ blocked: "address_changed", changed }), now)?.text).toBe(
      "Claude has not reached Semper since the address changed. Your messages wait until it does. Give Claude Semper's new address.",
    );
  });

  it("never claims a connection from a past call", () => {
    // A call 50 s ago, on the address Semper has now: past tense, with its time, and quiet.
    const fresh = reachLine(reach({ last: new Date(now.getTime() - 50_000), changed }), now);
    expect(fresh).toEqual({ light: "quiet", blocked: false, lately: true, text: "Claude last reached Semper 50 s ago." });
    // A new connection made since the change, not used yet: the last call was on the old address.
    expect(reachLine(reach({ last: yesterday, changed }), now)?.text).toBe("Claude last reached Semper 19:45 yesterday, before the address changed.");
    expect(reachLine(reach({}), now)?.text).toBe("Claude has not reached Semper yet.");
    for (const r of [reach({ last: new Date(now.getTime() - 50_000) }), reach({ blocked: "address_changed", last: new Date(now.getTime() - 60_000), changed: now })]) {
      expect(reachLine(r, now)?.text).not.toMatch(/connected|can reach|is reachable|online/i);
      expect(reachState(r, now)).not.toMatch(/connected|checked/i);
    }
    expect(reachLine(undefined, now)).toBeUndefined();
  });

  it("says when there is no connection, or Semper's own door is closed", () => {
    expect(reachLine(reach({ blocked: "no_connection", last: yesterday }), now)?.text).toBe(
      "Claude has no connection to Semper, and last reached it 19:45 yesterday. Your messages wait until it connects again. Add Semper in Claude, then Allow it here.",
    );
    expect(reachLine(reach({ provider: "openai-dots", blocked: "no_connection", asks: true }), now)?.text).toBe(
      "ChatGPT is not connected to Semper yet. ChatGPT asks to connect: Allow it in your Inbox.",
    );
    // Just turned on: it never connected, so nothing connects "again" and no message waits.
    expect(reachLine(reach({ provider: "openai-dots", blocked: "no_connection" }), now)?.text).toBe(
      "ChatGPT is not connected to Semper yet. Add Semper in ChatGPT, then Allow it here.",
    );
    expect(reachState(reach({ blocked: "no_connection" }), now)).toBe("not connected yet");
    expect(reachState(reach({ blocked: "no_connection", last: yesterday }), now)).toBe("no connection");
    expect(reachLine(reach({ blocked: "door_closed", last: yesterday }), now)).toEqual({
      light: "failed",
      blocked: true,
      text: "Semper's address does not answer now, so Claude cannot reach it. It last did 19:45 yesterday. Your messages wait until it does.",
    });
    expect(reachLine(reach({ provider: "mcp-agent", blocked: "address_changed" }), now)?.text).toBe(
      "Your agent's platform has not reached Semper since the address changed. Your messages wait until it does. Give your agent's platform Semper's new address.",
    );
  });

  it("puts a few words after the platform's name in the sidebar", () => {
    expect(reachState(undefined, now)).toBe("reports to Semper");
    expect(reachState(reach({ blocked: "address_changed", last: yesterday, changed }), now)).toBe("not reached Semper since 19:45 yesterday");
    expect(reachState(reach({ last: new Date(now.getTime() - 50_000) }), now)).toBe("last reached Semper 50 s ago");
    expect(reachState(reach({}), now)).toBe("not reached Semper yet");
    expect(reachState(reach({ blocked: "door_closed" }), now)).toBe("Semper's address does not answer");
  });
});

// DECISIONS 299: two connections from the same client, told apart.
describe("connections", () => {
  it("says when each was made and which was left on the old address", () => {
    const old = create(ConnectorConnectionSchema, {
      id: "g1",
      clientName: "Claude",
      redirectHost: "claude.ai",
      createdAt: ts(new Date(2026, 11, 14, 18, 2)),
      lastUsedAt: ts(yesterday),
      unusedSinceChange: true,
    });
    const fresh = create(ConnectorConnectionSchema, {
      id: "g2",
      clientName: "Claude",
      redirectHost: "claude.ai",
      createdAt: ts(new Date(2026, 11, 15, 15, 20)),
      lastUsedAt: ts(new Date(now.getTime() - 50_000)),
    });
    expect(connectionLines(old, "claude-duet", now)).toEqual({
      made: "Connected 18:02 yesterday.",
      used: "Last used 19:45 yesterday.",
      unused: "Not used since the address changed. Claude's old connector still points at the old address: remove it in Claude, then Revoke it here.",
    });
    expect(connectionLines(fresh, "claude-duet", now)).toEqual({ made: "Connected today at 15:20.", used: "Last used 50 s ago." });
    expect(connectionLines(create(ConnectorConnectionSchema, { id: "g3" }), "openai-dots", now)).toEqual({ made: "", used: "Not used yet." });
  });
});

describe("the connection log", () => {
  it("gives each line its time, a repeated refusal its count, and a light", () => {
    const once = create(ConnectorLogEntrySchema, { kind: "address", at: ts(changed), lastAt: ts(changed), count: 1 });
    expect(logWhen(once, now)).toBe("09:31");
    const again = create(ConnectorLogEntrySchema, { kind: "refused", outcome: "unknown_token", at: ts(yesterday), lastAt: ts(new Date(now.getTime() - 120_000)), count: 4 });
    expect(logWhen(again, now)).toBe("4 times, last 2 min ago");
    expect(logLight(again)).toBe("failed");
    expect(logLight(once)).toBe("needs");
    expect(logLight(create(ConnectorLogEntrySchema, { kind: "request", outcome: "allowed" }))).toBe("ran");
    expect(logLight(create(ConnectorLogEntrySchema, { kind: "request", outcome: "expired" }))).toBe("quiet");
    expect(logLight(create(ConnectorLogEntrySchema, { kind: "revoked" }))).toBe("quiet");
  });
});

// DECISIONS 300: a held message, once picked up.
describe("handed over", () => {
  it("says to whom and when", () => {
    expect(handedLine("blog", new Date(2026, 11, 15, 9, 42), now)).toBe("Handed over to blog at 09:42.");
    expect(handedLine("blog", new Date(2026, 11, 14, 23, 5), now)).toBe("Handed over to blog 23:05 yesterday.");
  });
});
