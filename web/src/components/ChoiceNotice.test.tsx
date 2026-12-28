import { afterEach, describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { InterruptState, WatchEventsResponseSchema, type WatchEventsResponse } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const NOTICE = "social is waiting on a choice. A message now may skip it.";

afterEach(() => {
  window.localStorage.clear();
});

function renderAt(path: string, data: SemperData = demoData(now)) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo />);
}

/** The demo, where the test can clear social's choice: the snapshot drops it and an event says so. */
function clearable() {
  const demo = demoData(now);
  let cleared = false;
  let announce: () => void = () => {};
  const announced = new Promise<void>((resolve) => {
    announce = resolve;
  });
  const data: SemperData = {
    ...demo,
    async getSnapshot(req, opts) {
      const snap = await demo.getSnapshot(req, opts);
      if (cleared) snap.interrupts = snap.interrupts.filter((i) => i.id !== "demo-int-social-ask");
      return snap;
    },
    async *watchEvents(_req, options): AsyncGenerator<WatchEventsResponse> {
      yield create(WatchEventsResponseSchema, { heartbeat: true });
      await announced;
      const snap = await demo.getSnapshot({ since: undefined }, {});
      const ask = snap.interrupts.find((i) => i.id === "demo-int-social-ask")!;
      ask.state = InterruptState.RESOLVED;
      yield create(WatchEventsResponseSchema, { seq: 900n, type: "interrupt.resolved", entity: { case: "interrupt", value: ask } });
      await new Promise<void>((resolve) => options?.signal?.addEventListener("abort", () => resolve()));
    },
  };
  return {
    data,
    clear: () => {
      cleared = true;
      announce();
    },
  };
}

describe("ChoiceNotice", () => {
  it("in the thread, the docked choice warns that a message may skip it, and never blocks the send", async () => {
    renderAt("/agent/hermes:demo-social");
    const dock = await screen.findByRole("region", { name: "social asks" });
    expect(within(dock).getByText("Press 1 or 2 to answer. A message instead may skip it.")).toBeTruthy();
    const box = screen.getByRole("textbox", { name: "Message social" });
    fireEvent.change(box, { target: { value: "Yes, publish it" } });
    expect((screen.getByRole("button", { name: "Send" }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("does not show for other asks or no ask", async () => {
    renderAt("/agent/claude:demo-triage", demoData(now, { everyAsk: true }));
    await screen.findByRole("region", { name: "triage asks" });
    expect(screen.queryByText(/is waiting on a choice|may skip it/)).toBeNull();
  });

  it("leaves the thread once the choice is answered or cleared", async () => {
    const { data, clear } = clearable();
    renderAt("/agent/hermes:demo-social", data);
    expect(await screen.findByRole("region", { name: "social asks" })).toBeTruthy();
    clear();
    await waitFor(() => expect(screen.queryByRole("region", { name: "social asks" })).toBeNull());
  });

  it("shows in the launcher when the picked agent waits on a choice", async () => {
    window.localStorage.setItem("semper.lastAgent", "hermes:demo-social");
    renderAt("/new");
    expect(await screen.findByText(NOTICE)).toBeTruthy();
  });
});
