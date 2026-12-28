import { describe, expect, it } from "vitest";
import { agentLight, agentLightWords, agentStateWords, deadlineRecord, isAway, reportRecord, workingNow } from "./agents";
import { BotHealth, DutyWindowState, RunSource, RunState, bot, duty, run, today, windowAt, yesterday } from "../test/build";

describe("workingNow (DECISIONS 204, 270)", () => {
  it("is an agent running, at work, or mid-run whatever its light", () => {
    expect(workingNow(bot("a", BotHealth.WORKING))).toBe(true);
    expect(workingNow(bot("a", BotHealth.IDLE, { running: true }))).toBe(true);
    // Its run waits on a question: Needs you, still mid-run.
    expect(workingNow(bot("a", BotHealth.NEEDS_YOU, { openRunId: "run-1" }))).toBe(true);
    expect(workingNow(bot("a", BotHealth.MISSED, { openRunId: "run-1" }))).toBe(true);
    expect(workingNow(bot("a", BotHealth.DEGRADED, { openRunId: "run-1" }))).toBe(true);
  });

  it("is never an agent with no run, a group, or one gone", () => {
    expect(workingNow(bot("a", BotHealth.NEEDS_YOU))).toBe(false);
    expect(workingNow(bot("a", BotHealth.IDLE))).toBe(false);
    expect(workingNow(bot("a", BotHealth.WORKING, { isGroup: true }))).toBe(false);
    expect(workingNow(bot("a", BotHealth.WORKING, { gone: true, openRunId: "run-1" }))).toBe(false);
  });
});

describe("agentLight", () => {
  it("draws the health, and the last run's light when idle", () => {
    expect(agentLight(bot("a", BotHealth.NEEDS_YOU))).toBe("needs");
    expect(agentLight(bot("a", BotHealth.MISSED))).toBe("missed");
    expect(agentLight(bot("a", BotHealth.WORKING))).toBe("working");
    expect(agentLight(bot("a", BotHealth.DEGRADED))).toBe("quiet");
    expect(agentLight(bot("a", BotHealth.IDLE))).toBe("quiet");
    expect(agentLight(bot("a", BotHealth.IDLE), run("a", { opened: today(8), state: RunState.FAILED }))).toBe("failed");
    expect(agentLight(bot("a", BotHealth.IDLE), run("a", { opened: today(8) }))).toBe("ran");
  });
});

describe("agentStateWords", () => {
  it("puts the state in words for the agent screen", () => {
    expect(agentStateWords(bot("a", BotHealth.NEEDS_YOU, { openInterrupts: 2 }), undefined)).toBe("2 things need you");
    expect(agentStateWords(bot("a", BotHealth.NEEDS_YOU, { openInterrupts: 1 }), undefined)).toBe("needs you");
    expect(agentStateWords(bot("a", BotHealth.MISSED), undefined)).toBe("missed a deadline");
    expect(agentStateWords(bot("a", BotHealth.WORKING), undefined)).toBe("working now");
    expect(agentStateWords(bot("a", BotHealth.IDLE), run("a", { opened: today(8, 12) }))).toBe("idle");
    expect(agentStateWords(bot("a", BotHealth.IDLE), undefined)).toBe("has not run yet");
    expect(agentStateWords(bot("a", BotHealth.DEGRADED), undefined)).toBe("Semper cannot read it right now");
  });
});

describe("deadlineRecord", () => {
  it("counts met and waived windows as on time, out of the decided ones", () => {
    const d = duty("standup", "notes", "Team notes", [
      windowAt(yesterday(8, 30), DutyWindowState.MET),
      windowAt(yesterday(8, 31), DutyWindowState.WAIVED),
      windowAt(yesterday(8, 32), DutyWindowState.MISSED),
      windowAt(today(8, 30), DutyWindowState.PENDING),
    ]);
    expect(deadlineRecord([d])).toEqual({ onTime: 2, total: 3 });
  });
});

describe("reportRecord", () => {
  it("counts the last 20 closed runs that carried a report", () => {
    const runs = [
      run("a", { opened: today(1), source: RunSource.RECEIPT }),
      run("a", { opened: today(2), source: RunSource.INFERRED, state: RunState.SETTLED }),
      run("a", { opened: today(3), source: RunSource.RECEIPT }),
      run("a", { opened: today(4), state: RunState.RUNNING, source: RunSource.INFERRED }),
    ];
    expect(reportRecord(runs, 0.5)).toBe("2 of its last 3 runs");
    expect(reportRecord([], -1)).toBe("No finished run yet");
  });

  it("falls back to the 30 day share when Semper has no closed runs at hand", () => {
    expect(reportRecord([run("a", { opened: today(4), state: RunState.WAITING_HUMAN })], 0.85)).toBe(
      "85% of its runs in the last 30 days",
    );
  });
});

describe("an agent whose platform is not connected (DECISIONS 321)", () => {
  it("has a quiet light and says so, whatever its last run", () => {
    const b = bot("blog", BotHealth.NOT_CONNECTED);
    const failed = run("blog", { opened: today(8), closed: today(8, 5), state: RunState.FAILED });
    expect([agentLight(b, failed), agentLightWords(b, failed), agentStateWords(b, failed)]).toEqual(["quiet", "Semper is not connected to Hermes", "not connected"]);
    expect(isAway(b)).toBe(true);
    expect(isAway(bot("blog", BotHealth.NOT_CONNECTED, { gone: true }))).toBe(false);
    expect(isAway(bot("blog"))).toBe(false);
  });
});
