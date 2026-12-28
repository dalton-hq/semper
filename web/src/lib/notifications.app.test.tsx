import { afterEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import type { Interrupt } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "./data";
import { NOTIFY_GATHER_MS } from "./notify";
import { InterruptKind, InterruptState, interrupt, today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  vi.useRealTimers();
  window.localStorage.clear();
  delete window.semperDesktop;
});

/** The demo, plus items the test adds; a provider retry makes the app read again. */
function growingDemo() {
  const demo = demoData(now, { clock: () => now });
  const extra: Interrupt[] = [];
  const reads = vi.fn();
  const data: SemperData = {
    ...demo,
    async getSnapshot(req, opts) {
      reads();
      const snap = await demo.getSnapshot(req, opts);
      snap.interrupts = [...snap.interrupts, ...extra];
      return snap;
    },
  };
  const add = async (it: Interrupt) => {
    const before = reads.mock.calls.length;
    extra.push(it);
    await act(async () => void (await demo.retryProvider({ provider: "hermes" })));
    await waitFor(() => expect(reads.mock.calls.length).toBeGreaterThan(before));
  };
  return { data, add };
}

function desktop() {
  const notify = vi.fn();
  const open: { current?: (path: string) => void } = {};
  window.semperDesktop = {
    notify,
    onOpen: (listener) => {
      open.current = listener;
      return () => {};
    },
  };
  return { notify, open };
}

describe("notifications in the app", () => {
  it("notify the desktop app once for a new question, after the gather, and a click opens its thread", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"], shouldAdvanceTime: true });
    const { notify, open } = desktop();
    const { data, add } = growingDemo();
    const history = createMemoryHistory({ initialEntries: ["/agent/claude:demo-blog"] });
    render(<App data={data} since={since} now={now} history={history} demo />);
    await screen.findByRole("heading", { level: 1, name: "blog" });

    await add(interrupt("demo-research", { id: "new-q", kind: InterruptKind.QUESTION, title: "Which topic first?", created: now }));
    await add(interrupt("demo-research", { id: "new-s", kind: InterruptKind.QUESTION, state: InterruptState.SNOOZED, title: "Later", created: now }));
    expect(notify).not.toHaveBeenCalled();
    await act(async () => vi.advanceTimersByTime(NOTIFY_GATHER_MS + 1_000));
    expect(notify).toHaveBeenCalledTimes(1);
    expect(notify.mock.calls[0]![0]).toEqual({ group: "hermes:demo-research", title: "research", body: "Which topic first?", path: "/agent/hermes:demo-research" });

    act(() => open.current?.("/agent/hermes:demo-research"));
    await waitFor(() => expect(history.location.pathname).toBe("/agent/hermes:demo-research"));
  });

  it("stay quiet when switched off in Settings", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"], shouldAdvanceTime: true });
    window.localStorage.setItem("semper.notify", "off");
    const { notify } = desktop();
    const { data, add } = growingDemo();
    const history = createMemoryHistory({ initialEntries: ["/agent/claude:demo-blog"] });
    render(<App data={data} since={since} now={now} history={history} demo />);
    await screen.findByRole("heading", { level: 1, name: "blog" });
    await add(interrupt("demo-research", { id: "new-q", kind: InterruptKind.QUESTION, title: "Which topic first?", created: now }));
    await act(async () => vi.advanceTimersByTime(NOTIFY_GATHER_MS + 1_000));
    expect(notify).not.toHaveBeenCalled();
  });
});
