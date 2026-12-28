import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";
import {
  RoutineAction,
  RoutineRunSchema,
  RoutineRunState,
  RoutineSchema,
  RoutineState,
  RunTrigger,
} from "../gen/semper/v1/semper_pb";
import {
  actionLabel,
  openLabel,
  routineDoing,
  routineLight,
  routineNoRuns,
  routineRunLight,
  routineRunWords,
  routineSchedule,
  routineStateWords,
  routineVerbKey,
  routineWords,
} from "./routines";
import { runWhen } from "./runs";
import { verbLine, type LocalVerb } from "./verbs";
import { Verb } from "../gen/semper/v1/semper_pb";

const now = new Date("2026-11-15T09:00:00Z");

describe("routine words and lights", () => {
  it("says the schedule at its time, in its zone, or the provider's note", () => {
    expect(routineSchedule(create(RoutineSchema, { schedule: "0 2 * * *", timeZone: "UTC" }))).toBe("Every day at 02:00 (UTC)");
    expect(routineSchedule(create(RoutineSchema, { schedule: "0 9 1 * *", timeZone: "Asia/Jerusalem" }))).toBe("0 9 1 * * (Asia/Jerusalem)");
    expect(routineSchedule(create(RoutineSchema, { scheduleNote: "Set in Claude Desktop" }))).toBe("Set in Claude Desktop");
    expect(routineSchedule(create(RoutineSchema, {}))).toBe("No schedule Semper can read");
  });

  it("draws a paused routine quiet and says why; an unknown state says so", () => {
    expect(routineLight(create(RoutineSchema, { state: RoutineState.ACTIVE }))).toBe("ran");
    expect(routineLight(create(RoutineSchema, { state: RoutineState.PAUSED }))).toBe("quiet");
    expect(routineLight(create(RoutineSchema, { state: RoutineState.PAUSED, pausedReason: "Claude paused it: its environment was archived" }))).toBe("failed");
    expect(routineStateWords(create(RoutineSchema, { state: RoutineState.ACTIVE }), "hermes")).toBe("On");
    expect(routineStateWords(create(RoutineSchema, { state: RoutineState.PAUSED }), "claude")).toBe("Paused");
    expect(routineStateWords(create(RoutineSchema, { state: RoutineState.UNKNOWN }), "claude-desktop")).toBe("On or off in Claude Desktop");
    expect(routineStateWords(create(RoutineSchema, { state: RoutineState.UNKNOWN }), "hermes")).toBe("Hermes does not say if it is on");
  });

  it("says each run in words, with inferred ones marked", () => {
    const atDate = new Date("2026-11-15T07:00:00Z");
    const at = timestampFromDate(atDate);
    const when = runWhen(atDate, now);
    const started = create(RoutineRunSchema, { at, state: RoutineRunState.STARTED, trigger: RunTrigger.SCHEDULE, runId: "run_1" });
    expect(routineRunLight(started)).toBe("ran");
    expect(routineRunWords(started, now)).toBe(`On schedule, ${when}`);
    const failed = create(RoutineRunSchema, { at, state: RoutineRunState.FAILED, trigger: RunTrigger.USER, error: "its environment was archived" });
    expect(routineRunLight(failed)).toBe("failed");
    expect(routineRunWords(failed, now)).toBe(`Started by hand, ${when}. Could not start: its environment was archived`);
    expect(routineRunWords(create(RoutineRunSchema, { at, state: RoutineRunState.FAILED }), now)).toBe(`${when}. Could not start: Claude did not say why`);
    // One whose session started and then failed: the thread says why.
    const died = create(RoutineRunSchema, { at, state: RoutineRunState.FAILED, trigger: RunTrigger.SCHEDULE, runId: "run_1" });
    expect(routineRunLight(died)).toBe("failed");
    expect(routineRunWords(died, now)).toBe(`On schedule, ${when}. Failed`);
    const seen = create(RoutineRunSchema, { at, state: RoutineRunState.SEEN, inferred: true });
    expect(routineRunLight(seen)).toBe("quiet");
    expect(routineRunWords(seen, now)).toBe(when);
    // A Hermes job's run started and then failed: Hermes says why it failed, not that it could not start.
    const hermes = create(RoutineRunSchema, { at, state: RoutineRunState.FAILED, error: "Network unreachable" });
    expect(routineRunWords(hermes, now, "hermes")).toBe(`${when}. Failed: Network unreachable`);
    expect(routineRunWords(create(RoutineRunSchema, { at, state: RoutineRunState.FAILED }), now, "hermes")).toBe(`${when}. Failed: Hermes did not say why`);
  });

  it("names the actions and where to manage a routine", () => {
    expect(actionLabel(RoutineAction.RUN_NOW)).toBe("Run now");
    expect(actionLabel(RoutineAction.PAUSE)).toBe("Pause");
    expect(actionLabel(RoutineAction.RESUME)).toBe("Resume");
    expect(openLabel("claude")).toBe("Open in Claude Console");
    expect(openLabel("claude-desktop")).toBe("How Claude Desktop runs it");
    expect(openLabel("hermes")).toBe("Open its app");
  });

  it("says when a routine without runs last ran, or how far back Semper looked", () => {
    const clock = (d: Date) => d.toISOString();
    const last = new Date("2026-11-15T07:00:00Z");
    expect(routineNoRuns(create(RoutineSchema, { lastRunAt: timestampFromDate(last) }), "hermes", now, clock)).toBe(`Last ran ${last.toISOString()}`);
    expect(routineNoRuns(create(RoutineSchema, {}), "claude", now, clock)).toBe("No runs in the last 7 days.");
    expect(routineNoRuns(create(RoutineSchema, {}), "claude-desktop", now, clock)).toBe("No runs found in the last 30 days.");
    expect(routineNoRuns(create(RoutineSchema, {}), "openai-dots", now, clock)).toBe("");
    expect(routineNoRuns(create(RoutineSchema, {}), "hermes", now, clock)).toBe("Hermes has not run it yet.");
  });
});

