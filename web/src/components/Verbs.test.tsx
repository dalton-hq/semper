import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { CONNECT_ASK, DRAFT_ASK, INBOX_ITEM, RESEARCH_ITEM } from "../test/asks";
import {
  ActionState,
  ActionStatusSchema,
  ActOnRoutineResponseSchema,
  AnswerAskResponseSchema,
  AskAction,
  RateRunResponseSchema,
  RoutineAction,
  RunRating,
  StopRunResponseSchema,
  Verb,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";

// Every answer and verb against the demo source: nothing reaches a daemon.

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const fakeTimers = () => vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });

afterEach(() => {
  vi.useRealTimers();
  window.localStorage.clear();
});

/** The night with inbox's draft and research's connect request in it. */
const asks = { [INBOX_ITEM]: DRAFT_ASK, [RESEARCH_ITEM]: CONNECT_ASK };

function everyAsk(extra: Partial<SemperData> = {}): SemperData {
  return { ...demoData(now, { everyAsk: true, asks }), ...extra };
}

function renderAt(path: string, data: SemperData = everyAsk()) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo />);
}

function rows(scope: HTMLElement): HTMLButtonElement[] {
  return within(within(scope).getByRole("group", { name: "Answers" })).getAllByRole("button") as HTMLButtonElement[];
}

const queued = (verb: Verb) => create(ActionStatusSchema, { clientRequestId: "x", verb, state: ActionState.QUEUED });

