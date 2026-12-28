import { afterEach, describe, expect, it } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { create } from "@bufbuild/protobuf";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { ActionState, AskAction, Client, HistoryEntrySchema, HistoryKind } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";
import { historyState } from "./history";

// History (DECISIONS 207): what you did, from Semper's log, read only.

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => window.localStorage.clear());

function renderAt(path: string, data: SemperData) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={0} />) };
}

/** The demo after an answer from the desktop app, a stop from the terminal and a send. */
async function acted(): Promise<SemperData> {
  const data = demoData(now, { everyAsk: true });
  const snap = await data.getSnapshot({});
  const ask = snap.interrupts.find((i) => i.id === "demo-int-triage-tool")!;
  await data.answerAsk({ interruptId: ask.id, entryHash: ask.ask!.entryHash, action: AskAction.APPROVE, clientRequestId: "a1", client: Client.DESKTOP });
  await data.stopRun({ botKey: "claude:demo-builder", clientRequestId: "s1", client: Client.CLI });
  await data.sendPrompt({ botKey: "claude:demo-blog", text: "Draft the launch post", clientRequestId: "p1", client: Client.BROWSER });
  return data;
}

describe("History", () => {
  it("lists what you did, newest first: when, which agent, what was shown and where from", async () => {
    renderAt("/history", await acted());
    const list = await screen.findByRole("list", { name: "What you did, newest first" });
    const rows = within(list).getAllByRole("link");
    expect(rows).toHaveLength(3);
    expect(rows[0]!.textContent).toContain("blog");
    expect(rows[0]!.textContent).toContain("Send");
    expect(rows[0]!.textContent).toContain("Draft the launch post");
    expect(rows[0]!.textContent).toContain("From a browser");
    expect(rows[1]!.textContent).toContain("builder");
    expect(rows[1]!.textContent).toContain("Stop");
    expect(rows[1]!.textContent).toContain("From the terminal");
    expect(rows[2]!.textContent).toContain("triage");
    expect(rows[2]!.textContent).toContain("Approve once");
    expect(rows[2]!.textContent).toContain("Run: rm -rf /var/cache/build/*");
    expect(rows[2]!.textContent).toContain("From the desktop app");
  });

  it("links each row to its place in the thread", async () => {
    const { history } = renderAt("/history", await acted());
    const list = await screen.findByRole("list", { name: "What you did, newest first" });
    fireEvent.click(within(list).getAllByRole("link")[2]!);
    await waitFor(() => expect(history.location.pathname).toBe("/run/demo-triage-16"));
  });

  it("filters by kind, by agent and by words", async () => {
    renderAt("/history", await acted());
    const list = await screen.findByRole("list", { name: "What you did, newest first" });
    expect(within(list).getAllByRole("link")).toHaveLength(3);
    fireEvent.click(within(screen.getByRole("group", { name: "Kinds" })).getByRole("button", { name: "Stops" }));
    await waitFor(() => expect(within(screen.getByRole("list", { name: "What you did, newest first" })).getAllByRole("link")).toHaveLength(1));
    fireEvent.click(within(screen.getByRole("group", { name: "Kinds" })).getByRole("button", { name: "Stops" }));
    fireEvent.change(screen.getByRole("combobox", { name: "Agent" }), { target: { value: "claude:demo-triage" } });
    await waitFor(() => expect(within(screen.getByRole("list", { name: "What you did, newest first" })).getAllByRole("link")).toHaveLength(1));
    fireEvent.change(screen.getByRole("combobox", { name: "Agent" }), { target: { value: "" } });
    fireEvent.change(screen.getByRole("searchbox", { name: "Search the history" }), { target: { value: "launch" } });
    await waitFor(() => {
      const rows = within(screen.getByRole("list", { name: "What you did, newest first" })).getAllByRole("link");
      expect(rows).toHaveLength(1);
      expect(rows[0]!.textContent).toContain("Draft the launch post");
    });
    fireEvent.change(screen.getByRole("searchbox", { name: "Search the history" }), { target: { value: "nothing like this" } });
    expect(await screen.findByText("Nothing matches.")).toBeTruthy();
  });

  it("says when there is nothing yet", async () => {
    renderAt("/history", demoData(now));
    expect(await screen.findByText("Nothing yet.", {})).toBeTruthy();
  });

  it("draws how each went as a light, with words", () => {
    const e = (state: ActionState, kind = HistoryKind.ANSWER, note = "") => create(HistoryEntrySchema, { state, kind, note });
    expect(historyState(e(ActionState.DELIVERED, HistoryKind.SEND))).toEqual({ light: "ran", words: "Sent" });
    expect(historyState(e(ActionState.REJECTED, HistoryKind.ANSWER, "The ask changed."))).toEqual({ light: "failed", words: "Refused: The ask changed" });
    expect(historyState(e(ActionState.QUEUED))).toEqual({ light: "working", words: "On its way" });
    expect(historyState(e(ActionState.UNSPECIFIED, HistoryKind.DISMISS))).toEqual({ light: "ran", words: "" });
  });
});