describe("a routine action's lines", () => {
  const verb = (over: Partial<LocalVerb>): LocalVerb => ({
    key: routineVerbKey("claude:agent_1", "depl_1"),
    verb: Verb.ROUTINE,
    doing: routineDoing(RoutineAction.RUN_NOW, "Nightly build"),
    clientRequestId: "req-1",
    phase: "queued",
    at: now,
    error: "",
    note: "",
    words: routineWords(RoutineAction.RUN_NOW, "Nightly build", "claude"),
    ...over,
  });

  it("holds as what it does, one key per routine", () => {
    expect(routineVerbKey("hermes:a1", "auto-1")).toBe("routine:hermes:a1:auto-1");
    expect(routineDoing(RoutineAction.RUN_NOW, "Daily digest")).toBe("Running Daily digest");
    expect(routineDoing(RoutineAction.PAUSE, "Daily digest")).toBe("Pausing Daily digest");
    expect(routineDoing(RoutineAction.RESUME, "Daily digest")).toBe("Resuming Daily digest");
  });

  it("never claims an effect Semper did not see", () => {
    expect(verbLine(verb({}), "", "", "Claude")).toBe("Asked Claude to run Nightly build. Waiting for Claude.");
    expect(verbLine(verb({ phase: "delivered" }), "", "", "Claude")).toBe("Claude took it. The run shows here once Semper reads it.");
    const pause = routineWords(RoutineAction.PAUSE, "Daily digest", "hermes");
    expect(verbLine(verb({ words: pause }), "", "", "Hermes")).toBe("Asked Hermes to pause Daily digest. Waiting for Hermes.");
    expect(verbLine(verb({ words: pause, phase: "delivered" }), "", "", "Hermes")).toBe("Hermes took it.");
    expect(verbLine(verb({ words: pause, phase: "rejected", error: "this routine is off" }), "", "", "Hermes")).toBe("Not paused: this routine is off.");
    expect(verbLine(verb({ words: routineWords(RoutineAction.RESUME, "Daily digest", "hermes"), phase: "rejected", error: "" }), "", "", "Hermes")).toBe(
      "Not resumed: Hermes refused it.",
    );
    expect(verbLine(verb({ phase: "unknown" }), "", "", "Claude")).toBe("Semper could not confirm it. Check in Claude before trying again.");
  });
});
