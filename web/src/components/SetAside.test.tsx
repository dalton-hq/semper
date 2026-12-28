import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { Code, ConnectError } from "@connectrpc/connect";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { InterruptSchema, InterruptState, SnoozeInterruptResponseSchema } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  vi.useRealTimers();
  window.localStorage.clear();
});

/** The demo, its clock fixed at now, with spies on everything that could reach Grok Bot. */
function spiedDemo(over: Partial<SemperData> = {}) {
  const demo = demoData(now, { clock: () => now });
  const answerAsk = vi.fn(demo.answerAsk);
  const sendPrompt = vi.fn(demo.sendPrompt);
  const snoozeInterrupt = vi.fn(demo.snoozeInterrupt);
  const dismissInterrupt = vi.fn(demo.dismissInterrupt);
  const data: SemperData = { ...demo, answerAsk, sendPrompt, snoozeInterrupt, dismissInterrupt, ...over };
  return { data, answerAsk, sendPrompt, snoozeInterrupt, dismissInterrupt };
}

function renderAt(path: string, data: SemperData, sendHoldMs?: number) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />) };
}

async function inboxItem(text: string): Promise<HTMLElement> {
  const list = await screen.findByRole("list", { name: "Needs you, soonest first" });
  return within(list).getByText(text).closest("li") as HTMLElement;
}

const SOCIAL = "Publish the weekly changelog post to the company page?";
const MUNINN = "Both report pod restarts after the 1.9 upgrade. Merge them?";

