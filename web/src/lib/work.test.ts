import { describe, expect, it } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  AskSchema,
  RoutineSchema,
  RoutineState,
  RunStarterSchema,
  RunUsageSchema,
  ToolStepSchema,
} from "../gen/semper/v1/semper_pb";
import { agentTokenWords, nextRunWords, roughCount, runWork, starterLabel, starterWords, tokenDetail, tokenWords, workLine } from "./work";
import { MessageRole, RunState, message, run, today, ts } from "../test/build";

type StepInit = MessageInitShape<typeof ToolStepSchema>;
const step = (s: StepInit) => create(ToolStepSchema, s);
const note = (id: string, text: string, at: Date, steps: StepInit[]) => message("r", id, MessageRole.SYSTEM, text, at, { steps: steps.map(step) });

describe("runWork", () => {
  const done = run("builder", { id: "r", opened: today(2, 0), closed: today(2, 4) });

  it("pairs each result with its call and counts the calls", () => {
    const msgs = [
      message("r", "u1", MessageRole.USER, "Run the nightly build.", today(2, 0)),
      note("c1", "Used read", today(2, 0, 8), [{ tool: "read", target: "package.json", callId: "c1" }]),
      note("c2", "read finished", today(2, 0, 9), [{ tool: "read", callId: "c1", result: true }]),
      note("c3", "Used bash", today(2, 0, 20), [{ tool: "bash", target: "npm run build", callId: "c3" }]),
      note("c4", "bash failed", today(2, 1), [{ tool: "bash", callId: "c3", result: true, failed: true }]),
      message("r", "b1", MessageRole.BOT, "The build failed.", today(2, 4)),
    ];
    const w = runWork(done, msgs)!;
    expect(w.steps.map((s) => [s.tool, s.target, s.failed, s.notes.map((n) => n.entryId)])).toEqual([
      ["read", "package.json", false, ["c1", "c2"]],
      ["bash", "npm run build", true, ["c3", "c4"]],
    ]);
    expect([...w.folded]).toEqual(["c1", "c2", "c3", "c4"]);
    expect(w.words).toBe("Worked 4 min, 2 steps");
    expect(w.tokens).toBe("");
    expect(workLine(w)).toBe("Worked 4 min, 2 steps");
  });

  it("never folds an ask or the agent's words, but lists the steps a message with words made", () => {
    const ask = create(AskSchema, { kind: "permission", entryId: "a1" });
    const msgs = [
      message("r", "b1", MessageRole.BOT, "Looking it up.", today(2, 0), { steps: [step({ tool: "web_search", target: "bundlers", callId: "t1" })] }),
      message("r", "a1", MessageRole.APPROVAL, "May I run rm?", today(2, 1), { ask, steps: [step({ tool: "bash", callId: "t2" })] }),
      message("r", "n1", MessageRole.SYSTEM, "Context compacted", today(2, 2)),
    ];
    const w = runWork(done, msgs)!;
    expect(w.steps.map((s) => s.tool)).toEqual(["web_search", "bash"]);
    expect(w.folded.size).toBe(0);
  });

  it("keeps a result whose call it never saw as a row of its own", () => {
    const w = runWork(done, [note("c9", "bash finished", today(2, 1), [{ tool: "bash", callId: "gone", result: true }])])!;
    expect(w.steps).toHaveLength(1);
    expect(w.words).toBe("Worked 4 min, 1 step");
  });

  it("says how far an open run got", () => {
    const open = run("builder", { id: "r", opened: today(2, 0), state: RunState.RUNNING });
    expect(runWork(open, [note("c1", "Used bash", today(2, 1), [{ tool: "bash", callId: "c1" }])])?.words).toBe("1 step so far");
  });

  it("shows the tokens alone when the provider shared counts but no steps", () => {
    const used = create(RunUsageSchema, { inputTokens: 12000n, outputTokens: 437n });
    const w = runWork({ ...done, usage: used }, [message("r", "b1", MessageRole.BOT, "Done.", today(2, 4))])!;
    expect(w.steps).toEqual([]);
    expect(workLine(w)).toBe("About 12,400 tokens");
    expect(w.tokenDetail).toBe("12,000 in, 437 out");
  });

  it("has no line when the provider shared nothing", () => {
    expect(runWork(done, [message("r", "b1", MessageRole.BOT, "Done.", today(2, 4))])).toBeUndefined();
    expect(runWork(done, [])).toBeUndefined();
  });
});

