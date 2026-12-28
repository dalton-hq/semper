import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { ApprovalCardSchema, GetRunResponseSchema, type GetRunResponse } from "../gen/semper/v1/semper_pb";
import { choiceRunIds, hasOpenChoice } from "./choice";
import { InterruptKind, InterruptState, MessageRole, interrupt, message, run, snapshot, today } from "../test/build";

function withAsk(runId: string, ...kinds: string[]): GetRunResponse {
  return create(GetRunResponseSchema, {
    run: run("social", { id: runId, opened: today(8, 0) }),
    messages: kinds.map((k, i) =>
      message(runId, `e${i}`, MessageRole.APPROVAL, "Publish it?", today(8, i), { approval: create(ApprovalCardSchema, { approvalKind: k }) }),
    ),
  });
}

describe("choiceRunIds", () => {
  it("lists the runs of the agent's open asks", () => {
    const snap = snapshot({
      interrupts: [
        interrupt("social", { kind: InterruptKind.APPROVAL, created: today(8, 0), runId: "r1" }),
        interrupt("social", { kind: InterruptKind.APPROVAL, state: InterruptState.RESOLVING, created: today(8, 0), runId: "r2" }),
        interrupt("social", { kind: InterruptKind.QUESTION, created: today(8, 0), runId: "r3" }),
        interrupt("social", { kind: InterruptKind.APPROVAL, state: InterruptState.SNOOZED, created: today(8, 0), runId: "r4" }),
        interrupt("blog", { kind: InterruptKind.APPROVAL, created: today(8, 0), runId: "r5" }),
      ],
    });
    expect(choiceRunIds(snap, "hermes:social")).toEqual(["r1", "r2", "r4"]);
    expect(choiceRunIds(undefined, "hermes:social")).toEqual([]);
  });
});

describe("hasOpenChoice", () => {
  it("is true when an open ask's run ends on a choice", () => {
    expect(hasOpenChoice([withAsk("r1", "choice")])).toBe(true);
    expect(hasOpenChoice([withAsk("r1", "computer"), undefined])).toBe(false);
  });

  it("looks at the newest ask in the run: an answered choice before a sign-in does not count", () => {
    expect(hasOpenChoice([withAsk("r1", "choice", "sign_in")])).toBe(false);
    expect(hasOpenChoice([withAsk("r1", "sign_in", "choice")])).toBe(true);
  });

  it("is false with nothing loaded", () => {
    expect(hasOpenChoice([])).toBe(false);
    expect(hasOpenChoice([undefined])).toBe(false);
  });
});
