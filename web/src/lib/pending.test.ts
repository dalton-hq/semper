import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { SendState, SendStatusSchema } from "../gen/semper/v1/semper_pb";
import { SEND_HOLD_MS, hasLanded, holdLeft, isHere, latestHolding, sendWords, sendsReducer, type PendingSend } from "./pending";
import { MessageRole, message, today } from "../test/build";

function draft(over: Partial<PendingSend> = {}): PendingSend {
  return {
    key: "s1",
    botKey: "hermes:blog",
    text: "Write it up",
    at: today(9, 0),
    clientRequestId: "req-1",
    phase: "sending",
    error: "",
    retryWithNewId: false,
    ...over,
  };
}

describe("holding", () => {
  const sendAt = new Date(today(9, 0).getTime() + SEND_HOLD_MS);
  const held = () => draft({ phase: "holding", sendAt });

  it("waits five seconds, counting down in whole seconds", () => {
    expect(SEND_HOLD_MS).toBe(5_000);
    expect(sendWords(held(), today(9, 0))).toBe("Sending in 5 s");
    expect(sendWords(held(), new Date(today(9, 0).getTime() + 1_200))).toBe("Sending in 4 s");
    expect(holdLeft(held(), new Date(sendAt.getTime() + 500))).toBe(1);
  });

  it("is released into sending, once", () => {
    const [p] = sendsReducer([held()], { type: "release", key: "s1" });
    expect(p?.phase).toBe("sending");
    expect(p?.sendAt).toBeUndefined();
    const [again] = sendsReducer([draft({ phase: "sent" })], { type: "release", key: "s1" });
    expect(again?.phase).toBe("sent");
  });

  it("ignores send events and never counts as landed while it waits", () => {
    const status = create(SendStatusSchema, { clientRequestId: "req-1", state: SendState.ACCEPTED });
    expect(sendsReducer([held()], { type: "status", status })[0]?.phase).toBe("holding");
    expect(hasLanded(held(), [message("r", "e", MessageRole.USER, "Write it up", today(9, 0))])).toBe(false);
  });

  it("finds the newest held message to an agent, and only if it is the newest", () => {
    const a = draft({ key: "a", phase: "holding", sendAt });
    const b = draft({ key: "b", phase: "sending" });
    const other = draft({ key: "c", botKey: "hermes:triage", phase: "holding", sendAt });
    expect(latestHolding([b, a, other], "hermes:blog")?.key).toBe("a");
    expect(latestHolding([a, b], "hermes:blog")).toBeUndefined();
    expect(latestHolding([a], "hermes:triage")).toBeUndefined();
  });

  it("belongs to the chat it was typed in, or to the agent's own page (DECISIONS 334)", () => {
    const own = draft({ key: "own", phase: "holding" });
    const chat = draft({ key: "chat", phase: "holding", chatId: "k7m2p4" });
    expect([own, chat].filter((p) => isHere(p, "hermes:blog", "k7m2p4"))).toEqual([chat]);
    expect([own, chat].filter((p) => isHere(p, "hermes:blog", ""))).toEqual([own]);
    // An agent with one thread shows every send to it.
    expect([own, chat].filter((p) => isHere(p, "hermes:blog", undefined))).toEqual([own, chat]);
    expect(latestHolding([chat, own], "hermes:blog", "k7m2p4")?.key).toBe("chat");
  });
});

