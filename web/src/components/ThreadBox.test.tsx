// A thread's box does what New chat's does (DECISIONS 211): "@" sends the
// message to other agents instead, "/" lists commands for this agent, a
// command its provider cannot do is off with why, and the line under the box
// always says what Enter will do.
import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { HandoffKind, NoteScope, RoutineAction, SendPromptResponseSchema, SendState } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { addCitation, clearAllCitations } from "../lib/citations";
import { clearReplies } from "../lib/replies";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const BLOG = "claude:demo-blog";
const TRIAGE = "claude:demo-triage";
const BUILDER = "claude:demo-builder";

afterEach(() => {
  window.localStorage.removeItem("semper.sendHold");
  clearReplies();
  clearAllCitations();
  vi.useRealTimers();
});

function renderAt(path: string, data: SemperData = demoData(now, { everyAsk: true })) {
  // The verbs' Undo window, like the sends': none, so Enter acts at once.
  window.localStorage.setItem("semper.sendHold", "0");
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={0} />) };
}

function accepted() {
  return vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
}

async function box(name: string): Promise<HTMLTextAreaElement> {
  return (await screen.findByRole("textbox", { name: `Message ${name}` })) as HTMLTextAreaElement;
}

function type(el: HTMLTextAreaElement, value: string) {
  fireEvent.change(el, { target: { value, selectionStart: value.length } });
}

function line(): string {
  return document.querySelector(".box-line")?.textContent ?? "";
}

