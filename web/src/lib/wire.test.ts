// The fields Claude Duet's logging added (DECISIONS 298 to 301) cross the
// wire the same both ways: these bytes are the ones the daemon writes, pinned
// in internal/api/wire_duet_test.go, which also decodes what this file writes.
import { create, equals, fromBinary, fromJson, toBinary, toJson, type DescMessage } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";
import {
  ConnectorConnectionSchema,
  ConnectorLogEntrySchema,
  ConnectorReachSchema,
  ConnectorSetupSchema,
  ListConnectionRequestsResponseSchema,
  MessageSchema,
} from "../gen/semper/v1/semper_pb";

const at = (iso: string) => timestampFromDate(new Date(iso));

const hex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
const bytes = (h: string) => Uint8Array.from(h.match(/../g) ?? [], (x) => parseInt(x, 16));

const message = create(MessageSchema, {
  entryId: "m1",
  text: "write the post",
  held: true,
  handedAt: at("2026-12-15T09:42:00Z"),
});

const setup = create(ConnectorSetupSchema, {
  provider: "claude-duet",
  name: "Claude Duet",
  on: true,
  connections: [
    create(ConnectorConnectionSchema, {
      id: "g1",
      clientName: "Claude",
      redirectHost: "claude.ai",
      createdAt: at("2026-12-14T19:45:00Z"),
      unusedSinceChange: true,
    }),
  ],
  log: [
    create(ConnectorLogEntrySchema, {
      id: 7n,
      kind: "refused",
      outcome: "unknown_token",
      words: "Refused a call with a token Semper does not know.",
      clientName: "Claude",
      host: "calm-heron.trycloudflare.com",
      fromHost: "brave-otter.trycloudflare.com",
      agent: "blog",
      tool: "semper_report",
      at: at("2026-12-15T09:31:00Z"),
      lastAt: at("2026-12-15T09:33:00Z"),
      count: 2,
      door: true,
    }),
  ],
  lastReachedAt: at("2026-12-14T19:45:00Z"),
});

const requests = create(ListConnectionRequestsResponseSchema, {
  reach: [
    create(ConnectorReachSchema, {
      provider: "claude-duet",
      name: "Claude Duet",
      blocked: "address",
      lastReachedAt: at("2026-12-14T19:45:00Z"),
      asksToConnect: true,
      addressChangedAt: at("2026-12-15T09:31:00Z"),
    }),
  ],
});

const cases: { name: string; schema: DescMessage; msg: object; wire: string }[] = [
  { name: "Message", schema: MessageSchema, msg: message, wire: "0a026d31220e77726974652074686520706f7374e80301c2040608e89684d906" },
  { name: "ConnectorSetup", schema: ConnectorSetupSchema, msg: setup, wire: "0a0b636c617564652d64756574120b436c61756465204475657428017a210a0267311206436c617564651a09636c617564652e6169220608bc8e81d9063001d201bb0108071207726566757365641a0d756e6b6e6f776e5f746f6b656e22315265667573656420612063616c6c2077697468206120746f6b656e2053656d70657220646f6573206e6f74206b6e6f772e2a06436c61756465321c63616c6d2d6865726f6e2e747279636c6f7564666c6172652e636f6d3a1d62726176652d6f747465722e747279636c6f7564666c6172652e636f6d4204626c6f674a0d73656d7065725f7265706f7274520608d49184d9065a0608cc9284d90660026801da010608bc8e81d906" },
  { name: "ListConnectionRequestsResponse", schema: ListConnectionRequestsResponseSchema, msg: requests, wire: "1a350a0b636c617564652d64756574120b436c6175646520447565741a0761646472657373220608bc8e81d9062801320608d49184d906" },
];

function wireOf(name: string): string {
  const c = cases.find((x) => x.name === name);
  if (!c) throw new Error(`no case ${name}`);
  return c.wire;
}

describe("the Duet fields on the wire", () => {
  for (const c of cases) {
    it(`${c.name}: writes the daemon's bytes and reads them back`, () => {
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      const m = c.msg as any;
      expect(hex(toBinary(c.schema, m))).toBe(c.wire);
      const fromDaemon = fromBinary(c.schema, bytes(c.wire));
      expect(equals(c.schema, fromDaemon, m)).toBe(true);
      expect(equals(c.schema, fromJson(c.schema, toJson(c.schema, m)), m)).toBe(true);
    });
  }

  it("reads what each new field says", () => {
    const m = fromBinary(MessageSchema, bytes(wireOf("Message")));
    expect(m.handedAt?.seconds).toBe(BigInt(Date.UTC(2026, 11, 15, 9, 42) / 1000));
    const s = fromBinary(ConnectorSetupSchema, bytes(wireOf("ConnectorSetup")));
    expect(s.connections[0]?.unusedSinceChange).toBe(true);
    expect(s.log[0]).toMatchObject({ id: 7n, outcome: "unknown_token", fromHost: "brave-otter.trycloudflare.com", count: 2, door: true });
    expect(s.lastReachedAt?.seconds).toBe(BigInt(Date.UTC(2026, 11, 14, 19, 45) / 1000));
    const r = fromBinary(ListConnectionRequestsResponseSchema, bytes(wireOf("ListConnectionRequestsResponse")));
    expect(r.reach[0]).toMatchObject({ blocked: "address", asksToConnect: true });
  });

  it("reads a message from a daemon without the new fields as unset", () => {
    // Message 1 of the daemon's bytes up to the held flag: no handed_at.
    const old = fromBinary(MessageSchema, bytes("0a026d31220e77726974652074686520706f7374e80301"));
    expect(old.held).toBe(true);
    expect(old.handedAt).toBeUndefined();
    // Provider and on only: no connections, log or last reach.
    const oldSetup = fromBinary(ConnectorSetupSchema, bytes("0a0b636c617564652d647565742801"));
    expect(oldSetup.provider).toBe("claude-duet");
    expect(oldSetup.log).toEqual([]);
    expect(oldSetup.lastReachedAt).toBeUndefined();
  });
});