describe("sendsReducer", () => {
  it("starts a send as sending", () => {
    const list = sendsReducer([], { type: "start", send: draft() });
    expect(list).toHaveLength(1);
    expect(sendWords(list[0]!)).toBe("Sending");
  });

  it("is sent when accepted, still sending when queued", () => {
    const start = [draft()];
    expect(sendsReducer(start, { type: "answer", clientRequestId: "req-1", state: SendState.ACCEPTED, error: "" })[0]?.phase).toBe("sent");
    expect(sendsReducer(start, { type: "answer", clientRequestId: "req-1", state: SendState.QUEUED, error: "" })[0]?.phase).toBe("sending");
  });

  it.each([
    [SendState.ACCEPTED, "sent"],
    [SendState.HELD, "held"],
    [SendState.REJECTED, "failed"],
    [SendState.UNKNOWN, "unknown"],
  ] as const)("keeps delivery state %s if the queued reply arrives late or is lost", (state, phase) => {
    const status = create(SendStatusSchema, { clientRequestId: "req-1", state, error: "Reason", runId: "run-1" });
    const delivered = sendsReducer([draft()], { type: "status", status });
    expect(delivered[0]).toMatchObject({ phase, runId: "run-1" });
    expect(sendsReducer(delivered, { type: "answer", clientRequestId: "req-1", state: SendState.QUEUED, error: "" })).toEqual(delivered);
    expect(sendsReducer(delivered, { type: "lost", clientRequestId: "req-1", error: "reset" })).toEqual(delivered);
    const queued = create(SendStatusSchema, { clientRequestId: "req-1", state: SendState.QUEUED });
    expect(sendsReducer(delivered, { type: "status", status: queued })).toEqual(delivered);
  });

  it("learns the result from the stream even after losing the reply", () => {
    const lost = sendsReducer([draft()], { type: "lost", clientRequestId: "req-1", error: "reset" });
    const status = create(SendStatusSchema, { clientRequestId: "req-1", state: SendState.ACCEPTED, runId: "run-1" });
    expect(sendsReducer(lost, { type: "status", status })[0]).toMatchObject({ phase: "sent", runId: "run-1", error: "" });
    const rejection = create(SendStatusSchema, { clientRequestId: "req-1", state: SendState.REJECTED, error: "Busy" });
    expect(sendsReducer(lost, { type: "status", status: rejection })[0]).toMatchObject({ phase: "failed", retryWithNewId: true, error: "Busy" });
  });

  it("fails a refused send with its reason, and wants a new id to retry", () => {
    const [p] = sendsReducer([draft()], { type: "answer", clientRequestId: "req-1", state: SendState.REJECTED, error: "Sends are off" });
    expect(p?.phase).toBe("failed");
    expect(p?.retryWithNewId).toBe(true);
    expect(sendWords(p!)).toBe("Not sent: Sends are off.");
    const [bare] = sendsReducer([draft()], { type: "answer", clientRequestId: "req-1", state: SendState.REJECTED, error: "" });
    expect(sendWords(bare!)).toBe("Not sent: The agent did not take it.");
  });

  it("fails a lost send honestly, and keeps its id for the retry", () => {
    const [p] = sendsReducer([draft()], { type: "lost", clientRequestId: "req-1", error: "connection reset" });
    expect(p?.retryWithNewId).toBe(false);
    expect(sendWords(p!)).toBe("Semper did not answer (connection reset). Retry is safe: it never sends twice.");
  });

  it("retries with the id it is given and a new time", () => {
    const failed = sendsReducer([draft()], { type: "lost", clientRequestId: "req-1", error: "x" });
    const [p] = sendsReducer(failed, { type: "retry", key: "s1", clientRequestId: "req-1", at: today(9, 2) });
    expect(p?.phase).toBe("sending");
    expect(p?.error).toBe("");
    expect(p?.at).toEqual(today(9, 2));
  });

  it("keeps the run only when retrying the same request", () => {
    const failed = draft({ phase: "failed", runId: "run-1" });
    const retry = { type: "retry", key: "s1", clientRequestId: "req-1", at: today(9, 2) } as const;
    expect(sendsReducer([failed], retry)[0]?.runId).toBe("run-1");
    const refused = { ...failed, retryWithNewId: true };
    expect(sendsReducer([refused], { ...retry, clientRequestId: "req-2" })[0]?.runId).toBeUndefined();
  });

  it("ignores a late reply for the refused attempt after a retry", () => {
    const refused = sendsReducer([draft()], { type: "answer", clientRequestId: "req-1", state: SendState.REJECTED, error: "Busy" });
    const retry = sendsReducer(refused, { type: "retry", key: "s1", clientRequestId: "req-2", at: today(9, 2) });
    expect(sendsReducer(retry, { type: "lost", clientRequestId: "req-1", error: "reset" })).toEqual(retry);
    expect(sendsReducer(retry, { type: "answer", clientRequestId: "req-1", state: SendState.REJECTED, error: "Busy" })).toEqual(retry);
  });

  it("follows send events by request id", () => {
    const list = [draft(), draft({ key: "s2", clientRequestId: "req-2" })];
    const status = create(SendStatusSchema, { clientRequestId: "req-2", state: SendState.REJECTED, error: "Not allowed" });
    const next = sendsReducer(list, { type: "status", status });
    expect(next.map((p) => p.phase)).toEqual(["sending", "failed"]);
    const accepted = sendsReducer(list, { type: "status", status: create(SendStatusSchema, { clientRequestId: "req-1", state: SendState.ACCEPTED }) });
    expect(accepted[0]?.phase).toBe("sent");
  });

  it("learns the run a send landed in from send events (DECISIONS 034)", () => {
    const list = [draft(), draft({ key: "s2", clientRequestId: "req-2" })];
    const joined = create(SendStatusSchema, { clientRequestId: "req-1", state: SendState.ACCEPTED, runId: "run_n1" });
    const next = sendsReducer(list, { type: "status", status: joined });
    expect(next.map((p) => p.runId)).toEqual(["run_n1", undefined]);
    // A later event without a run keeps the run already known.
    const later = sendsReducer(next, { type: "status", status: create(SendStatusSchema, { clientRequestId: "req-1", state: SendState.ACCEPTED }) });
    expect(later[0]?.runId).toBe("run_n1");
  });

  it("drops discarded and landed sends", () => {
    const list = [draft(), draft({ key: "s2" }), draft({ key: "s3" })];
    expect(sendsReducer(list, { type: "discard", key: "s2" }).map((p) => p.key)).toEqual(["s1", "s3"]);
    expect(sendsReducer(list, { type: "landed", keys: ["s1", "s3"] }).map((p) => p.key)).toEqual(["s2"]);
  });
});

