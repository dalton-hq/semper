import { afterEach, describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { GetRunResponseSchema, type GetRunResponse, type Message } from "../gen/semper/v1/semper_pb";
import { MAX_BATCHES, findReply, readBatches, replyInRun, saveBatch, type SentBatch } from "./batch";
import { MessageRole, message, minutesBefore, run, today } from "../test/build";

const at = today(9, 0);

function withMessages(runId: string, msgs: Message[]): GetRunResponse {
  return create(GetRunResponseSchema, { run: run("triage", { id: runId, opened: minutesBefore(at, 1) }), messages: msgs });
}

describe("findReply", () => {
  it("finds your message in the agent's runs and returns what the agent said after it", () => {
    const r = withMessages("r1", [
      message("r1", "e1", MessageRole.BOT, "Earlier work", minutesBefore(at, 1)),
      message("r1", "e2", MessageRole.USER, "Check in", today(9, 0, 2)),
      message("r1", "e3", MessageRole.BOT, "Nothing new.", today(9, 1)),
      message("r1", "e4", MessageRole.BOT, "All quiet.", today(9, 2)),
    ]);
    const found = findReply([r], "Check in", at);
    expect(found?.run.id).toBe("r1");
    expect(found?.replies.map((m) => m.text)).toEqual(["Nothing new.", "All quiet."]);
  });

  it("finds it before the agent answers, with no replies yet", () => {
    const r = withMessages("r1", [message("r1", "e2", MessageRole.USER, "Check in", today(9, 0, 2))]);
    expect(findReply([r], "Check in", at)?.replies).toEqual([]);
  });

  it("ignores the same words sent long before, and other runs", () => {
    const old = withMessages("r0", [message("r0", "e0", MessageRole.USER, "Check in", minutesBefore(at, 60))]);
    const other = withMessages("r2", [message("r2", "e5", MessageRole.USER, "Something else", today(9, 1))]);
    expect(findReply([other, old], "Check in", at)).toBeUndefined();
  });

  it("never takes another agent's message to this one for yours (DECISIONS 192)", () => {
    const r = withMessages("r1", [
      message("r1", "e2", MessageRole.USER, "Check in", today(9, 0, 2), { author: "Mail sorter", authorBotKey: "hermes:demo-sorter" }),
      message("r1", "e3", MessageRole.BOT, "Nothing new.", today(9, 1)),
    ]);
    expect(findReply([r], "Check in", at)).toBeUndefined();
  });

  it("matches the text without the spaces around it", () => {
    const r = withMessages("r1", [message("r1", "e2", MessageRole.USER, "  Check in\n", today(9, 0, 2))]);
    expect(findReply([r], "Check in", at)?.run.id).toBe("r1");
  });
});

describe("replyInRun", () => {
  it("reads what the agent said after your message in the run it landed in", () => {
    const r = withMessages("r1", [
      message("r1", "e1", MessageRole.USER, "Earlier question", minutesBefore(at, 5)),
      message("r1", "e2", MessageRole.BOT, "Earlier answer", minutesBefore(at, 4)),
      message("r1", "e3", MessageRole.USER, "Check in", today(9, 0, 2)),
      message("r1", "e4", MessageRole.BOT, "Nothing new.", today(9, 1)),
    ]);
    expect(replyInRun(r, "Check in").replies.map((m) => m.text)).toEqual(["Nothing new."]);
  });

  it("has no answer yet while your message waits in Semper", () => {
    // The agent is on something else: its report is not about your message.
    const waiting = message("r1", "n1:sent", MessageRole.USER, "Check in", today(9, 0, 2));
    waiting.held = true;
    const r = withMessages("r1", [
      message("r1", "e1", MessageRole.BOT, "Checked in: Draft the agenda", minutesBefore(at, 5)),
      waiting,
      message("r1", "e2", MessageRole.BOT, "Drafted the agenda.", today(9, 1)),
    ]);
    expect(replyInRun(r, "Check in")).toMatchObject({ replies: [], held: true });
  });

  it("takes the agent's words after the last message from you when the text differs", () => {
    // The run is known from the nonce, so the text does not have to match.
    const r = withMessages("r1", [
      message("r1", "e1", MessageRole.USER, "Check in, edited by the provider", today(9, 0, 2)),
      message("r1", "e2", MessageRole.BOT, "On it.", today(9, 1)),
    ]);
    expect(replyInRun(r, "Check in").replies.map((m) => m.text)).toEqual(["On it."]);
  });
});

describe("saved batches", () => {
  afterEach(() => window.localStorage.clear());

  const batch = (id: string, ms: number): SentBatch => ({ id, text: "Check in", at: ms, botKeys: ["hermes:a", "hermes:b"], keys: ["s1", "s2"] });

  it("keeps the newest few in this browser, newest first", () => {
    for (let i = 0; i < MAX_BATCHES + 3; i++) saveBatch(batch(`b${i}`, at.getTime() + i));
    const kept = readBatches(at);
    expect(kept).toHaveLength(MAX_BATCHES);
    expect(kept[0]!.id).toBe(`b${MAX_BATCHES + 2}`);
  });

  it("keeps the newest messages first when Send now releases one ahead of older messages", () => {
    const now = at.getTime();
    for (let i = 0; i <= MAX_BATCHES; i++) saveBatch(batch(`b${i}`, now - i));
    const kept = readBatches(at);
    expect(kept[0]?.id).toBe("b0");
    expect(kept.at(-1)?.id).toBe(`b${MAX_BATCHES - 1}`);
  });

  it("keeps each agent's request id, and reads batches saved before it had them", () => {
    saveBatch({ ...batch("b1", at.getTime()), requests: ["r1", "r2"], groupId: "grp_1" });
    window.localStorage.setItem("semper.batches", JSON.stringify([...JSON.parse(window.localStorage.getItem("semper.batches")!), batch("old", at.getTime() - 1)]));
    const [b1, old] = readBatches(at);
    expect(b1?.requests).toEqual(["r1", "r2"]);
    expect(b1?.groupId).toBe("grp_1");
    expect(old?.id).toBe("old");
    expect(old?.requests).toBeUndefined();
  });

  it("forgets batches older than a week, and survives storage it cannot read", () => {
    saveBatch(batch("old", at.getTime() - 8 * 24 * 3_600_000));
    saveBatch(batch("new", at.getTime()));
    expect(readBatches(at).map((b) => b.id)).toEqual(["new"]);
    window.localStorage.setItem("semper.batches", "{not json");
    expect(readBatches(at)).toEqual([]);
  });
});
