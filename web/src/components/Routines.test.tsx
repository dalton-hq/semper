import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import {
  ActionState,
  ActionStatusSchema,
  ActOnRoutineResponseSchema,
  BotHealth,
  BotSchema,
  GetSnapshotResponseSchema,
  RoutineAction,
  RoutineRunState,
  RoutineState,
  RunTrigger,
  type ActOnRoutineRequestSchema,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const ago = (h: number) => timestampFromDate(new Date(now.getTime() - h * 3_600_000));

const builder = create(BotSchema, {
  botKey: "claude:agent_1",
  provider: "claude",
  providerBotId: "agent_1",
  name: "Builder",
  health: BotHealth.IDLE,
  receiptCompliance: -1,
  routines: [
    {
      id: "depl_1",
      name: "Nightly build",
      schedule: "0 2 * * *",
      timeZone: "UTC",
      state: RoutineState.ACTIVE,
      nextRunAt: timestampFromDate(new Date(now.getTime() + 17 * 3_600_000)),
      actions: [RoutineAction.RUN_NOW, RoutineAction.PAUSE],
      openUrl: "https://platform.claude.com/workspaces/default/deployments",
      prompt: "Run the nightly build and post a summary.",
      runs: [
        { id: "drun_2", at: ago(7), trigger: RunTrigger.SCHEDULE, state: RoutineRunState.STARTED, runId: "run_x" },
        { id: "drun_1", at: ago(31), trigger: RunTrigger.SCHEDULE, state: RoutineRunState.FAILED, error: "its environment was archived" },
      ],
    },
  ],
});

const task = create(BotSchema, {
  botKey: "claude-desktop:daily-review",
  provider: "claude-desktop",
  providerBotId: "daily-review",
  name: "daily-review",
  health: BotHealth.IDLE,
  receiptCompliance: -1,
  routines: [
    {
      id: "daily-review",
      name: "daily-review",
      scheduleNote: "Set in Claude Desktop",
      state: RoutineState.UNKNOWN,
      cannotStart: "Claude Desktop starts local tasks on its own, while the app is open. Semper cannot start them.",
      openUrl: "https://code.claude.com/docs/en/desktop-scheduled-tasks#manage-scheduled-tasks",
      runs: [{ id: "s1", at: ago(2), state: RoutineRunState.SEEN, inferred: true }],
    },
  ],
});

function withRoutines(calls: MessageInitShape<typeof ActOnRoutineRequestSchema>[]): SemperData {
  const base = demoData(now);
  return {
    ...base,
    async getSnapshot(req) {
      const s = await base.getSnapshot(req);
      return create(GetSnapshotResponseSchema, { ...s, bots: [...s.bots, builder, task] });
    },
    async actOnRoutine(req) {
      calls.push(req);
      return create(ActOnRoutineResponseSchema, {
        status: create(ActionStatusSchema, { clientRequestId: req.clientRequestId, routineId: req.routineId, routineAction: req.action, state: ActionState.QUEUED }),
      });
    },
  };
}

async function details(botKey: string, data: SemperData, sendHoldMs?: number) {
  const history = createMemoryHistory({ initialEntries: [`/agent/${botKey}`] });
  render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />);
  fireEvent.click(await screen.findByRole("button", { name: "Details" }));
  return screen.getByRole("complementary", { name: /details$/ });
}