describe("held in Semper (official mode, DECISIONS 175)", () => {
  it("waits in Semper when the agent reports to it and has no webhook routine, and lands like a sent one", () => {
    const [p] = sendsReducer([draft({ botKey: "grokbot-official:scout" })], { type: "answer", clientRequestId: "req-1", state: SendState.HELD, error: "" });
    expect(p?.phase).toBe("held");
    expect(sendWords(p!)).toBe("Waits in Semper");
    const [byEvent] = sendsReducer([draft()], { type: "status", status: create(SendStatusSchema, { clientRequestId: "req-1", state: SendState.HELD }) });
    expect(byEvent?.phase).toBe("held");
    expect(hasLanded(p!, [message("r1", "m1", MessageRole.USER, "Write it up", today(9, 0))])).toBe(true);
    // Picked up later: it reads as sent.
    const [later] = sendsReducer([p!], { type: "status", status: create(SendStatusSchema, { clientRequestId: "req-1", state: SendState.ACCEPTED }) });
    expect(later?.phase).toBe("sent");
  });
});

describe("hasLanded", () => {
  it("is true once a message from you with the same text shows up after the send", () => {
    const p = draft({ phase: "sent" });
    expect(hasLanded(p, [message("r", "a", MessageRole.USER, "Write it up", today(9, 0, 3))])).toBe(true);
    expect(hasLanded(p, [message("r", "a", MessageRole.USER, " Write it up\n", today(8, 59, 30))])).toBe(true);
  });

  it("ignores the same words sent long before, words from the agent, and failed sends", () => {
    const p = draft({ phase: "sent" });
    expect(hasLanded(p, [message("r", "a", MessageRole.USER, "Write it up", today(8, 0))])).toBe(false);
    expect(hasLanded(p, [message("r", "a", MessageRole.BOT, "Write it up", today(9, 1))])).toBe(false);
    expect(hasLanded(draft({ phase: "failed" }), [message("r", "a", MessageRole.USER, "Write it up", today(9, 1))])).toBe(false);
    // Another agent's message to this one is not yours, even with the same words (DECISIONS 192).
    const peer = { author: "Mail sorter", authorBotKey: "hermes:demo-sorter" };
    expect(hasLanded(p, [message("r", "a", MessageRole.USER, "Write it up", today(9, 0, 3), peer)])).toBe(false);
  });
});
