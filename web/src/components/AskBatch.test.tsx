import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import {
  ActionState,
  AnswerAskResponseSchema,
  AnswerAsksResponseSchema,
  AskAction,
  AskRiskSchema,
  AskSchema,
  Client,
  DetailSchema,
  InterruptSchema,
  type AnswerAsksRequest,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

// A run's asks answered together (DECISIONS 206).

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  vi.useRealTimers();
  window.localStorage.clear();
});

function renderAt(path: string, data: SemperData, sendHoldMs?: number) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />) };
}

/** triage with a second command to approve in the same run. */
function twoTools(answerAsks = vi.fn()): SemperData {
  const demo = demoData(now, { everyAsk: true });
  return {
    ...demo,
    answerAsks,
    async getSnapshot(req, opts) {
      const snap = await demo.getSnapshot(req, opts);
      const first = snap.interrupts.find((i) => i.id === "demo-int-triage-tool");
      const ask = first?.ask;
      if (first && ask && first.createdAt) {
        snap.interrupts = snap.interrupts.map((i) =>
          i === first ? create(InterruptSchema, { ...first, ask: create(AskSchema, { ...ask, risk: create(AskRiskSchema, { does: "Runs on the build runner." }) }) }) : i,
        );
        snap.interrupts.push(
          create(InterruptSchema, {
            ...first,
            id: "demo-int-triage-tool-2",
            createdAt: timestampFromDate(new Date(timestampDate(first.createdAt).getTime() + 60_000)),
            ask: create(AskSchema, {
              ...ask,
              entryId: "demo-triage-16-e3",
              entryHash: "demo-triage-16-e3-v1",
              prompt: "Restart the build runner",
              details: [create(DetailSchema, { key: "command", value: "systemctl restart runner" })],
            }),
          }),
        );
      }
      return snap;
    },
  };
}

/** The review card; the first render of the app can take a while. */
function review(): Promise<HTMLElement> {
  return screen.findByRole("group", { name: "triage's 2 asks in this run" });
}

function statuses(state: ActionState) {
  return create(AnswerAsksResponseSchema, {
    answers: ["demo-int-triage-tool", "demo-int-triage-tool-2"].map((id) =>
      create(AnswerAskResponseSchema, { status: { interruptId: id, state, action: AskAction.APPROVE } }),
    ),
  });
}

describe("A run's asks in one review", () => {
  it("lists each ask with its details and what yes does, then Approve these 2 and Deny these 2", async () => {
    renderAt("/agent/claude:demo-triage", twoTools());
    const card = await review();
    expect(within(card).getByText("Run: rm -rf /var/cache/build/*")).toBeTruthy();
    expect(within(card).getByText("Restart the build runner")).toBeTruthy();
    expect(within(card).getByText("systemctl restart runner")).toBeTruthy();
    expect(within(card).getByText("Runs on the build runner.")).toBeTruthy();
    expect(within(card).getByRole("button", { name: "Approve these 2" })).toBeTruthy();
    expect(within(card).getByRole("button", { name: "Deny these 2" })).toBeTruthy();
    expect(within(card).getByText(/never the ones that come later/)).toBeTruthy();
  });

  it("sends one AnswerAsks after the Undo window, each ask exactly as shown, from this client", async () => {
    const answerAsks = vi.fn().mockResolvedValue(statuses(ActionState.QUEUED));
    renderAt("/agent/claude:demo-triage", twoTools(answerAsks));
    const card = await review();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(within(card).getByRole("button", { name: "Approve these 2" }));
    expect(screen.getByText("Approving 2 in 5 s")).toBeTruthy();
    act(() => vi.advanceTimersByTime(4_999));
    expect(answerAsks).not.toHaveBeenCalled();
    act(() => vi.advanceTimersByTime(1));
    expect(answerAsks).toHaveBeenCalledTimes(1);
    const req = answerAsks.mock.calls[0]![0] as AnswerAsksRequest;
    expect(req.action).toBe(AskAction.APPROVE);
    expect(req.client).toBe(Client.BROWSER);
    expect(req.clientRequestId).not.toBe("");
    expect(req.asks.map((a) => [a.interruptId, a.entryHash])).toEqual([
      ["demo-int-triage-tool", "demo-triage-16-e2-v1"],
      ["demo-int-triage-tool-2", "demo-triage-16-e3-v1"],
    ]);
  });

  it("Undo takes them all back, and nothing is sent", async () => {
    const answerAsks = vi.fn();
    renderAt("/agent/claude:demo-triage", twoTools(answerAsks));
    const card = await review();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(within(card).getByRole("button", { name: "Deny these 2" }));
    expect(screen.getByText("Denying 2 in 5 s")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    act(() => vi.advanceTimersByTime(10_000));
    expect(answerAsks).not.toHaveBeenCalled();
    expect(within(card).getByRole("button", { name: "Deny these 2" })).toBeTruthy();
  });

  it("says a refusal once, with nothing sent, and offers them again", async () => {
    const { ConnectError, Code } = await import("@connectrpc/connect");
    const answerAsks = vi.fn().mockRejectedValue(new ConnectError("One of these asks changed since you saw it. Look again.", Code.FailedPrecondition));
    renderAt("/agent/claude:demo-triage", twoTools(answerAsks), 0);
    const card = await review();
    fireEvent.click(within(card).getByRole("button", { name: "Approve these 2" }));
    expect(await screen.findByText("Not answered: One of these asks changed since you saw it. Look again. Nothing was sent.")).toBeTruthy();
  });

  it("goes back to one at a time on request", async () => {
    renderAt("/agent/claude:demo-triage", twoTools());
    const card = await review();
    fireEvent.click(within(card).getByRole("button", { name: "One at a time" }));
    await waitFor(() => expect(screen.queryByRole("group", { name: "triage's 2 asks in this run" })).toBeNull());
    expect(await screen.findByRole("region", { name: "triage asks" })).toBeTruthy();
  });

  it("never groups one ask, nor a choice", async () => {
    renderAt("/agent/hermes:demo-social", demoData(now, { everyAsk: true }));
    await screen.findByRole("region", { name: "social asks" });
    expect(screen.queryByRole("button", { name: /^Approve these/ })).toBeNull();
  });
});

describe("A run's asks in the Inbox", () => {
  it("stand in one row, with the agent and the review", async () => {
    renderAt("/", twoTools());
    const card = await review();
    expect(card.closest("li")?.textContent).toContain("2 asks to approve or deny");
    // Neither ask has a row of its own beside it.
    const rows = screen.getAllByRole("group", { name: "Answers" }).map((g) => g.closest("li")?.textContent ?? "");
    expect(rows.some((t) => t.includes("Restart the build runner") || t.includes("Free disk space"))).toBe(false);
  });
});