describe("A draft", () => {
  const field = (scope: HTMLElement, name: string) => within(scope).getByRole("textbox", { name }) as HTMLInputElement;

  it("shows like an email: Mail, the subject, From, In reply to, To, Cc, the body and the signature, with Send and Discard", async () => {
    renderAt("/agent/claude:demo-inbox");
    const d = await screen.findByRole("region", { name: "inbox asks" });
    // The card shows the subject, so the dock asks who it goes to.
    // The address is a link with its mark (DECISIONS 196); the word joiner keeps the mark with it.
    expect(d.querySelector(".ask-dock-prompt")!.textContent!.replace(/\u2060/g, "")).toBe("Send this email to dana@example.com?");
    expect(d.querySelector(".ask-dock-prompt a.inline-link")!.getAttribute("href")).toBe("mailto:dana@example.com");
    const draft = within(d).getByRole("group", { name: "The draft" });
    expect(within(draft).getByText("Mail")).toBeTruthy();
    expect(field(draft, "Subject").value).toBe("Re: Was the API down yesterday?");
    expect(within(draft).getByText("support@example.com")).toBeTruthy();
    expect(within(draft).getByText('"Was the API down yesterday?" from Dana Whitfield <dana@example.com>')).toBeTruthy();
    expect(field(draft, "To").value).toBe("dana@example.com");
    expect(field(draft, "Cc").value).toBe("");
    expect(field(draft, "Cc").placeholder).toBe("name@example.com");
    expect(field(draft, "Message").value).toContain("No data was lost.");
    // The signature, as text under the body, never as HTML.
    const sig = within(draft).getByRole("group", { name: "Signature" });
    expect(sig.textContent).toBe("Sam Rivera\nSupport lead, Example Inc.\nsupport@example.com");
    expect(sig.querySelector("a, img, b")).toBeNull();
    expect(within(draft).queryByText("Edited")).toBeNull();
    expect(within(draft).getByText("Send sends what you see here.")).toBeTruthy();
    expect(rows(d).map((b) => b.querySelector(".ask-row-label")!.textContent)).toEqual(["Send it", "Discard"]);
    expect(document.body.textContent).not.toMatch(/comes next|always/i);
  });

  it("waits out the Undo window, then sends the version you saw, once", async () => {
    const answerAsk = vi.fn().mockResolvedValue(create(AnswerAskResponseSchema, { status: { clientRequestId: "x", state: ActionState.QUEUED } }));
    renderAt("/agent/claude:demo-inbox", everyAsk({ answerAsk }));
    const d = await screen.findByRole("region", { name: "inbox asks" });
    fakeTimers();
    fireEvent.click(rows(d)[0]!);
    expect(within(d).getByText("Sending the draft in 5 s")).toBeTruthy();
    fireEvent.click(within(d).getByRole("button", { name: "Undo" }));
    act(() => vi.advanceTimersByTime(10_000));
    expect(answerAsk).not.toHaveBeenCalled();
    fireEvent.click(rows(d)[0]!);
    act(() => vi.advanceTimersByTime(5_000));
    expect(answerAsk).toHaveBeenCalledTimes(1);
    const req = answerAsk.mock.calls[0]![0] as { action: AskAction; entryHash: string; interruptId: string; draft?: unknown };
    expect(req).toMatchObject({ action: AskAction.SEND_DRAFT, entryHash: "demo-inbox-9-e2-v1", interruptId: INBOX_ITEM });
    // Nothing changed, so nothing in place of the draft: it goes as shown.
    expect(req.draft).toBeUndefined();
  });

  it("takes your edits: Edited shows, Send waits locked, then sends the email as it stands on screen", async () => {
    const answerAsk = vi.fn().mockResolvedValue(create(AnswerAskResponseSchema, { status: { clientRequestId: "x", state: ActionState.QUEUED } }));
    renderAt("/agent/claude:demo-inbox", everyAsk({ answerAsk }));
    const d = await screen.findByRole("region", { name: "inbox asks" });
    const draft = within(d).getByRole("group", { name: "The draft" });
    fireEvent.change(field(draft, "To"), { target: { value: "dana@example.com, ops@example.com" } });
    expect(d.querySelector(".ask-dock-prompt")!.textContent!.replace(/\u2060/g, "")).toBe("Send this email to dana@example.com and 1 more?");
    fireEvent.change(field(draft, "To"), { target: { value: "dana@example.com" } });
    fireEvent.change(field(draft, "Cc"), { target: { value: "lee@example.com, " } });
    fireEvent.change(field(draft, "Subject"), { target: { value: "Re: The outage yesterday" } });
    fireEvent.change(field(draft, "Message"), { target: { value: "Hi Dana,\n\nYes. It is fixed now." } });
    expect(within(draft).getByText("Edited")).toBeTruthy();
    expect(within(draft).getByRole("button", { name: "Undo edits" })).toBeTruthy();
    fakeTimers();
    fireEvent.click(rows(d)[0]!);
    expect(within(d).getByText("Sending your edited draft in 5 s")).toBeTruthy();
    expect(field(within(d).getByRole("group", { name: "The draft" }), "Message").disabled).toBe(true);
    act(() => vi.advanceTimersByTime(5_000));
    expect(answerAsk).toHaveBeenCalledTimes(1);
    expect(answerAsk.mock.calls[0]![0]).toMatchObject({
      action: AskAction.SEND_DRAFT,
      entryHash: "demo-inbox-9-e2-v1",
      draft: { from: "support@example.com", to: ["dana@example.com"], cc: ["lee@example.com"], subject: "Re: The outage yesterday", body: "Hi Dana,\n\nYes. It is fixed now." },
    });
  });

  it("Undo edits brings the draft back as the agent wrote it", async () => {
    renderAt("/agent/claude:demo-inbox");
    const d = await screen.findByRole("region", { name: "inbox asks" });
    const draft = within(d).getByRole("group", { name: "The draft" });
    fireEvent.change(field(draft, "To"), { target: { value: "someone@example.com" } });
    fireEvent.click(within(draft).getByRole("button", { name: "Undo edits" }));
    expect(field(draft, "To").value).toBe("dana@example.com");
    expect(within(draft).queryByText("Edited")).toBeNull();
    // Changing a field back by hand is the draft again, too.
    fireEvent.change(field(draft, "To"), { target: { value: "x@example.com" } });
    fireEvent.change(field(draft, "To"), { target: { value: "dana@example.com" } });
    expect(within(draft).queryByText("Edited")).toBeNull();
  });

  it("says what is wrong with an address in one sentence, and keeps Send off until it is fixed", async () => {
    const answerAsk = vi.fn();
    renderAt("/agent/claude:demo-inbox", everyAsk({ answerAsk }));
    const d = await screen.findByRole("region", { name: "inbox asks" });
    const draft = within(d).getByRole("group", { name: "The draft" });
    fireEvent.change(field(draft, "To"), { target: { value: "dana@" } });
    expect(within(draft).getByText('"dana@" is not an email address.')).toBeTruthy();
    expect(rows(d)[0]!.disabled).toBe(true);
    fireEvent.keyDown(document.body, { key: "1" });
    expect(within(d).queryByText(/Sending/)).toBeNull();
    fireEvent.change(field(draft, "To"), { target: { value: "" } });
    expect(within(draft).getByText("Add at least one address in To.")).toBeTruthy();
    fireEvent.change(field(draft, "To"), { target: { value: "dana@example.com" } });
    expect(rows(d)[0]!.disabled).toBe(false);
    expect(answerAsk).not.toHaveBeenCalled();
  });

  it("keeps a compact record in the thread: the subject and who it goes to", async () => {
    renderAt("/agent/claude:demo-inbox");
    const record = await waitFor(() => {
      const r = document.getElementById("ask-demo-inbox-9-e2");
      expect(r).toBeTruthy();
      return r!;
    });
    expect(within(record).getByText("Needs you: Send a draft")).toBeTruthy();
    expect(record.querySelector(".ask-record-draft")!.textContent!.replace(/\u2060/g, "")).toBe("Re: Was the API down yesterday? To dana@example.com");
    expect(record.querySelector(".ask-record-draft a[href='mailto:dana@example.com'] svg[data-kind='mail']")).toBeTruthy();
    expect(within(record).queryByRole("textbox")).toBeNull();
  });

  it("on the demo: Discard lands as one line", async () => {
    window.localStorage.setItem("semper.sendHold", "0");
    renderAt("/agent/claude:demo-inbox", { ...demoData(now, { everyAsk: true, asks, answerDeliverMs: 50, answerConfirmMs: 100, replyDelayMs: 50 }) });
    const d = await screen.findByRole("region", { name: "inbox asks" });
    fireEvent.click(rows(d)[1]!);
    await waitFor(() => expect(screen.getAllByText("You discarded the draft").length).toBeGreaterThan(0));
  });

  it("on the demo: an edited draft lands as yours", async () => {
    window.localStorage.setItem("semper.sendHold", "0");
    renderAt("/agent/claude:demo-inbox", { ...demoData(now, { everyAsk: true, asks, answerDeliverMs: 50, answerConfirmMs: 1_000, replyDelayMs: 1_000 }) }); // each line stays long enough for a busy machine to see it
    const d = await screen.findByRole("region", { name: "inbox asks" });
    fireEvent.change(field(within(d).getByRole("group", { name: "The draft" }), "Cc"), { target: { value: "lee@example.com" } });
    fireEvent.click(rows(d)[0]!);
    await waitFor(() => expect(screen.getAllByText("You sent your edited draft").length).toBeGreaterThan(0));
    expect(await screen.findByText("Got it. Carrying on.")).toBeTruthy();
  });
});