describe("Routines in the Details panel", () => {
  afterEach(() => window.localStorage.clear());

  it("shows a deployment's schedule, next run, what it asks and its runs, linked to the thread", async () => {
    const panel = await details("claude:agent_1", withRoutines([]));
    const card = within(panel).getByRole("group", { name: "Nightly build" });
    expect(within(card).getByText("Every day at 02:00 (UTC)")).toBeTruthy();
    expect(within(card).getByText(/^Next run /)).toBeTruthy();
    expect(within(card).getByText("On")).toBeTruthy();
    expect(within(card).getByText("Run the nightly build and post a summary.")).toBeTruthy();
    const runs = within(card).getByRole("list", { name: "Nightly build runs" });
    const link = within(runs).getByRole("link");
    expect(link.getAttribute("href")).toBe("/run/run_x");
    expect(within(runs).getByText(/Could not start: its environment was archived/)).toBeTruthy();
    expect(within(card).getByRole("link", { name: "Open in Claude Console" }).getAttribute("href")).toBe(
      "https://platform.claude.com/workspaces/default/deployments",
    );
  });

  it("holds Run now for the Undo window, sends it once after, and Undo sends nothing", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const calls: MessageInitShape<typeof ActOnRoutineRequestSchema>[] = [];
      window.localStorage.setItem("semper.routinePause", "on");
      const panel = await details("claude:agent_1", withRoutines(calls), 5_000);
      const card = within(panel).getByRole("group", { name: "Nightly build" });

      fireEvent.click(within(card).getByRole("button", { name: "Run now" }));
      expect(within(card).getByText(/^Running Nightly build in \d s$/)).toBeTruthy();
      fireEvent.click(within(card).getByRole("button", { name: "Undo" }));
      await act(async () => {
        await vi.advanceTimersByTimeAsync(6_000);
      });
      expect(calls).toHaveLength(0);

      fireEvent.click(within(card).getByRole("button", { name: "Pause" }));
      await act(async () => {
        await vi.advanceTimersByTimeAsync(6_000);
      });
      expect(calls).toHaveLength(1);
      expect(calls[0]).toMatchObject({ botKey: "claude:agent_1", routineId: "depl_1", action: RoutineAction.PAUSE });
      expect(within(card).getByRole("status").textContent).toBe("Asked Claude to pause Nightly build. Waiting for Claude.");
    } finally {
      vi.useRealTimers();
    }
  });

  it("says plainly that Semper cannot start a local task, marks its runs inferred, and offers no button to start it", async () => {
    const panel = await details("claude-desktop:daily-review", withRoutines([]));
    const card = within(panel).getByRole("group", { name: "daily-review" });
    expect(within(card).getByText(/Semper cannot start them/)).toBeTruthy();
    expect(within(card).getByText("inferred")).toBeTruthy();
    expect(within(card).getByText("On or off in Claude Desktop")).toBeTruthy();
    expect(within(card).queryByRole("button", { name: "Run now" })).toBeNull();
    expect(within(card).getByRole("link", { name: "How Claude Desktop runs it" })).toBeTruthy();
  });

  it("shows nothing for an agent without routines", async () => {
    const panel = await details("claude:demo-blog", withRoutines([]));
    expect(within(panel).queryByRole("heading", { name: "Routines" })).toBeNull();
  });

  it("shows a platform's own routine in the same section, with its own actions", async () => {
    window.localStorage.setItem("semper.routinePause", "on");
    const panel = await details("claude:demo-inbox", withRoutines([]));
    const card = within(panel).getByRole("group", { name: "Inbox sweep" });
    expect(within(card).getByText("Every 2 hours")).toBeTruthy();
    expect(within(card).getByText(/^Last ran /)).toBeTruthy();
    expect(within(card).getAllByRole("button").map((b) => b.textContent)).toEqual(["Run now", "Pause"]);
  });

  it("offers Pause and Resume only once they are turned on in Settings, and says where", async () => {
    const panel = await details("claude:demo-inbox", withRoutines([]));
    const card = within(panel).getByRole("group", { name: "Inbox sweep" });
    expect(within(card).getAllByRole("button").map((b) => b.textContent)).toEqual(["Run now"]);
    expect(within(card).getByText("Pausing and resuming routines from Semper is off. Turn it on in Settings, Sending.")).toBeTruthy();
  });
});

describe("A Claude Desktop local task's thread", () => {
  it("has no composer: it says Semper cannot start the task, and where to run it", async () => {
    const history = createMemoryHistory({ initialEntries: ["/agent/claude-desktop:daily-review"] });
    render(<App data={withRoutines([])} since={since} now={now} history={history} demo />);
    expect(await screen.findByText(/Claude Desktop starts this task on its own/)).toBeTruthy();
    expect(screen.queryByRole("textbox")).toBeNull();
  });
});