describe("tokens", () => {
  it.each([
    [0, "0"],
    [999, "999"],
    [1234, "1,230"],
    [12437, "12,400"],
    [30718, "30,700"],
    [1_234_567, "1,230,000"],
  ])("rounds %d to %s", (n, want) => {
    expect(roughCount(n)).toBe(want);
  });

  it("counts cached tokens too, and says what each count was", () => {
    const u = create(RunUsageSchema, { inputTokens: 17600n, outputTokens: 830n, cacheReadTokens: 12288n, cacheWriteTokens: 512n });
    expect(tokenWords(u)).toBe("About 31,200 tokens");
    expect(tokenDetail(u)).toBe("17,600 in, 830 out, 12,288 read from cache, 512 written to cache");
    expect(tokenWords(undefined)).toBe("");
    expect(tokenWords(create(RunUsageSchema, {}))).toBe("");
  });
});

describe("starterWords", () => {
  const r = run("builder", { opened: today(2, 0) });
  it("names the routine or the hook that started a run, and nothing it could not match", () => {
    expect(starterWords({ ...r, startedBy: create(RunStarterSchema, { kind: "routine", id: "depl_1", name: "Nightly build" }) })).toBe("Nightly build");
    expect(starterWords({ ...r, startedBy: create(RunStarterSchema, { kind: "hook", id: "h1", name: "deploy-done" }) })).toBe("deploy-done");
    expect(starterWords({ ...r, startedBy: create(RunStarterSchema, { kind: "routine", id: "depl_1", name: " " }) })).toBe("");
    expect(starterWords(r)).toBe("");
  });
});

describe("starterLabel", () => {
  const r = run("builder", { opened: today(2, 0) });
  const names = new Map([["h1", "Reader mail, renamed"]]);
  it("says who started a run on its divider: the routine after the trigger, a hook by the name it had when it fired", () => {
    expect(starterLabel({ ...r, startedBy: create(RunStarterSchema, { kind: "routine", id: "depl_1", name: "Nightly build" }) }, "Scheduled", names)).toBe("Scheduled: Nightly build");
    expect(starterLabel({ ...r, hookId: "h1", startedBy: create(RunStarterSchema, { kind: "hook", id: "h1", name: "Reader mail" }) }, "Event", names)).toBe("Hook: Reader mail");
    expect(starterLabel(r, "Scheduled", names)).toBe("Scheduled");
  });
  it("names a hook by its name now when the run did not keep one, and says Hook once it is gone", () => {
    expect(starterLabel({ ...r, hookId: "h1" }, "Event", names)).toBe("Hook: Reader mail, renamed");
    expect(starterLabel({ ...r, hookId: "h_gone" }, "Event", names)).toBe("Hook");
  });
});

describe("nextRunWords", () => {
  const now = today(6, 0);
  const routine = (name: string, at: Date | undefined, state = RoutineState.ACTIVE) => create(RoutineSchema, { name, state, nextRunAt: at ? ts(at) : undefined });
  const inDays = (days: number, hour: number) => {
    const d = today(hour, 0);
    d.setDate(d.getDate() + days);
    return d;
  };

  it("names the routine that runs first, and when", () => {
    expect(nextRunWords([routine("Weekly digest", inDays(3, 9)), routine("Daily brief", today(7, 0))], now)).toBe("Next: Daily brief at 07:00");
    expect(nextRunWords([routine("Nightly build", inDays(1, 2))], now)).toBe("Next: Nightly build tomorrow at 02:00");
    expect(nextRunWords([routine("Weekly digest", inDays(3, 9))], now)).toMatch(/^Next: Weekly digest (Sun|Mon|Tue|Wed|Thu|Fri|Sat) at 09:00$/);
    expect(nextRunWords([routine("Monthly report", inDays(20, 9))], now)).toMatch(/^Next: Monthly report \d+ \w+ at 09:00$/);
  });

  it("skips a paused routine, one with no next time, and a time already past", () => {
    expect(nextRunWords([routine("Paused", today(7, 0), RoutineState.PAUSED), routine("No time", undefined), routine("Late", today(5, 0))], now)).toBe("");
    expect(nextRunWords([], now)).toBe("");
  });
});

describe("agentTokenWords", () => {
  const u = (n: bigint) => create(RunUsageSchema, { inputTokens: n });
  it("says the last 7 and 30 days, and nothing when nothing was reported", () => {
    expect(agentTokenWords({ last7Days: u(31230n), last30Days: u(64010n) })).toBe("About 31,200 in 7 days, 64,000 in 30 days");
    expect(agentTokenWords({ last30Days: u(5000n) })).toBe("None in 7 days, about 5,000 in 30 days");
    expect(agentTokenWords({})).toBe("");
  });
});
