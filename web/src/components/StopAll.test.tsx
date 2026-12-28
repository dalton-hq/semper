import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import {
  ActionState,
  BotHealth,
  BotSchema,
  Client,
  GetSnapshotResponseSchema,
  PreviewStopAllResponseSchema,
  type Bot,
  type StopAgentsRequest,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { setRoutinePause } from "../lib/routinePause";
import { today } from "../test/build";
import { stopLead, stopRequest, stopWords } from "./StopAll";

// Stop all (DECISIONS 204): a review of who works now, then exactly that list.

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  vi.useRealTimers();
  window.localStorage.clear();
  setRoutinePause(false);
});

function renderAt(path: string, data: SemperData, sendHoldMs?: number) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />) };
}

function spied(data: SemperData = demoData(now, { answerDeliverMs: 50 })) {
  const stopAgents = vi.fn((req: Parameters<SemperData["stopAgents"]>[0]) => data.stopAgents(req));
  return { data: { ...data, stopAgents }, stopAgents };
}

async function review(): Promise<HTMLElement> {
  return screen.findByRole("dialog", { name: "Stop all agents" });
}

/** The demo where no agent working now can be stopped from Semper. */
function cannotStop(): SemperData {
  const demo = demoData(now);
  return {
    ...demo,
    async previewStopAll(req, opts) {
      const res = await demo.previewStopAll(req, opts);
      res.targets = res.targets.map((t) => ({ ...t, canStop: false, whyNot: `Semper cannot stop it. Open ${t.appName}.` }));
      return res;
    },
  };
}

/** One agent's row in the review. */
async function row(d: HTMLElement, name: string): Promise<HTMLElement> {
  return (await within(d).findByText(name)).closest("li") as HTMLElement;
}