describe("A connect request", () => {
  it("offers Allow this time and Skip, never always", async () => {
    const answerAsk = vi.fn().mockResolvedValue(create(AnswerAskResponseSchema, { status: { clientRequestId: "x", state: ActionState.QUEUED } }));
    renderAt("/agent/hermes:demo-research", everyAsk({ answerAsk }));
    const d = await screen.findByRole("region", { name: "research asks" });
    expect(rows(d).map((b) => b.querySelector(".ask-row-label")!.textContent)).toEqual(["Allow this time", "Skip"]);
    expect(within(d).getByText(/Allow is for this request only/)).toBeTruthy();
    expect(d.textContent).not.toMatch(/always/i);
    fakeTimers();
    fireEvent.click(rows(d)[0]!);
    expect(within(d).getByText("Allowing it this time in 5 s")).toBeTruthy();
    act(() => vi.advanceTimersByTime(5_000));
    expect((answerAsk.mock.calls[0]![0] as { action: AskAction }).action).toBe(AskAction.APPROVE);
  });
});

describe("A tool permission", () => {
  it("offers Approve once and Deny", async () => {
    renderAt("/agent/claude:demo-triage");
    const d = await screen.findByRole("region", { name: "triage asks" });
    expect(rows(d).map((b) => b.querySelector(".ask-row-label")!.textContent)).toEqual(["Approve once", "Deny"]);
  });
});

