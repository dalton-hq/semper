import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  GetSnapshotResponseSchema,
  KeepGoingOff,
  KeepGoingRest,
  KeepGoingSchema,
  KeepGoingStepKind,
  KeepGoingStepSchema,
  KeepGoingStepState,
  type KeepGoing,
} from "../gen/semper/v1/semper_pb";
import type { MessageInitShape } from "@bufbuild/protobuf";
import {
  isStuck,
  keepGoingBadge,
  keepGoingLight,
  keepGoingOf,
  keepGoingState,
  keepGoingWhat,
  sentByKeepGoing,
  startsLine,
  stepWords,
  stopAllLine,
  stopLine,
} from "./keepGoing";

const at = (h: number, m: number) => timestampFromDate(new Date(2026, 11, 14, h, m));

type Init = MessageInitShape<typeof KeepGoingSchema>;

function kg(init: Init = {}): KeepGoing {
  return create(KeepGoingSchema, { botKey: "hermes:blog", on: true, cap: 10, timeZone: "UTC", startsToday: 3, ...init });
}

describe("Keep going's words", () => {
  it("says what it does in two short lines, and a third for an agent that picks up", () => {
    expect(keepGoingWhat(kg(), "blog")).toEqual([
      "When blog finishes a run, Semper starts its next task: the first suggested one, or it asks blog for some. Up to 10 a day, 2 minutes apart.",
      "If a run stops moving for 30 minutes, Semper nudges it once. Approvals always wait for you.",
    ]);
    expect(keepGoingWhat(kg({ route: "pickup", cap: 3 }), "planner")).toHaveLength(3);
    expect(keepGoingWhat(kg({ route: "pickup", cap: 3 }), "planner")[2]).toBe(
      "Semper can't start planner's run: the next task waits until planner checks Semper again.",
    );
  });

  it("counts the day's starts against the cap", () => {
    expect(startsLine(kg())).toBe("3 of 10 starts today");
    expect(startsLine(kg({ cap: 1, startsToday: 0 }))).toBe("0 of 1 start today");
  });

  it("says why it is off, rests or is stuck", () => {
    const cases: [Init, string][] = [
      [{}, "On. 3 of 10 starts today."],
      [{ on: false }, "Off"],
      [{ on: false, off: KeepGoingOff.STOP }, "Off: you stopped blog."],
      [{ on: false, off: KeepGoingOff.STOP_ALL }, "Off: Stop all turned it off."],
      [{ on: false, off: KeepGoingOff.ERRORS }, "Paused: 3 starts in a row ended in an error. Turn it on again once it is fixed."],
      [{ on: false, off: KeepGoingOff.CANNOT, offDetail: "This agent is gone." }, "Off: This agent is gone."],
      [{ rest: KeepGoingRest.CAP }, "Kept going 10 times today. Starts again tomorrow, or raise the cap."],
      [{ rest: KeepGoingRest.NO_TASKS }, "Resting: blog suggested no tasks. Send it work, or ask it for tasks."],
      [{ rest: KeepGoingRest.OWN_WORDS }, "Resting: blog answered in its own words, with no task Semper can start."],
      [{ rest: KeepGoingRest.NO_ANSWER }, "Resting: blog did not start its next task in 30 minutes."],
      [{ stuckSince: at(9, 5) }, "Stuck since 09:05: no progress after a nudge. Semper sends nothing more for this run."],
      [{ cannot: "This is a group chat: turn Keep going on for one of its agents." }, "This is a group chat: turn Keep going on for one of its agents."],
    ];
    for (const [init, want] of cases) expect(keepGoingState(kg(init), "blog")).toBe(want);
  });

  it("draws a light for each state, the hollow ring when stuck", () => {
    expect(keepGoingLight(kg())).toBe("ran");
    expect(keepGoingLight(kg({ step: create(KeepGoingStepSchema, { state: KeepGoingStepState.SENT }) }))).toBe("working");
    expect(keepGoingLight(kg({ rest: KeepGoingRest.CAP }))).toBe("quiet");
    expect(keepGoingLight(kg({ stuckSince: at(9, 5) }))).toBe("missed");
    expect(keepGoingLight(kg({ on: false }))).toBe("quiet");
    expect(keepGoingLight(kg({ on: false, off: KeepGoingOff.ERRORS }))).toBe("failed");
    expect(isStuck(kg({ on: false, stuckSince: at(9, 5) }))).toBe(false);
  });

  it("names the next step", () => {
    const step = (init: object) => create(KeepGoingStepSchema, { dueAt: at(14, 5), ...init });
    expect(stepWords(step({ kind: KeepGoingStepKind.START, state: KeepGoingStepState.PLANNED, title: "Write the post" }), "blog")).toBe(
      'Next: start "Write the post" at 14:05.',
    );
    expect(stepWords(step({ kind: KeepGoingStepKind.SUGGEST, state: KeepGoingStepState.READY }), "blog")).toBe("Next: ask blog for tasks now.");
    expect(stepWords(step({ kind: KeepGoingStepKind.SUGGEST, state: KeepGoingStepState.SENT }), "blog")).toBe("Asked blog for tasks.");
    expect(stepWords(step({ kind: KeepGoingStepKind.RETRY, state: KeepGoingStepState.DONE }), "blog")).toBe("");
    expect(stepWords(step({ kind: KeepGoingStepKind.NUDGE, state: KeepGoingStepState.READY }), "blog")).toBe("");
  });

  it("marks what Semper sent, never as the person's", () => {
    expect(sentByKeepGoing(KeepGoingStepKind.START)).toBe("Semper sent this. Keep going: next task");
    expect(sentByKeepGoing(KeepGoingStepKind.NUDGE)).toBe("Semper sent this. Keep going: no progress");
    expect(sentByKeepGoing(KeepGoingStepKind.UNANSWERED)).toBe("Semper sent this. Keep going: no answer yet");
    expect(sentByKeepGoing(KeepGoingStepKind.UNSPECIFIED)).toBe("");
  });

  it("says Stop and Stop all turn it off", () => {
    expect(stopLine(kg())).toBe("Stop also turns Keep going off.");
    expect(stopLine(kg({ on: false }))).toBe("");
    const snap = create(GetSnapshotResponseSchema, { keepGoing: [kg(), kg({ botKey: "hermes:builder" }), kg({ botKey: "x:y", on: false })] });
    expect(stopAllLine(snap)).toBe("Stop all also turns Keep going off for the 2 agents that keep going.");
    expect(keepGoingOf(snap, "hermes:builder")?.botKey).toBe("hermes:builder");
    expect(stopAllLine(create(GetSnapshotResponseSchema, {}))).toBe("");
  });

  it("labels the top bar", () => {
    expect(keepGoingBadge(undefined)).toBe("Keep going");
    expect(keepGoingBadge(kg())).toBe("Keep going: on");
    expect(keepGoingBadge(kg({ rest: KeepGoingRest.CAP }))).toBe("Keep going: resting");
    expect(keepGoingBadge(kg({ stuckSince: at(9, 5) }))).toBe("Keep going: stuck");
  });
});