describe("Not now and Dismiss in the Inbox", () => {
  it("sits on every item but the provider's, with S, X and M on a missed deadline", async () => {
    const { data } = spiedDemo();
    renderAt("/", data);
    const social = await inboxItem(SOCIAL);
    expect(within(social).getByRole("button", { name: "Not now (1 h)" }).getAttribute("aria-keyshortcuts")).toBe("S");
    expect(within(social).getByRole("button", { name: "Dismiss" }).getAttribute("aria-keyshortcuts")).toBe("X");
    const missed = await inboxItem("Missed a deadline: Team notes in Slack.");
    expect(within(missed).getAllByRole("button").map((b) => b.textContent)).toEqual(["Not now (1 h)", "Mark as done", "Dismiss"]);
    expect(within(missed).getByRole("button", { name: "Mark as done" }).getAttribute("aria-keyshortcuts")).toBe("M");
  });

  it("holds Not now for the Undo window, and Undo takes it back with no call", async () => {
    const { data, snoozeInterrupt } = spiedDemo();
    renderAt("/", data);
    const social = await inboxItem(SOCIAL);
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(within(social).getByRole("button", { name: "Not now (1 h)" }));
    expect(within(social).getByText("Not now in 5 s")).toBeTruthy();
    // The answers make way for the countdown while it holds.
    expect(within(social).queryByRole("group", { name: "Answers" })).toBeNull();
    fireEvent.click(within(social).getByRole("button", { name: "Undo" }));
    act(() => vi.advanceTimersByTime(10_000));
    expect(snoozeInterrupt).not.toHaveBeenCalled();
    expect(within(social).getByRole("group", { name: "Answers" })).toBeTruthy();
  });

  it("then snoozes for 1 h, once", async () => {
    const { data, snoozeInterrupt } = spiedDemo();
    renderAt("/", data);
    const social = await inboxItem(SOCIAL);
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(within(social).getByRole("button", { name: "Not now (1 h)" }));
    act(() => vi.advanceTimersByTime(4_999));
    expect(snoozeInterrupt).not.toHaveBeenCalled();
    act(() => vi.advanceTimersByTime(1));
    expect(snoozeInterrupt).toHaveBeenCalledTimes(1);
    act(() => vi.advanceTimersByTime(10_000));
    expect(snoozeInterrupt).toHaveBeenCalledTimes(1);
    const req = snoozeInterrupt.mock.calls[0]![0] as { interruptId: string; duration: { seconds: bigint } };
    expect(req.interruptId).toBe("demo-int-social-ask");
    expect(req.duration.seconds).toBe(3600n);
  });

  it("the item leaves with a line that says when it comes back, and nothing goes to Grok Bot", async () => {
    const { data, answerAsk, sendPrompt } = spiedDemo();
    renderAt("/", data, 0);
    const social = await inboxItem(SOCIAL);
    fireEvent.click(within(social).getByRole("button", { name: "Not now (1 h)" }));
    const list = screen.getByRole("list", { name: "Needs you, soonest first" });
    const line = await within(list).findByText("Not now. It comes back at 10:04.");
    expect(line.closest(".inbox-done")?.textContent).toMatch(/^social/);
    expect(within(list).queryByText(SOCIAL)).toBeNull();
    expect(answerAsk).not.toHaveBeenCalled();
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("X on a focused question dismisses it after the window, and says so", async () => {
    const { data, dismissInterrupt, answerAsk, sendPrompt } = spiedDemo();
    renderAt("/", data, 0);
    const muninn = await inboxItem(MUNINN);
    const link = muninn.querySelector("a.inbox-item") as HTMLElement;
    link.focus();
    fireEvent.keyDown(link, { key: "x" });
    await waitFor(() => expect(dismissInterrupt).toHaveBeenCalledTimes(1));
    expect(dismissInterrupt.mock.calls[0]![0]).toMatchObject({ interruptId: "demo-int-muninn-question", markDutyMet: false });
    const list = screen.getByRole("list", { name: "Needs you, soonest first" });
    expect(await within(list).findByText("Dismissed.")).toBeTruthy();
    expect(within(list).queryByText(MUNINN)).toBeNull();
    expect(answerAsk).not.toHaveBeenCalled();
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("M marks a missed deadline as done", async () => {
    const { data, dismissInterrupt } = spiedDemo();
    renderAt("/", data, 0);
    const missed = await inboxItem("Missed a deadline: Team notes in Slack.");
    const link = missed.querySelector("a.inbox-item") as HTMLElement;
    link.focus();
    fireEvent.keyDown(link, { key: "m" });
    await waitFor(() => expect(dismissInterrupt).toHaveBeenCalledTimes(1));
    expect(dismissInterrupt.mock.calls[0]![0]).toMatchObject({ interruptId: "demo-int-standup-missed", markDutyMet: true });
    expect(await screen.findByText("Marked as done.")).toBeTruthy();
  });

  it("says the platform still shows a dismissed ask", async () => {
    const { data } = spiedDemo();
    renderAt("/", data, 0);
    const social = await inboxItem(SOCIAL);
    fireEvent.click(within(social).getByRole("button", { name: "Dismiss" }));
    expect(await screen.findByText("Dismissed in Semper. Hermes still shows it.")).toBeTruthy();
  });

  it("keeps the item and says why when the daemon refuses", async () => {
    const snoozeInterrupt = vi.fn().mockRejectedValue(new ConnectError("This no longer waits for you.", Code.FailedPrecondition));
    const { data } = spiedDemo({ snoozeInterrupt });
    renderAt("/", data, 0);
    const social = await inboxItem(SOCIAL);
    fireEvent.click(within(social).getByRole("button", { name: "Not now (1 h)" }));
    expect(await within(social).findByRole("alert")).toHaveProperty("textContent", "Not set aside: This no longer waits for you.");
    expect(within(social).getByRole("button", { name: "Not now (1 h)" })).toBeTruthy();
    expect(within(social).getByRole("group", { name: "Answers" })).toBeTruthy();
  });

  it("does not take S with a modifier or a held key", async () => {
    const { data, snoozeInterrupt } = spiedDemo();
    renderAt("/", data, 0);
    const social = await inboxItem(SOCIAL);
    const link = social.querySelector("a.inbox-item") as HTMLElement;
    fireEvent.keyDown(link, { key: "s", metaKey: true });
    fireEvent.keyDown(link, { key: "s", ctrlKey: true });
    fireEvent.keyDown(link, { key: "s", repeat: true });
    await act(async () => {});
    expect(snoozeInterrupt).not.toHaveBeenCalled();
  });
});

describe("Not now and Dismiss on the docked ask", () => {
  it("sit with the ask's small actions, apart from its options", async () => {
    const { data } = spiedDemo();
    renderAt("/agent/hermes:demo-social", data);
    const d = await screen.findByRole("region", { name: "social asks" });
    const foot = d.querySelector(".ask-foot") as HTMLElement;
    expect(within(foot).getAllByRole("button").map((b) => b.textContent)).toEqual(["Skip", "Not now (1 h)", "Dismiss"]);
  });

  it("Not now hides it from the dock; the thread says when it comes back, and Answer now brings it back", async () => {
    const { data, snoozeInterrupt } = spiedDemo();
    renderAt("/agent/hermes:demo-social", data, 0);
    const d = await screen.findByRole("region", { name: "social asks" });
    fireEvent.click(within(d.querySelector(".ask-foot") as HTMLElement).getByRole("button", { name: "Not now (1 h)" }));
    await waitFor(() => expect(snoozeInterrupt).toHaveBeenCalledTimes(1));
    expect(await screen.findByText("Not now. It comes back at 10:04.")).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole("region", { name: "social asks" })).toBeNull());
    const record = document.getElementById("ask-demo-social-1-e2")!;
    expect(within(record).getByText("Not now: Choose an answer. It comes back at 10:04.")).toBeTruthy();
    fireEvent.click(within(record).getByRole("button", { name: "Answer now" }));
    expect(await screen.findByRole("region", { name: "social asks" })).toBeTruthy();
  });
});

describe("A snoozed item", () => {
  it("stays out of the Inbox until a read shows it open again", async () => {
    const demo = demoData(now, { clock: () => now });
    let snoozed = true;
    const data: SemperData = {
      ...demo,
      async getSnapshot(req, opts) {
        const snap = await demo.getSnapshot(req, opts);
        snap.interrupts = snap.interrupts.map((i) =>
          i.id === "demo-int-muninn-question" && snoozed
            ? create(InterruptSchema, { ...i, state: InterruptState.SNOOZED, snoozedUntil: timestampFromDate(today(10, 4)) })
            : i,
        );
        return snap;
      },
      snoozeInterrupt: vi.fn().mockResolvedValue(create(SnoozeInterruptResponseSchema, {})),
    };
    const { unmount } = renderAt("/", data);
    const list = await screen.findByRole("list", { name: "Needs you, soonest first" });
    expect(within(list).queryByText(MUNINN)).toBeNull();
    unmount();
    snoozed = false;
    renderAt("/", data);
    expect(await inboxItem(MUNINN)).toBeTruthy();
  });
});
