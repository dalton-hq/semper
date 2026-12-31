import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { ActionState, ActionStatusSchema, AskAction, AskAnsweredBySchema, AskSchema, InterruptKind, InterruptState, type Interrupt } from "../gen/semper/v1/semper_pb";
import { batchButton, batchable, detailWords, runBatch } from "./askBatch";
import type { LocalAnswer } from "./asks";
import { interrupt, today } from "../test/build";

function ask(id: string, actions: AskAction[], extra: Partial<Interrupt> = {}): Interrupt {
  const it = interrupt("helper", { id, kind: InterruptKind.APPROVAL, created: today(8, 0), runId: "r1" });
  it.ask = create(AskSchema, { kind: "permission", entryId: `e-${id}`, entryHash: `h-${id}`, actions });
  return Object.assign(it, extra);
}

const YES_NO = [AskAction.APPROVE, AskAction.DENY, AskAction.HAND_OFF];

function mine(interruptId: string, phase: LocalAnswer["phase"]): LocalAnswer {
  return { interruptId, entryId: "", botKey: "", action: AskAction.APPROVE, values: [], label: "", entryHash: "", clientRequestId: "c", phase, at: today(8, 1), error: "" };
}

describe("a run's asks together (DECISIONS 206)", () => {
  it("takes only asks Semper can approve or deny, with nothing typed", () => {
    expect(batchable(ask("a", YES_NO))).toBe(true);
    expect(batchable(ask("b", [AskAction.CHOOSE, AskAction.SKIP]))).toBe(false);
    expect(batchable(ask("c", [AskAction.SEND_DRAFT, AskAction.DISCARD]))).toBe(false);
    expect(batchable(ask("d", [AskAction.GIVE_SECRET]))).toBe(false);
    expect(batchable(ask("e", [AskAction.APPROVE, AskAction.SKIP]))).toBe(false); // a connect request has no deny
  });

  it("groups one run's open asks, two or more, and leaves the rest one at a time", () => {
    const all = [
      ask("a", YES_NO),
      ask("b", YES_NO),
      ask("c", [AskAction.CHOOSE]),
      ask("d", YES_NO, { runId: "r2" }),
      ask("e", YES_NO, { state: InterruptState.SNOOZED }),
      ask("f", YES_NO, { pending: create(ActionStatusSchema, { state: ActionState.QUEUED }) }),
    ];
    expect(runBatch(all, "r1", []).map((i) => i.id)).toEqual(["a", "b"]);
    expect(runBatch(all, "r2", [])).toEqual([]);
    expect(runBatch(all, "", [])).toEqual([]);
    // Your answer on its way takes it out; one held for Undo keeps it in.
    expect(runBatch(all, "r1", [mine("b", "queued")])).toEqual([]);
    expect(runBatch(all, "r1", [mine("b", "holding")]).map((i) => i.id)).toEqual(["a", "b"]);
  });

  it("leaves out one whose last answer Semper could not confirm: that one needs a look first", () => {
    const unclear = ask("c", YES_NO);
    unclear.ask!.answeredBy = create(AskAnsweredBySchema, { action: AskAction.APPROVE, state: ActionState.UNKNOWN });
    expect(runBatch([ask("a", YES_NO), ask("b", YES_NO), unclear], "r1", []).map((i) => i.id)).toEqual(["a", "b"]);
    expect(runBatch([ask("a", YES_NO), ask("b", YES_NO), ask("c", YES_NO)], "r1", [mine("c", "unknown")]).map((i) => i.id)).toEqual(["a", "b"]);
  });

  it("answers at most 20 at once", () => {
    const many = Array.from({ length: 25 }, (_, i) => ask(`a${i}`, YES_NO));
    expect(runBatch(many, "r1", [])).toHaveLength(20);
  });

  it("says how many on its buttons, and names details plainly", () => {
    expect(batchButton(AskAction.APPROVE, 3)).toBe("Approve these 3");
    expect(batchButton(AskAction.DENY, 2)).toBe("Deny these 2");
    expect(detailWords("workingDirectory")).toBe("Folder");
    expect(detailWords("what")).toBe("What exactly"); // an approval asked for in Semper (DECISIONS 408)
    expect(detailWords("somethingNew")).toBe("somethingNew");
  });
});