describe("Stop", () => {
  it("sits in the top bar while the agent works, waits with Undo, then stops it once", async () => {
    const stopRun = vi.fn().mockResolvedValue(create(StopRunResponseSchema, { status: queued(Verb.STOP) }));
    renderAt("/agent/claude:demo-blog", everyAsk({ stopRun }));
    const stop = await screen.findByRole("button", { name: "Stop" });
    fakeTimers();
    fireEvent.click(stop);
    expect(screen.getByText("Stopping in 5 s")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    act(() => vi.advanceTimersByTime(10_000));
    expect(stopRun).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Stop" }));
    act(() => vi.advanceTimersByTime(5_000));
    expect(stopRun).toHaveBeenCalledTimes(1);
    expect(stopRun.mock.calls[0]![0]).toMatchObject({ botKey: "claude:demo-blog", runId: "demo-blog-3" });
  });

  it("on the demo: the agent stops and the run says so", async () => {
    window.localStorage.setItem("semper.sendHold", "0");
    renderAt("/agent/claude:demo-blog", demoData(now, { everyAsk: true, answerDeliverMs: 50 }));
    fireEvent.click(await screen.findByRole("button", { name: "Stop" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Stop" })).toBeNull());
    expect(await screen.findByText("The run was stopped.")).toBeTruthy();
  });

  it("stops a Claude agent the same way (DECISIONS 102)", async () => {
    const stopRun = vi.fn().mockResolvedValue(create(StopRunResponseSchema, { status: queued(Verb.STOP) }));
    renderAt("/agent/claude:demo-builder", everyAsk({ stopRun }));
    const stop = await screen.findByRole("button", { name: "Stop" });
    fakeTimers();
    fireEvent.click(stop);
    expect(screen.getByText("Stopping in 5 s")).toBeTruthy();
    act(() => vi.advanceTimersByTime(5_000));
    expect(stopRun).toHaveBeenCalledTimes(1);
    expect(stopRun.mock.calls[0]![0]).toMatchObject({ botKey: "claude:demo-builder", runId: "demo-builder-2" });
  });

  it("on the demo: the Claude agent stops and the run says so", async () => {
    window.localStorage.setItem("semper.sendHold", "0");
    renderAt("/agent/claude:demo-builder", demoData(now, { everyAsk: true, answerDeliverMs: 50 }));
    fireEvent.click(await screen.findByRole("button", { name: "Stop" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Stop" })).toBeNull());
    expect(await screen.findByText("The run was stopped.")).toBeTruthy();
  });

  it("is not offered for an idle agent, or when the provider cannot stop", async () => {
    renderAt("/agent/hermes:demo-research");
    await screen.findByRole("heading", { level: 1, name: "research" });
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
  });
});

describe("Rating a run", () => {
  it("waits with Undo, then rates it once", async () => {
    const rateRun = vi.fn().mockResolvedValue(create(RateRunResponseSchema, { status: queued(Verb.RATE) }));
    renderAt("/run/demo-blog-2", everyAsk({ rateRun }));
    const run = await waitFor(() => {
      const r = document.getElementById("run-demo-blog-2");
      expect(r).toBeTruthy();
      return r!;
    });
    const group = await within(run).findByRole("group", { name: "Rate this run" });
    fakeTimers();
    fireEvent.click(within(group).getByRole("button", { name: "Not good" }));
    expect(within(run).getByText("Rating it not good in 5 s")).toBeTruthy();
    act(() => vi.advanceTimersByTime(5_000));
    expect(rateRun).toHaveBeenCalledTimes(1);
    expect(rateRun.mock.calls[0]![0]).toMatchObject({ runId: "demo-blog-2", rating: RunRating.NOT_GOOD });
  });
});

describe("Routines in the Details panel", () => {
  it("lists them on or paused, each with Run now, and pauses one after Undo", async () => {
    const actOnRoutine = vi.fn().mockResolvedValue(create(ActOnRoutineResponseSchema, { status: queued(Verb.ROUTINE) }));
    window.localStorage.setItem("semper.routinePause", "on"); // Pause and Resume are a setting (off by default)
    renderAt("/agent/claude:demo-triage", everyAsk({ actOnRoutine }));
    fireEvent.click(await screen.findByRole("button", { name: "Details" }));
    const section = await screen.findByRole("region", { name: "Routines" });
    const alerts = await within(section).findByRole("group", { name: "Hourly alert check" });
    const weekend = within(section).getByRole("group", { name: "Weekend digest" });
    expect(within(alerts).getByText("On")).toBeTruthy();
    expect(within(weekend).getByText("Paused")).toBeTruthy();
    expect(within(alerts).getByText("Every hour, on the quarter hour")).toBeTruthy();
    expect(within(weekend).getByText(/^Last ran /)).toBeTruthy();
    expect(within(alerts).getByRole("button", { name: "Run now" })).toBeTruthy();
    expect(within(weekend).getByRole("button", { name: "Run now" })).toBeTruthy();
    expect(within(weekend).getByRole("button", { name: "Resume" })).toBeTruthy();
    fakeTimers();
    fireEvent.click(within(alerts).getByRole("button", { name: "Pause" }));
    expect(within(alerts).getByText("Pausing Hourly alert check in 5 s")).toBeTruthy();
    act(() => vi.advanceTimersByTime(5_000));
    expect(actOnRoutine).toHaveBeenCalledTimes(1);
    expect(actOnRoutine.mock.calls[0]![0]).toMatchObject({ botKey: "claude:demo-triage", routineId: "auto-alerts", action: RoutineAction.PAUSE });
  });

  it("pauses one in the demo source, and the roster shows it paused", async () => {
    window.localStorage.setItem("semper.routinePause", "on"); // Pause and Resume are a setting (off by default)
    const history = createMemoryHistory({ initialEntries: ["/agent/claude:demo-triage"] });
    render(<App data={demoData(now, { everyAsk: true, answerDeliverMs: 50 })} since={since} now={now} history={history} demo sendHoldMs={50} />);
    fireEvent.click(await screen.findByRole("button", { name: "Details" }));
    const section = await screen.findByRole("region", { name: "Routines" });
    const alerts = await within(section).findByRole("group", { name: "Hourly alert check" });
    fireEvent.click(within(alerts).getByRole("button", { name: "Pause" }));
    await waitFor(() => expect(within(alerts).getByText("Paused")).toBeTruthy());
    expect(within(alerts).getByRole("button", { name: "Resume" })).toBeTruthy();
    expect(within(alerts).getByText(/^Claude took it\./)).toBeTruthy();
  });
});