describe("Stop all's lead line (DECISIONS 246)", () => {
  it("counts only the agents Semper can stop, and says so when it can stop none", () => {
    expect(stopLead(3, 3)).toBe("This stops these 3 agents only, never one that starts later.");
    expect(stopLead(1, 1)).toBe("This stops this agent only, never one that starts later.");
    expect(stopLead(3, 2)).toBe("This stops 2 of these 3 agents only, never one that starts later. Semper cannot stop the other from here.");
    expect(stopLead(4, 1)).toBe("This stops 1 of these 4 agents only, never one that starts later. Semper cannot stop the others from here.");
    expect(stopLead(1, 0)).toBe("Semper cannot stop this agent from here. Open its app to stop it.");
    expect(stopLead(2, 0)).toBe("Semper cannot stop these 2 agents from here. Open each one's app to stop it.");
  });

  it("never says it stops an agent Semper cannot stop", async () => {
    renderAt("/stop", cannotStop());
    const d = await review();
    await within(d).findAllByText(/Semper cannot stop it/);
    expect(within(d).queryByText(/This stops/)).toBeNull();
    expect(within(d).getByText(/Semper cannot stop these 4 agents from here\. Open each one's app to stop it\./)).toBeTruthy();
  });
});

describe("Stop all's review", () => {
  it("lists each agent working now, what it does and what Semper will do, for these agents only", async () => {
    renderAt("/stop", demoData(now));
    const d = await review();
    const inbox = await row(d, "inbox");
    expect(within(inbox).getByText("A customer asked about the outage. I drafted a reply.")).toBeTruthy();
    expect(within(inbox).getByText("Semper will stop it.")).toBeTruthy();
    expect(within(d).getByText(/never one that starts later/)).toBeTruthy();
    // Pausing routines is off in Settings: they stay on, and it says where to turn it on.
    expect(within(d).getByText(/Inbox sweep/).textContent).toContain("Stays on.");
    expect(within(d).getByText(/turn on pausing routines in Settings, Sending/)).toBeTruthy();
    expect(within(d).queryByRole("checkbox", { name: "Pause their routines too" })).toBeNull();
    expect(within(d).getByRole("button", { name: "Stop 3 agents" })).toBeTruthy();
  });

  it("lists an agent mid-run whose question waits, and stops it (DECISIONS 270)", async () => {
    const { data, stopAgents } = spied();
    renderAt("/stop", data, 0);
    const d = await review();
    // social's run waits on its approval: Needs you, and still in the middle of a run.
    const social = (await within(d).findByText("social")).closest("li")!;
    expect(within(social as HTMLElement).getByText("Semper will stop it.")).toBeTruthy();
    fireEvent.click(within(d).getByRole("button", { name: "Stop 3 agents" }));
    await waitFor(() => expect(stopAgents).toHaveBeenCalledTimes(1));
    const req = stopAgents.mock.calls[0]![0] as StopAgentsRequest;
    expect(req.agents.map((a) => a.botKey)).toContain("hermes:demo-social");
    expect(await within(social as HTMLElement).findByText("Stopped.", {})).toBeTruthy();
  });

  it("sends one StopAgents with exactly the list, then says what happened, honestly", async () => {
    // "Asked to stop" shows until the demo delivers: long enough for a busy machine to see it.
    const { data, stopAgents } = spied(demoData(now, { answerDeliverMs: 1_000 }));
    renderAt("/stop", data, 0);
    const d = await review();
    fireEvent.click(await within(d).findByRole("button", { name: "Stop 3 agents" }));
    await waitFor(() => expect(stopAgents).toHaveBeenCalledTimes(1));
    const req = stopAgents.mock.calls[0]![0] as StopAgentsRequest;
    expect(req.client).toBe(Client.BROWSER);
    expect(req.clientRequestId).not.toBe("");
    // Needs you first, as the sidebar's Active, then the one at work.
    expect(req.agents.map((a) => [a.botKey, a.pauseRoutineIds.length])).toEqual([
      ["hermes:demo-social", 0],
      ["hermes:demo-muninn", 0],
      ["claude:demo-inbox", 0],
    ]);
    const inbox = await row(d, "inbox");
    expect(await within(inbox).findByText("Asked to stop. Waiting for Claude.")).toBeTruthy();
    // Once a read shows it no longer works: stopped.
    expect(await within(inbox).findByText("Stopped.", {})).toBeTruthy();
    fireEvent.click(within(d).getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Stop all agents" })).toBeNull());
  });

  it("says Stop all turns Keep going off, and it does (DECISIONS 291)", async () => {
    const demo = demoData(now, { answerDeliverMs: 50 });
    await demo.setKeepGoing({ botKey: "claude:demo-blog", on: true });
    await demo.setKeepGoing({ botKey: "hermes:demo-research", on: true });
    renderAt("/stop", demo, 0);
    const d = await review();
    expect(await within(d).findByText("Stop all also turns Keep going off for the 2 agents that keep going.")).toBeTruthy();
    fireEvent.click(await within(d).findByRole("button", { name: "Stop 3 agents" }));
    await waitFor(async () => {
      const snap = await demo.getSnapshot({});
      expect(snap.keepGoing.filter((k) => k.on)).toEqual([]);
    });
  });

  it("holds for the Undo window, and Undo stops nothing", async () => {
    const { data, stopAgents } = spied();
    renderAt("/stop", data);
    const d = await review();
    const stop = await within(d).findByRole("button", { name: "Stop 3 agents" });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(stop);
    expect(within(d).getByText("Stopping 3 agents in 5 s")).toBeTruthy();
    fireEvent.click(within(d).getByRole("button", { name: "Undo" }));
    act(() => vi.advanceTimersByTime(10_000));
    expect(stopAgents).not.toHaveBeenCalled();
    expect(within(d).getByRole("button", { name: "Stop 3 agents" })).toBeTruthy();
  });

  it("closing the window in the Undo window stops nothing", async () => {
    const { data, stopAgents } = spied();
    renderAt("/stop", data);
    const d = await review();
    const stop = await within(d).findByRole("button", { name: "Stop 3 agents" });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(stop);
    fireEvent.click(within(d).getByRole("button", { name: "Close and undo" }));
    act(() => vi.advanceTimersByTime(10_000));
    expect(stopAgents).not.toHaveBeenCalled();
  });

  it("pauses the routines too only when you tick it, each one listed", async () => {
    setRoutinePause(true);
    const { data, stopAgents } = spied();
    renderAt("/stop", data, 0);
    const d = await review();
    const tick = await within(d).findByRole("checkbox", { name: "Pause their routines too" });
    expect((tick as HTMLInputElement).checked).toBe(false);
    fireEvent.click(tick);
    expect(within(d).getByText(/Inbox sweep/).textContent).toContain("Semper will pause it.");
    fireEvent.click(within(d).getByRole("button", { name: "Stop 3 agents" }));
    await waitFor(() => expect(stopAgents).toHaveBeenCalledTimes(1));
    const req = stopAgents.mock.calls[0]![0] as StopAgentsRequest;
    expect(req.agents.find((a) => a.botKey === "claude:demo-inbox")!.pauseRoutineIds).toHaveLength(1);
    expect(await within(d).findByText(/Asked to pause\./)).toBeTruthy();
  });

  it("says when Semper cannot stop an agent, and where to go instead", async () => {
    renderAt("/stop", demoData(now));
    const d = await review();
    // standup reports through the connector: its app is where it stops.
    const standup = await row(d, "standup");
    expect(within(standup).getByText("Semper cannot stop it. Open Claude Duet.")).toBeTruthy();
    expect(within(standup).getByRole("link", { name: /Open in Duet/ })).toBeTruthy();
  });

  it("says when no agent works", async () => {
    const demo = demoData(now);
    renderAt("/stop", { ...demo, previewStopAll: async () => create(PreviewStopAllResponseSchema, {}) });
    const d = await review();
    expect(await within(d).findByText("No agent is working now. Nothing to stop.")).toBeTruthy();
  });
});

describe("Where Stop all lives", () => {
  it("sits on the sidebar's Active heading while an agent works", async () => {
    renderAt("/", demoData(now));
    const button = await screen.findByRole("button", { name: "Stop all" });
    fireEvent.click(button);
    expect(await review()).toBeTruthy();
  });

  it("sits there too while an agent waits on you mid-run, though none is at work (DECISIONS 270)", async () => {
    const demo = demoData(now);
    // inbox, the one at work, is idle here: only muninn, social and standup are mid-run, each waiting on you.
    const getSnapshot: SemperData["getSnapshot"] = async (req) => {
      const s = await demo.getSnapshot(req);
      const idle = (b: Bot) => create(BotSchema, { ...b, running: false, health: BotHealth.IDLE, openRunId: "" });
      return create(GetSnapshotResponseSchema, { ...s, bots: s.bots.map((b) => (b.name === "inbox" ? idle(b) : b)) });
    };
    renderAt("/", { ...demo, getSnapshot });
    expect(await screen.findByRole("button", { name: "Stop all" })).toBeTruthy();
  });

  it("is in ⌘K as Stop all agents", async () => {
    renderAt("/", demoData(now));
    await screen.findByRole("list", { name: "Agents" });
    fireEvent.keyDown(window, { key: "k", metaKey: true });
    const input = screen.getByRole("combobox", { name: "Jump to an agent, a chat, a view or an output" });
    fireEvent.change(input, { target: { value: "stop all" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(await review()).toBeTruthy();
  });

  it("closing it at /stop goes to the Inbox", async () => {
    const { history } = renderAt("/stop", demoData(now));
    const d = await review();
    fireEvent.click(within(d).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(history.location.pathname).toBe("/"));
  });
});

describe("stopRequest and stopWords", () => {
  const target = { botKey: "claude:a", runId: "r", canStop: true, appName: "Claude", whyNot: "", routines: [{ routineId: "x" }] } as never;
  const cannot = { botKey: "claude-duet:b", canStop: false, appName: "Claude Duet", whyNot: "Semper cannot stop it. Open Claude Duet.", routines: [] } as never;

  it("names each agent Semper can stop, and its routines only when ticked", () => {
    expect(stopRequest([target, cannot], false)).toEqual([{ botKey: "claude:a", runId: "r", pauseRoutineIds: [] }]);
    expect(stopRequest([target, cannot], true)).toEqual([{ botKey: "claude:a", runId: "r", pauseRoutineIds: ["x"] }]);
  });

  it("words each outcome as it stands", () => {
    const r = (state: ActionState, error = "", note = "") => ({ botKey: "claude:a", stop: { state, error, note }, pauses: [] }) as never;
    expect(stopWords(cannot, undefined, true)).toBe("Semper cannot stop it. Open Claude Duet.");
    expect(stopWords(target, r(ActionState.QUEUED), true)).toBe("Asked to stop. Waiting for Claude.");
    expect(stopWords(target, r(ActionState.DELIVERED), false)).toBe("Stopped.");
    expect(stopWords(target, r(ActionState.DELIVERED, "", "Nothing was running."), true)).toBe("Nothing was running.");
    expect(stopWords(target, r(ActionState.REJECTED, "Claude refused it."), true)).toBe("Not stopped: Claude refused it.");
  });
});