describe("/ in a thread's box", () => {
  it("lists the commands, with one the agent cannot do now shown off and why", async () => {
    // On the plain demo, blog is not working.
    renderAt(`/agent/${BLOG}`, demoData(now));
    const el = await box("blog");
    type(el, "/");
    const menu = screen.getByRole("listbox", { name: "Commands" });
    const rows = within(menu).getAllByRole("option");
    const stop = rows.find((r) => r.textContent?.startsWith("/stop"))!;
    expect(stop.getAttribute("aria-disabled")).toBe("true");
    expect(stop.textContent).toContain("blog is not working now, so there is nothing to stop.");
    expect(rows.some((r) => r.textContent?.startsWith("/note"))).toBe(true);
    expect(rows.some((r) => r.textContent?.startsWith("/ask"))).toBe(true);
    // Typing narrows it; Enter picks the one shown.
    type(el, "/no");
    fireEvent.keyDown(el, { key: "Enter" });
    expect(el.value).toBe("/note ");
    expect(screen.queryByRole("listbox", { name: "Commands" })).toBeNull();
    expect(line()).toBe("Type the note, then press Enter to pin it for blog.");
  });

  it("/stop stops the agent through the top bar's Stop, and says so before Enter", async () => {
    const base = demoData(now, { everyAsk: true });
    const stopRun = vi.fn(base.stopRun);
    renderAt(`/agent/${BUILDER}`, { ...base, stopRun });
    const el = await box("builder");
    type(el, "/stop");
    expect(screen.queryByRole("listbox", { name: "Commands" })).toBeNull();
    expect(line()).toBe("Enter stops builder now. Undo takes it back.");
    fireEvent.keyDown(el, { key: "Enter" });
    await waitFor(() => expect(stopRun).toHaveBeenCalledTimes(1));
    expect(stopRun.mock.calls[0]![0]).toMatchObject({ botKey: BUILDER });
    expect(el.value).toBe("");
  });

  it("/run runs a routine now where the provider allows it", async () => {
    const base = demoData(now, { everyAsk: true });
    const actOnRoutine = vi.fn(base.actOnRoutine);
    renderAt(`/agent/${BUILDER}`, { ...base, actOnRoutine });
    const el = await box("builder");
    type(el, "/run nightly");
    expect(line()).toBe("Enter runs Nightly build now.");
    fireEvent.keyDown(el, { key: "Enter" });
    await waitFor(() => expect(actOnRoutine).toHaveBeenCalledTimes(1));
    expect(actOnRoutine.mock.calls[0]![0]).toMatchObject({ botKey: BUILDER, routineId: "depl_demo_nightly", action: RoutineAction.RUN_NOW });
  });

  it("/note pins a note for this agent, and sends nothing", async () => {
    const base = demoData(now, { everyAsk: true });
    const pinNote = vi.fn(base.pinNote);
    const sendPrompt = accepted();
    renderAt(`/agent/${BLOG}`, { ...base, pinNote, sendPrompt });
    const el = await box("blog");
    type(el, "/note Use the new style guide");
    expect(line()).toBe("Pins a note for blog. Nothing is sent now. blog gets it with your next message.");
    fireEvent.keyDown(el, { key: "Enter" });
    await waitFor(() => expect(pinNote).toHaveBeenCalledTimes(1));
    expect(pinNote.mock.calls[0]![0]).toMatchObject({ text: "Use the new style guide", scope: NoteScope.AGENTS, botKeys: [BLOG] });
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("/ask asks Semper about this agent: no agent is woken", async () => {
    const base = demoData(now, { everyAsk: true });
    const askSemper = vi.fn(base.askSemper);
    const sendPrompt = accepted();
    renderAt(`/agent/${BLOG}`, { ...base, askSemper, sendPrompt });
    const el = await box("blog");
    type(el, "/ask what did it do today");
    expect(line()).toBe("Asks Semper about blog. No agent is woken.");
    fireEvent.keyDown(el, { key: "Enter" });
    await waitFor(() => expect(askSemper).toHaveBeenCalledTimes(1));
    expect(askSemper.mock.calls[0]![0]).toMatchObject({ text: "what did it do today", aboutBotKey: BLOG });
    await waitFor(() => expect(document.querySelector(".box-answer .ask-answer")).not.toBeNull());
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(document.querySelector(".box-answer")).toBeNull();
    expect(sendPrompt).not.toHaveBeenCalled();
  });
});

describe("@ in a thread's box", () => {
  it("sends the message to the agent picked instead, with this thread's quotes handed over", async () => {
    const sendPrompt = accepted();
    const { history } = renderAt(`/agent/${BLOG}`, { ...demoData(now, { everyAsk: true }), sendPrompt });
    const el = await box("blog");
    addCitation(BLOG, { id: "m:e1@0-4", source: "m:e1", runId: "run-blog", text: "Done", comment: "", start: 0, end: 4 });
    type(el, "@tri");
    const list = screen.getByRole("listbox", { name: "Send it to" });
    expect(within(list).getAllByRole("option")[0]!.textContent).toContain("triage");
    fireEvent.keyDown(el, { key: "Enter" });
    expect(screen.getByRole("group", { name: "Sends to instead" }).textContent).toContain("triage");
    expect(el.value).toBe("");
    type(el, "Can you check this?");
    expect(line()).toBe("Sends to triage in Claude now. 1 run. Not to blog.");
    fireEvent.keyDown(el, { key: "Enter" });
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledTimes(1));
    const req = sendPrompt.mock.calls[0]![0] as { botKey: string; text: string; handoffs: { botKey: string; kind: HandoffKind; entryId: string }[] };
    expect(req.botKey).toBe(TRIAGE);
    expect(req.text).toMatch(/From blog in Claude:\n> Done\n\nCan you check this\?$/);
    expect(req.handoffs).toEqual([expect.objectContaining({ botKey: BLOG, kind: HandoffKind.MESSAGE, entryId: "e1", runId: "run-blog" })]);
    await waitFor(() => expect(decodeURIComponent(history.location.pathname)).toBe(`/agent/${TRIAGE}`));
  });

  it("does not offer this thread's own agent, and Backspace takes the last pick off", async () => {
    renderAt(`/agent/${BLOG}`);
    const el = await box("blog");
    type(el, "@blo");
    const self = within(screen.getByRole("listbox", { name: "Send it to" }))
      .getAllByRole("option")
      .find((o) => o.textContent?.includes("blog"))!;
    expect(self.getAttribute("aria-disabled")).toBe("true");
    type(el, "@tri");
    fireEvent.keyDown(el, { key: "Enter" });
    expect(screen.getByRole("group", { name: "Sends to instead" })).toBeTruthy();
    fireEvent.keyDown(el, { key: "Backspace" });
    expect(screen.queryByRole("group", { name: "Sends to instead" })).toBeNull();
  });
});
