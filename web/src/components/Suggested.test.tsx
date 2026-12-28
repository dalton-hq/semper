import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { GetSnapshotResponseSchema, HandoffKind, SuggestionSchema, SuggestionSource, SuggestionState } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { startText, suggestPrompt } from "../lib/suggest";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const fast = { acceptDelayMs: 1, replyDelayMs: 5 };

afterEach(() => {
  vi.useRealTimers();
  window.localStorage.clear();
});

function renderAt(path: string, data: SemperData, sendHoldMs = 0) {
  const history = createMemoryHistory({ initialEntries: [path] });
  render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />);
  return history;
}

/** Blog's three, read from its reply to Suggest tasks. */
async function blogSuggested(data: SemperData) {
  await data.sendPrompt({ botKey: "claude:demo-blog", text: suggestPrompt("claude"), suggest: true, clientRequestId: "seed" });
  await vi.waitFor(async () => expect((await data.getSnapshot({})).suggestions).toHaveLength(3), { timeout: 5_000, interval: 10 });
}

describe("Suggest tasks (DECISIONS 260)", () => {
  it("offers a starter over an empty box that sends Semper's words, and says what it costs", async () => {
    const base = demoData(now, fast);
    const sendPrompt = vi.fn(base.sendPrompt);
    renderAt("/agent/claude:demo-blog", { ...base, sendPrompt });
    const chip = await screen.findByRole("button", { name: "Suggest tasks" });
    expect(screen.getByText("Asks blog for ideas. Starts one run.")).toBeTruthy();
    fireEvent.click(chip);
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledWith(expect.objectContaining({ botKey: "claude:demo-blog", suggest: true, text: suggestPrompt("claude") })));
    const section = await screen.findByRole("region", { name: "Suggested" });
    await within(section).findByText("Get the launch post reviewed", {});
    expect(within(section).getAllByText("Read from its reply")).toHaveLength(3);
    expect(within(section).getByText("3 suggestions. Each stays until you start or dismiss it.")).toBeTruthy();
  });

  it("hides the starter once something is typed", async () => {
    renderAt("/agent/claude:demo-blog", demoData(now, fast));
    await screen.findByRole("button", { name: "Suggest tasks" });
    fireEvent.change(screen.getByRole("textbox", { name: "Message blog" }), { target: { value: "Hi" } });
    expect(screen.queryByRole("button", { name: "Suggest tasks" })).toBeNull();
  });

  it("keeps the starter out of the way while the agent needs you, and /suggest still asks", async () => {
    renderAt("/agent/claude-duet:standup", demoData(now, fast));
    const box = await screen.findByRole("textbox", { name: "Message standup" });
    expect(screen.queryByRole("button", { name: "Suggest tasks" })).toBeNull();
    fireEvent.change(box, { target: { value: "/suggest" } });
    expect(screen.getByText("Asks standup for ideas. Starts one run. Enter sends it now.")).toBeTruthy();
  });

  it("is /suggest in the box, which says what it costs before Enter", async () => {
    const base = demoData(now, fast);
    const sendPrompt = vi.fn(base.sendPrompt);
    renderAt("/agent/claude:demo-blog", { ...base, sendPrompt });
    const box = await screen.findByRole("textbox", { name: "Message blog" });
    fireEvent.change(box, { target: { value: "/suggest" } });
    expect(screen.getByText("Asks blog for ideas. Starts one run. Enter sends it now.")).toBeTruthy();
    fireEvent.keyDown(box, { key: "Enter" });
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledWith(expect.objectContaining({ suggest: true, text: suggestPrompt("claude") })));
    expect((box as HTMLTextAreaElement).value).toBe("");
  });

  it("starts a suggestion with its title and why, then shows it started with its run", async () => {
    const base = demoData(now, fast);
    await blogSuggested(base);
    const sendPrompt = vi.fn(base.sendPrompt);
    renderAt("/agent/claude:demo-blog", { ...base, sendPrompt });
    fireEvent.click(await screen.findByRole("button", { name: "Start: Get the launch post reviewed" }));
    await waitFor(() =>
      expect(sendPrompt).toHaveBeenCalledWith(
        expect.objectContaining({
          botKey: "claude:demo-blog",
          text: startText("Get the launch post reviewed", "The draft in pull request 142 needs one review before Thursday."),
          suggestionId: expect.stringMatching(/^sug_/),
        }),
      ),
    );
    expect(await screen.findByRole("link", { name: "Open the run" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Start: Get the launch post reviewed" })).toBeNull();
    // Never started on its own: the other two still wait.
    expect(screen.getByRole("button", { name: "Start: Write the v2 changelog" })).toBeTruthy();
  });

  it("dismisses after the Undo window, and Undo keeps it", async () => {
    const base = demoData(now, fast);
    await blogSuggested(base);
    const dismissSuggestion = vi.fn(base.dismissSuggestion);
    renderAt("/agent/claude:demo-blog", { ...base, dismissSuggestion }, 5_000);
    const dismiss = await screen.findByRole("button", { name: "Dismiss: Write the v2 changelog" });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(dismiss);
    expect(screen.getByText(/Dismissing in 5 s/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    act(() => void vi.advanceTimersByTime(6_000));
    expect(dismissSuggestion).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Dismiss: Write the v2 changelog" }));
    await act(async () => void (await vi.advanceTimersByTimeAsync(5_100)));
    expect(dismissSuggestion).toHaveBeenCalledWith(expect.objectContaining({ suggestionId: expect.stringMatching(/^sug_/) }));
    vi.useRealTimers();
    await waitFor(() => expect(screen.queryByText("Write the v2 changelog")).toBeNull());
  });

  it("dismisses when you leave the page within the Undo window, once", async () => {
    const base = demoData(now, fast);
    await blogSuggested(base);
    const dismissSuggestion = vi.fn(base.dismissSuggestion);
    renderAt("/agent/claude:demo-blog", { ...base, dismissSuggestion }, 5_000);
    const leave = () => act(async () => void window.dispatchEvent(new Event("pagehide")));
    fireEvent.click(await screen.findByRole("button", { name: "Dismiss: Get the launch post reviewed" }));
    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    await leave();
    expect(dismissSuggestion).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Dismiss: Write the v2 changelog" }));
    await leave();
    await leave();
    expect(dismissSuggestion).toHaveBeenCalledTimes(1);
    act(() => void window.dispatchEvent(new Event("pageshow")));
  });

  it("says when the agent answered in its own words", async () => {
    const base = demoData(now, fast);
    await base.sendPrompt({ botKey: "hermes:demo-muninn", text: suggestPrompt("hermes"), suggest: true, clientRequestId: "s" });
    renderAt("/agent/hermes:demo-muninn", base);
    expect(await screen.findByText("muninn answered in its own words. Read it in the thread.", {})).toBeTruthy();
  });

  it("lists open suggestions quietly in the Inbox, under what needs you, without counting them", async () => {
    const base = demoData(now, fast);
    const before = await base.getSnapshot({});
    await blogSuggested(base);
    renderAt("/", base);
    const heading = await screen.findByRole("heading", { name: "Suggested" });
    const needs = screen.getByRole("heading", { name: "Needs you" });
    expect(needs.compareDocumentPosition(heading) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    const section = screen.getByRole("region", { name: "Suggested" });
    expect(within(section).getAllByText("blog").length).toBeGreaterThan(0);
    expect(section.querySelector("[data-tone='needs'], .light-shape[data-state='needs']")).toBeNull();
    const count = before.interrupts.length;
    expect(screen.getByText(count === 1 ? "1 needs you" : `${count} need you`, { exact: false })).toBeTruthy();
  });
});

describe("a task for another agent (DECISIONS 307)", () => {
  /** The demo with one task blog suggests for the agent it calls `forAgent`. */
  function handing(forAgent: string) {
    const base = demoData(now, fast);
    const s = create(SuggestionSchema, {
      id: "sug_hand",
      botKey: "claude:demo-blog",
      title: "Check the numbers in the launch post",
      why: "Two of them have no source.",
      forAgent,
      source: SuggestionSource.TOOL,
      state: SuggestionState.OPEN,
      at: timestampFromDate(new Date(now.getTime() - 60_000)),
      runId: "run_x",
      entryId: "sug_call",
    });
    const sendPrompt = vi.fn(async (_: Parameters<SemperData["sendPrompt"]>[0]) => ({ nonce: "n1" }) as Awaited<ReturnType<SemperData["sendPrompt"]>>);
    const data: SemperData = {
      ...base,
      getSnapshot: async (r) => {
        const snap = await base.getSnapshot(r);
        return create(GetSnapshotResponseSchema, { ...snap, suggestions: [...snap.suggestions, s] });
      },
      sendPrompt,
    };
    return { data, sendPrompt };
  }

  it("names who it is for and sends it there in one click, saying who suggested it", async () => {
    const { data, sendPrompt } = handing("research");
    renderAt("/", data);
    const section = await screen.findByRole("region", { name: "Suggested" });
    const card = within(section).getByText("Check the numbers in the launch post").closest("li")!;
    expect(within(card).getByText("for").parentElement!.textContent).toBe("forresearch");
    expect(within(card).queryByRole("button", { name: /^Start/ })).toBeNull();
    fireEvent.click(within(card).getByRole("button", { name: "Send to research: Check the numbers in the launch post" }));
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledTimes(1));
    const sent = sendPrompt.mock.calls[0]![0];
    expect(sent.botKey).toBe("hermes:demo-research");
    expect(sent.suggestionId).toBe("sug_hand");
    expect(sent.text).toBe(`${startText("Check the numbers in the launch post", "Two of them have no source.")}\n\nFrom blog in Claude, 09:03.`);
    expect(sent.handoffs).toEqual([expect.objectContaining({ botKey: "claude:demo-blog", runId: "run_x", entryId: "sug_call", kind: HandoffKind.MESSAGE })]);
  });

  it("holds it for the Undo window, and Undo sends nothing", async () => {
    const { data, sendPrompt } = handing("research");
    renderAt("/", data, 5_000);
    fireEvent.click(await screen.findByRole("button", { name: /^Send to research/ }));
    expect(await screen.findByText(/Sending to research in \d s/)).toBeTruthy();
    const section = screen.getByRole("region", { name: "Suggested" });
    fireEvent.click(within(section).getByRole("button", { name: "Undo" }));
    expect(await screen.findByRole("button", { name: /^Send to research/ })).toBeTruthy();
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("lets you pick when Semper cannot tell which agent it is", async () => {
    const { data, sendPrompt } = handing("the numbers person");
    renderAt("/", data);
    const section = await screen.findByRole("region", { name: "Suggested" });
    expect(within(section).getByText(/Semper cannot tell which agent the numbers person is/)).toBeTruthy();
    fireEvent.click(within(section).getByRole("button", { name: "Send to…" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/Check the numbers in the launch post/)).toBeTruthy();
    expect(sendPrompt).not.toHaveBeenCalled();
  });
});
