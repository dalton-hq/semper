import { afterEach, describe, expect, it, vi } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { Code, ConnectError } from "@connectrpc/connect";
import { App } from "../App";
import { askWords } from "./AskCard";
import { demoData, type DemoOptions } from "../demo/snapshot";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  ActionState,
  ActionStatusSchema,
  AnswerAskResponseSchema,
  AskAction,
  AskAnsweredBySchema,
  AskRiskSchema,
  AskSchema,
  BotHealth,
  Client,
  BotSchema,
  DetailSchema,
  GetSnapshotResponseSchema,
  InterruptKind,
  InterruptSchema,
  InterruptState,
  MessageSchema,
  ProviderHealth,
  SendPromptResponseSchema,
  SendState,
  type Ask,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { CHANGE_ASK, CONNECT_ASK, DRAFT_ASK, INBOX_ITEM, RESEARCH_ITEM, SOCIAL_ITEM } from "../test/asks";
import { provider, today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  vi.useRealTimers();
  window.localStorage.clear();
});

/** The demo with social's ask as a choice that also takes your words. */
function changeDemo(opts: DemoOptions = {}): SemperData {
  return demoData(now, { ...opts, asks: { [SOCIAL_ITEM]: CHANGE_ASK, ...opts.asks } });
}

function renderAt(path: string, data: SemperData = changeDemo(), sendHoldMs?: number) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />) };
}

/** social's choice, docked over the composer. */
function dock(): Promise<HTMLElement> {
  return screen.findByRole("region", { name: "social asks" });
}

function row(scope: HTMLElement, label: string): HTMLButtonElement {
  return within(within(scope).getByRole("group", { name: "Answers" })).getByRole("button", { name: new RegExp(`^${label}`) }) as HTMLButtonElement;
}

function answered(state: ActionState, error = "") {
  return create(AnswerAskResponseSchema, { status: { clientRequestId: "x", interruptId: "demo-int-social-ask", state, error } });
}

describe("The docked question on a phone", () => {
  afterEach(() => {
    delete window.semperPhone;
  });

  it("names no keys: a phone has none to press (DECISIONS 247)", async () => {
    window.semperPhone = {
      platform: "android",
      canApprove: true,
      canScan: false,
      link: vi.fn(),
      scan: vi.fn(),
      pair: vi.fn(),
      signApproval: vi.fn(),
      forget: vi.fn(),
    };
    renderAt("/agent/hermes:demo-social");
    const d = await dock();
    expect(within(d).getByText("A message instead may skip it.")).toBeTruthy();
    expect(within(d).queryByText(/Press 1/)).toBeNull();
  });
});

describe("The docked question", () => {
  it("lists the options as rows with their keys, the primary one marked, and small actions under them", async () => {
    renderAt("/agent/hermes:demo-social");
    const d = await dock();
    expect(within(d).getByText("Publish the weekly changelog post to the company page?")).toBeTruthy();
    const approve = row(d, "Approve");
    const notNow = row(d, "Not now");
    expect(approve.hasAttribute("data-primary")).toBe(true);
    expect(notNow.hasAttribute("data-primary")).toBe(false);
    expect([approve.getAttribute("aria-keyshortcuts"), notNow.getAttribute("aria-keyshortcuts")]).toEqual(["1", "2"]);
    // Text actions, not boxed buttons, and one quiet hint.
    expect(within(d).getByRole("button", { name: "Skip" }).className).toBe("text-action");
    // A box to say what to change, always beside the answers (DECISIONS 167).
    expect(within(d).getByRole("textbox", { name: "Tell social what to change" })).toBeTruthy();
    // Hermes has no app to open, so there is no link that goes nowhere.
    expect(within(d).queryByRole("link", { name: /^Open in/ })).toBeNull();
    expect(within(d).getByText("Press 1 or 2 to answer. A message instead may skip it.")).toBeTruthy();
    expect(d.querySelectorAll(".kbd")).toHaveLength(0);
    // The flow keeps a one-line record that points here (once the run's messages load).
    const record = await waitFor(() => {
      const r = document.getElementById("ask-demo-social-1-e2");
      expect(r).toBeTruthy();
      return r!;
    });
    expect(within(record).getByText("Needs you: Choose an answer")).toBeTruthy();
    expect(within(record).queryByRole("group", { name: "Answers" })).toBeNull();
    expect(document.body.textContent).not.toMatch(/cannot answer this kind of ask yet|comes in the next version/);
  });

  it("selects your pick at once and fades the others, and Undo takes it back with no call", async () => {
    const answerAsk = vi.fn();
    renderAt("/agent/hermes:demo-social", { ...changeDemo(), answerAsk });
    const d = await dock();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(row(d, "Approve"));
    expect(row(d, "Approve").getAttribute("aria-pressed")).toBe("true");
    expect(row(d, "Not now").hasAttribute("data-faded")).toBe(true);
    expect(within(d).getByText("Answering in 5 s")).toBeTruthy();
    fireEvent.click(within(d).getByRole("button", { name: "Undo" }));
    expect(row(d, "Approve").hasAttribute("aria-pressed")).toBe(false);
    act(() => vi.advanceTimersByTime(10_000));
    expect(answerAsk).not.toHaveBeenCalled();
  });

  it("lets you change your pick in the Undo window", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    renderAt("/agent/hermes:demo-social", { ...changeDemo(), answerAsk });
    const d = await dock();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(row(d, "Approve"));
    act(() => vi.advanceTimersByTime(2_000));
    fireEvent.click(row(d, "Not now"));
    expect(row(d, "Not now").getAttribute("aria-pressed")).toBe("true");
    act(() => vi.advanceTimersByTime(5_000));
    expect(answerAsk).toHaveBeenCalledTimes(1);
    expect((answerAsk.mock.calls[0]![0] as { values: string[] }).values).toEqual(["Not now"]);
  });

  it("sends exactly one AnswerAsk after the window, with the option's value, the ask's version and a request id", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    renderAt("/agent/hermes:demo-social", { ...changeDemo(), answerAsk });
    const d = await dock();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(row(d, "Approve"));
    act(() => vi.advanceTimersByTime(4_999));
    expect(answerAsk).not.toHaveBeenCalled();
    act(() => vi.advanceTimersByTime(1));
    expect(answerAsk).toHaveBeenCalledTimes(1);
    act(() => vi.advanceTimersByTime(10_000));
    expect(answerAsk).toHaveBeenCalledTimes(1);
    const req = answerAsk.mock.calls[0]![0] as { interruptId: string; entryHash: string; action: AskAction; values: string[]; clientRequestId: string };
    expect(req.interruptId).toBe("demo-int-social-ask");
    expect(req.entryHash).toBe("demo-social-1-e2-v1");
    expect(req.action).toBe(AskAction.CHOOSE);
    expect(req.values).toEqual(["Approve"]);
    expect(req.clientRequestId).toMatch(/^[0-9a-f-]{36}$/);
  });

  it("on the demo: a breathing light on your pick while it goes, then one line, You answered", async () => {
    renderAt("/agent/hermes:demo-social", changeDemo({ answerDeliverMs: 150, answerConfirmMs: 300, replyDelayMs: 50 }), 0);
    const d = await dock();
    fireEvent.click(row(d, "Approve"));
    await waitFor(() => expect(row(d, "Approve").querySelector('.light-shape[data-state="working"]')).toBeTruthy());
    expect(row(d, "Approve").disabled).toBe(true);
    // No lines of text while it goes.
    expect(screen.queryByText(/Sending your answer…|took it|Waiting to see it land/)).toBeNull();
    await waitFor(() => expect(screen.getAllByText("You answered Approve").length).toBeGreaterThan(0));
    const record = document.getElementById("ask-demo-social-1-e2")!;
    expect(within(record).getByText("You answered Approve")).toBeTruthy();
    expect(record.querySelector(".ask-done .light-shape")).toBeTruthy();
    expect(record.querySelector(".ask-done time")).toBeTruthy();
    expect(await screen.findByText("Published. The weekly changelog post is live on the company page.")).toBeTruthy();
  });

  it("on the demo: Skip clears it", async () => {
    renderAt("/agent/hermes:demo-social", changeDemo({ answerDeliverMs: 5, answerConfirmMs: 5, replyDelayMs: 5 }), 0);
    const d = await dock();
    fireEvent.click(within(d).getByRole("button", { name: "Skip" }));
    await waitFor(() => expect(screen.getAllByText("You skipped it").length).toBeGreaterThan(0));
  });

  it("shows a refusal in one short line, with the options back", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.REJECTED, "The choice changed in Hermes"));
    renderAt("/agent/hermes:demo-social", { ...changeDemo(), answerAsk }, 0);
    const d = await dock();
    fireEvent.click(row(d, "Not now"));
    expect(await within(d).findByText("Not answered: The choice changed in Hermes.")).toBeTruthy();
    expect(row(d, "Approve").hasAttribute("aria-pressed")).toBe(false);
  });

  it("treats a refusal from the daemon the same way", async () => {
    const answerAsk = vi.fn().mockRejectedValue(new ConnectError("An answer is already on its way.", Code.FailedPrecondition));
    renderAt("/agent/hermes:demo-social", { ...changeDemo(), answerAsk }, 0);
    const d = await dock();
    fireEvent.click(row(d, "Approve"));
    expect(await within(d).findByText("Not answered: An answer is already on its way.")).toBeTruthy();
  });

  it("after a lost call, offers the options again only once a read shows the ask still open, and says so", async () => {
    const answerAsk = vi.fn().mockRejectedValue(new ConnectError("connection reset", Code.Unavailable));
    renderAt("/agent/hermes:demo-social", { ...changeDemo(), answerAsk }, 0);
    const d = await dock();
    fireEvent.click(row(d, "Approve"));
    expect(await within(d).findByText("Semper could not confirm your last answer, and the ask is still open. You can answer again.")).toBeTruthy();
    expect(within(d).getByRole("group", { name: "Answers" })).toBeTruthy();
    expect(answerAsk).toHaveBeenCalledTimes(1);
  });

  it("when the daemon cannot tell either, holds the options back until Check again reads the ask open", async () => {
    const demo = changeDemo();
    let inFlight = false;
    const data: SemperData = {
      ...demo,
      answerAsk: vi.fn().mockImplementation(async () => {
        inFlight = true;
        return answered(ActionState.UNKNOWN, "Semper could not confirm the answer.");
      }),
      async getSnapshot(req, opts) {
        const snap = await demo.getSnapshot(req, opts);
        // A copy, never the demo's own interrupt.
        snap.interrupts = snap.interrupts.map((i) =>
          i.id === "demo-int-social-ask" && inFlight
            ? create(InterruptSchema, { ...i, pending: create(ActionStatusSchema, { interruptId: i.id, state: ActionState.UNKNOWN }) })
            : i,
        );
        return snap;
      },
    };
    renderAt("/agent/hermes:demo-social", data, 0);
    const d = await dock();
    fireEvent.click(row(d, "Approve"));
    expect(await within(d).findByText("Semper could not confirm. Check in Hermes before answering again.")).toBeTruthy();
    await new Promise((r) => setTimeout(r, 50));
    expect(within(d).queryByRole("group", { name: "Answers" })).toBeNull();
    inFlight = false;
    fireEvent.click(within(d).getByRole("button", { name: "Check again" }));
    expect(await within(d).findByRole("group", { name: "Answers" })).toBeTruthy();
  });

  it("names an answer given in Hermes, in one line, with no dock", async () => {
    const demo = changeDemo();
    const data: SemperData = {
      ...demo,
      async getSnapshot(req, opts) {
        const snap = await demo.getSnapshot(req, opts);
        snap.interrupts = snap.interrupts.filter((i) => i.id !== "demo-int-social-ask");
        return snap;
      },
      async getRun(req, opts) {
        const got = await demo.getRun(req, opts);
        got.messages = got.messages.map((m) => (m.ask ? create(MessageSchema, { ...m, ask: create(AskSchema, { ...m.ask, answeredValue: "Not now" }) }) : m));
        return got;
      },
    };
    renderAt("/agent/hermes:demo-social", data);
    expect(await screen.findByText("Answered Not now in Hermes")).toBeTruthy();
    expect(screen.queryByRole("region", { name: "social asks" })).toBeNull();
    expect(screen.queryByRole("group", { name: "Answers" })).toBeNull();
  });
});

describe("What an approval would run or send (DECISIONS 347)", () => {
  const input = "Exports stop at 500 rows.\n\nSee the log.";
  /** triage's approval, as a Semper bot's call to a connector's tool. */
  function toolCall(): SemperData {
    const demo = demoData(now, { everyAsk: true });
    return {
      ...demo,
      async getSnapshot(req, opts) {
        const snap = await demo.getSnapshot(req, opts);
        snap.interrupts = snap.interrupts.map((i) =>
          i.id === "demo-int-triage-tool" && i.ask
            ? create(InterruptSchema, {
                ...i,
                ask: create(AskSchema, {
                  ...i.ask,
                  kind: "permission",
                  prompt: "Use “create issue” in Tracker?",
                  details: [
                    { key: "answer", value: "none" },
                    { key: "body", value: input },
                    { key: "labels", value: "" },
                  ].map((d) => create(DetailSchema, d)),
                }),
              })
            : i,
        );
        return snap;
      },
    };
  }

  /** The names and values a card shows, in order. */
  function shown(card: Element): string[] {
    return [...card.querySelectorAll(".ask-details > div")].map((d) => `${d.querySelector("dt")!.textContent}=${d.querySelector("dd")!.textContent}`);
  }
  const all = ["answer=none", `body=${input}`, "labels=empty"];

  it("with one ask open, the dock shows every input whole beside Approve once, and through Undo", async () => {
    renderAt("/agent/claude:demo-triage", toolCall());
    const d = await screen.findByRole("region", { name: "triage asks" });
    const approve = within(d).getByRole("button", { name: /Approve once/ });
    expect(shown(d)).toEqual(all);
    fireEvent.click(approve);
    await within(d).findByRole("button", { name: /Undo/ });
    expect(shown(d)).toEqual(all);
  });

  it("so does its card in the Inbox", async () => {
    renderAt("/", toolCall());
    await screen.findAllByRole("button", { name: /Approve once/ });
    const card = [...document.querySelectorAll<HTMLElement>(".inbox-card")].find((c) => c.textContent!.startsWith("triage"))!;
    expect(within(card).getByRole("button", { name: /Approve once/ })).toBeTruthy();
    expect(shown(card)).toEqual(all);
  });
});

describe("Who answered, and the risk line (DECISIONS 207, 209)", () => {
  it("says an answer sent from Semper was yours, when and from where", async () => {
    const demo = changeDemo();
    const data: SemperData = {
      ...demo,
      async getSnapshot(req, opts) {
        const snap = await demo.getSnapshot(req, opts);
        snap.interrupts = snap.interrupts.filter((i) => i.id !== "demo-int-social-ask");
        return snap;
      },
      async getRun(req, opts) {
        const got = await demo.getRun(req, opts);
        got.messages = got.messages.map((m) =>
          m.ask
            ? create(MessageSchema, {
                ...m,
                ask: create(AskSchema, {
                  ...m.ask,
                  answeredValue: "Approve",
                  answeredBy: create(AskAnsweredBySchema, { at: timestampFromDate(today(2, 14)), client: Client.DESKTOP, action: AskAction.CHOOSE, state: ActionState.DELIVERED }),
                }),
              })
            : m,
        );
        return got;
      },
    };
    renderAt("/agent/hermes:demo-social", data);
    expect(await screen.findByText("Answered by you at 02:14 from the desktop app: Approve")).toBeTruthy();
    expect(screen.queryByText("Answered Approve in Hermes")).toBeNull();
  });

  it("shows what saying yes does, only where Semper knows it", async () => {
    const demo = changeDemo();
    const risk = create(AskRiskSchema, { does: "Sends an email to dana@example.com.", undo: "An email cannot be taken back once it is sent." });
    const data: SemperData = {
      ...demo,
      async getSnapshot(req, opts) {
        const snap = await demo.getSnapshot(req, opts);
        snap.interrupts = snap.interrupts.map((i) => (i.id === "demo-int-social-ask" && i.ask ? create(InterruptSchema, { ...i, ask: create(AskSchema, { ...i.ask, risk }) }) : i));
        return snap;
      },
    };
    renderAt("/agent/hermes:demo-social", data);
    const d = await dock();
    expect(within(d).getByText("Sends an email to dana@example.com. An email cannot be taken back once it is sent.")).toBeTruthy();
  });

  it("says nothing of risk when the ask carries none", async () => {
    renderAt("/agent/hermes:demo-social");
    const d = await dock();
    expect(d.querySelector(".ask-risk")).toBeNull();
  });

  it("tells the daemon where the answer came from: a browser tab here", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    renderAt("/agent/hermes:demo-social", { ...changeDemo(), answerAsk }, 0);
    const d = await dock();
    fireEvent.click(row(d, "Approve"));
    await waitFor(() => expect(answerAsk).toHaveBeenCalledTimes(1));
    expect((answerAsk.mock.calls[0]![0] as { client: Client }).client).toBe(Client.BROWSER);
  });
});

describe("Ask keys", () => {
  it("picks with a number from anywhere outside a text box; S inside the dock is Not now, never Skip", async () => {
    renderAt("/agent/hermes:demo-social");
    const d = await dock();
    fireEvent.keyDown(document.body, { key: "2" });
    expect(row(d, "Not now").getAttribute("aria-pressed")).toBe("true");
    expect(within(d).getByText("Answering in 5 s")).toBeTruthy();
    fireEvent.click(within(d).getByRole("button", { name: "Undo" }));
    d.focus();
    fireEvent.keyDown(d, { key: "s" });
    expect(within(d).queryByText(/Skipping in/)).toBeNull();
    expect(within(d).getByText("Not now in 5 s")).toBeTruthy();
  });

  it("ignores numbers typed in the composer, with a modifier, or with no option", async () => {
    renderAt("/agent/hermes:demo-social");
    const d = await dock();
    fireEvent.keyDown(screen.getByRole("textbox", { name: "Message social" }), { key: "1" });
    fireEvent.keyDown(document.body, { key: "1", metaKey: true });
    fireEvent.keyDown(document.body, { key: "7" });
    expect(within(d).queryByText(/Answering in/)).toBeNull();
  });

  it("R puts you in the ask's own box; keys typed there never answer it or set it aside", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    renderAt("/agent/hermes:demo-social", { ...changeDemo(), answerAsk }, 0);
    const d = await dock();
    d.focus();
    fireEvent.keyDown(d, { key: "r" });
    const box = within(d).getByRole("textbox", { name: "Tell social what to change" });
    expect(document.activeElement).toBe(box);
    for (const key of ["1", "s", "x"]) fireEvent.keyDown(box, { key });
    expect(answerAsk).not.toHaveBeenCalled();
    expect(within(d).queryByText(/Not now in|Dismissing in/)).toBeNull();
    fireEvent.change(box, { target: { value: "Hold it until Monday" } });
    fireEvent.keyDown(box, { key: "Enter" });
    await waitFor(() => expect(answerAsk).toHaveBeenCalledTimes(1));
    expect(answerAsk.mock.calls[0]![0]).toMatchObject({ interruptId: "demo-int-social-ask", action: AskAction.CHANGE, text: "Hold it until Monday" });
  });
});

/** The Inbox card that shows this prompt. */
async function inboxCard(prompt: string): Promise<HTMLElement> {
  const list = await screen.findByRole("list", { name: "Needs you, soonest first" });
  return within(list).getByText(prompt).closest("li") as HTMLElement;
}

describe("Saying what to change (DECISIONS 167)", () => {
  it("every ask in the Inbox that takes words has a box for them, beside its answers", async () => {
    renderAt("/", withSocialAsk({ actions: [AskAction.REPLY, AskAction.HAND_OFF], whyNot: "Answer it in Hermes." }, changeDemo({ everyAsk: true, asks: { [INBOX_ITEM]: DRAFT_ASK, [RESEARCH_ITEM]: CONNECT_ASK } })));
    const list = await screen.findByRole("list", { name: "Needs you, soonest first" });
    await within(list).findByText("Re: Was the API down yesterday?");
    // An agent that calls the connector takes words as its typed answer instead (DECISIONS 175).
    const asks = [...list.querySelectorAll<HTMLElement>(".inbox-card[data-ask]")].filter((c) => within(c).queryByRole("link", { name: /^(inbox|research|social|triage),/ }));
    expect(asks).toHaveLength(4);
    for (const card of asks) expect(within(card).getAllByRole("textbox", { name: /^Tell .+ what to change$/ })).toHaveLength(1);
    // The draft keeps Send it and Discard; asking for changes discards it.
    const draft = await inboxCard("Re: Was the API down yesterday?");
    expect(row(draft, "Send it")).toBeTruthy();
    expect(within(draft).getByRole("textbox", { name: "Tell inbox what to change" })).toBeTruthy();
    expect(within(draft).getByRole("button", { name: "Discard and reply" })).toBeTruthy();
    const cardOf = (agent: string) => within(list).getByRole("textbox", { name: `Tell ${agent} what to change` }).closest("li") as HTMLElement;
    expect(within(cardOf("triage")).getByRole("button", { name: "Deny and reply" })).toBeTruthy();
    // An ask with no no: the words go as a reply beside it.
    expect(within(cardOf("social")).getByRole("button", { name: "Reply" })).toBeTruthy();
  });

  it("continues a list on Shift+Enter in the ask's box (DECISIONS 191)", async () => {
    renderAt("/");
    const card = await inboxCard("Publish the weekly changelog post to the company page?");
    const box = within(card).getByRole("textbox", { name: "Tell social what to change" }) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: "- shorter" } });
    box.setSelectionRange(box.value.length, box.value.length);
    fireEvent.keyDown(box, { key: "Enter", shiftKey: true });
    expect(box.value).toBe("- shorter\n- ");
  });

  it("asking for changes turns this version down: the ask's no and your words, as one answer after the Undo window", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    renderAt("/", { ...changeDemo(), answerAsk });
    const card = await inboxCard("Publish the weekly changelog post to the company page?");
    const box = within(card).getByRole("textbox", { name: "Tell social what to change" }) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: "Make it two lines shorter" } });
    // Shift+Enter is a new line, never a send.
    fireEvent.keyDown(box, { key: "Enter", shiftKey: true });
    expect(within(card).queryByText(/in 5 s/)).toBeNull();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.keyDown(box, { key: "Enter" });
    expect(within(card).getByText("Skipping it and sending your changes in 5 s")).toBeTruthy();
    // Undo: nothing went, and your words are still in the box.
    fireEvent.click(within(card).getByRole("button", { name: "Undo" }));
    expect(answerAsk).not.toHaveBeenCalled();
    expect((within(card).getByRole("textbox", { name: "Tell social what to change" }) as HTMLTextAreaElement).value).toBe("Make it two lines shorter");
    fireEvent.click(within(card).getByRole("button", { name: "Skip and reply" }));
    act(() => vi.advanceTimersByTime(5_000));
    expect(answerAsk).toHaveBeenCalledTimes(1);
    expect(answerAsk.mock.calls[0]![0]).toMatchObject({ interruptId: "demo-int-social-ask", action: AskAction.CHANGE, text: "Make it two lines shorter", values: [] });
  });

  it("on the demo: the version leaves, one line says you asked for changes, and the agent takes them", async () => {
    renderAt("/agent/hermes:demo-social", changeDemo({ answerDeliverMs: 150, answerConfirmMs: 300, replyDelayMs: 50 }), 0);
    const d = await dock();
    fireEvent.change(within(d).getByRole("textbox", { name: "Tell social what to change" }), { target: { value: "Shorter, please" } });
    fireEvent.click(within(d).getByRole("button", { name: "Skip and reply" }));
    expect((await screen.findAllByText("You asked for changes")).length).toBeGreaterThan(0);
    expect(await screen.findByText(/will bring you a new one with your changes/)).toBeTruthy();
  });

  it("where the ask has no no, your words go as a reply beside it, with Undo, and the ask stays open", async () => {
    const sendPrompt = vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
    renderAt("/", { ...withSocialAsk({ actions: [AskAction.REPLY, AskAction.HAND_OFF], whyNot: "Answer it in Hermes." }), sendPrompt });
    const card = await inboxCard("Publish the weekly changelog post to the company page?");
    const box = within(card).getByRole("textbox", { name: "Tell social what to change" }) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: "Make it two lines shorter" } });
    fireEvent.keyDown(box, { key: "Enter" });
    expect(within(card).getByText("Sending in 5 s")).toBeTruthy();
    // Undo puts your words back in the box, and nothing went.
    fireEvent.click(within(card).getByRole("button", { name: "Undo" }));
    expect(sendPrompt).not.toHaveBeenCalled();
    const again = within(card).getByRole("textbox", { name: "Tell social what to change" }) as HTMLTextAreaElement;
    expect(again.value).toBe("Make it two lines shorter");
    fireEvent.click(within(card).getByRole("button", { name: "Reply" }));
    fireEvent.click(within(card).getByRole("button", { name: "Send now" }));
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledTimes(1));
    expect(sendPrompt.mock.calls[0]![0]).toMatchObject({ botKey: "hermes:demo-social", text: "Make it two lines shorter", replyToEntryId: "demo-social-1-e2" });
    expect(await within(card).findByText(/^You replied at \d\d:\d\d:$/)).toBeTruthy();
    expect(within(card).getByText("Make it two lines shorter")).toBeTruthy();
    expect((within(card).getByRole("textbox", { name: "Tell social what to change" }) as HTMLTextAreaElement).value).toBe("");
  });

  it("its button stays off until there are words", async () => {
    renderAt("/");
    const card = await inboxCard("Publish the weekly changelog post to the company page?");
    const send = within(card).getByRole("button", { name: "Skip and reply" }) as HTMLButtonElement;
    expect(send.disabled).toBe(true);
    fireEvent.change(within(card).getByRole("textbox", { name: "Tell social what to change" }), { target: { value: "   " } });
    expect(send.disabled).toBe(true);
  });
});

/** social's ask as another kind of choice: the same interrupt and message, with these fields. */
function withSocialAsk(extra: MessageInitShape<typeof AskSchema>, base: SemperData = changeDemo()): SemperData {
  const add = create(AskSchema, extra);
  const patch = (ask: Ask): Ask => {
    const out = create(AskSchema, { ...ask });
    for (const k of Object.keys(extra)) (out as unknown as Record<string, unknown>)[k] = (add as unknown as Record<string, unknown>)[k];
    return out;
  };
  return {
    ...base,
    async getSnapshot(req, opts) {
      const snap = await base.getSnapshot(req, opts);
      snap.interrupts = snap.interrupts.map((i) => (i.id === "demo-int-social-ask" && i.ask ? create(InterruptSchema, { ...i, ask: patch(i.ask) }) : i));
      return snap;
    },
    async getRun(req, opts) {
      const got = await base.getRun(req, opts);
      got.messages = got.messages.map((m) => (m.ask ? create(MessageSchema, { ...m, ask: patch(m.ask) }) : m));
      return got;
    },
  };
}

const opts = (...labels: string[]) => labels.map((l) => ({ label: l, value: l.toLowerCase() }));

/** The live "Weekend menu picks" shape (DECISIONS 097), made up. */
const STEPS = {
  prompt: "Weekend menu picks",
  options: [],
  steps: [
    { prompt: "Mains for the week?", multiSelect: true, options: opts("Chicken", "Beef", "Tofu") },
    { prompt: "Sides", multiSelect: true, allowCustom: true, options: opts("Rice", "Greens") },
    { prompt: "Breakfast", options: opts("Oats", "Eggs") },
  ],
};

function step(scope: HTMLElement, prompt: string): HTMLElement {
  return within(within(scope).getByRole("group", { name: "Answers" })).getByRole("group", { name: prompt });
}

describe("A choice with several picks or in steps", () => {
  it("shows every step with its question, its options as toggles, and one Send answer", async () => {
    renderAt("/agent/hermes:demo-social", withSocialAsk(STEPS));
    const d = await dock();
    expect(within(d).getByText("Weekend menu picks")).toBeTruthy();
    const mains = step(d, "Mains for the week?");
    expect(within(mains).getAllByRole("checkbox").map((b) => b.querySelector(".ask-row-label")?.textContent)).toEqual(["Chicken", "Beef", "Tofu"]);
    expect(within(mains).getByText("Pick any.")).toBeTruthy();
    const breakfast = step(d, "Breakfast");
    expect(within(breakfast).getAllByRole("radio")).toHaveLength(2);
    expect(within(breakfast).getByText("Pick one.")).toBeTruthy();
    // Only Sides takes a typed answer.
    expect(within(step(d, "Sides")).getByRole("textbox", { name: "Your own answer: Sides" })).toBeTruthy();
    expect(within(mains).queryByRole("textbox")).toBeNull();
    const send = within(d).getByRole("button", { name: "Send answer" }) as HTMLButtonElement;
    expect(send.disabled).toBe(true);
    // Skip and the box for your words stay; no number keys.
    expect(within(d).getByRole("button", { name: "Skip" })).toBeTruthy();
    expect(within(d).getByRole("textbox", { name: "Tell social what to change" })).toBeTruthy();
    expect(within(d).queryByText(/Press 1/)).toBeNull();
    expect(d.textContent).not.toMatch(/no options to pick/);
  });

  it("sends every step's picks once, after the Undo window", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    renderAt("/agent/hermes:demo-social", { ...withSocialAsk(STEPS), answerAsk });
    const d = await dock();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    const mains = step(d, "Mains for the week?");
    fireEvent.click(within(mains).getByRole("checkbox", { name: /Tofu/ }));
    fireEvent.click(within(mains).getByRole("checkbox", { name: /Chicken/ }));
    expect(within(mains).getByRole("checkbox", { name: /Tofu/ }).getAttribute("aria-checked")).toBe("true");
    fireEvent.change(within(step(d, "Sides")).getByRole("textbox"), { target: { value: " roast potatoes " } });
    fireEvent.click(within(step(d, "Breakfast")).getByRole("radio", { name: /Eggs/ }));
    fireEvent.click(within(d).getByRole("button", { name: "Send answer" }));
    expect(within(d).getByText("Answering in 5 s")).toBeTruthy();
    act(() => vi.advanceTimersByTime(5_000));
    expect(answerAsk).toHaveBeenCalledTimes(1);
    const req = answerAsk.mock.calls[0]![0] as { action: AskAction; values: string[]; text: string; steps: { values: string[]; text: string }[] };
    expect(req.action).toBe(AskAction.CHOOSE);
    expect(req.values).toEqual([]);
    expect(req.steps).toEqual([
      { values: ["chicken", "tofu"], text: "" },
      { values: [], text: "roast potatoes" },
      { values: ["eggs"], text: "" },
    ]);
  });

  it("Undo keeps your picks and sends nothing", async () => {
    const answerAsk = vi.fn();
    renderAt("/agent/hermes:demo-social", { ...withSocialAsk(STEPS), answerAsk });
    const d = await dock();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.click(within(step(d, "Breakfast")).getByRole("radio", { name: /Oats/ }));
    fireEvent.click(within(d).getByRole("button", { name: "Send answer" }));
    fireEvent.click(within(d).getByRole("button", { name: "Undo" }));
    act(() => vi.advanceTimersByTime(10_000));
    expect(answerAsk).not.toHaveBeenCalled();
    expect(within(step(d, "Breakfast")).getByRole("radio", { name: /Oats/ }).getAttribute("aria-checked")).toBe("true");
    expect((within(d).getByRole("button", { name: "Send answer" }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("number keys never answer it", async () => {
    renderAt("/agent/hermes:demo-social", withSocialAsk(STEPS));
    const d = await dock();
    fireEvent.keyDown(document.body, { key: "1" });
    d.focus();
    fireEvent.keyDown(d, { key: "2" });
    expect(within(d).queryByText(/Answering in/)).toBeNull();
    expect(within(step(d, "Breakfast")).getByRole("radio", { name: /Oats/ }).getAttribute("aria-checked")).toBe("false");
  });

  it("a multi-select choice in the Inbox: its options as toggles, picks and a typed answer go as values and text", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    const multi = { prompt: "Which repos?", multiSelect: true, allowCustom: true, options: opts("Site", "API", "Docs") };
    renderAt("/", { ...withSocialAsk(multi), answerAsk }, 0);
    const list = await screen.findByRole("list", { name: "Needs you, soonest first" });
    const item = within(list).getByText("Publish the weekly changelog post to the company page?").closest("li") as HTMLElement;
    const answers = within(item).getByRole("group", { name: "Answers" });
    expect(within(answers).getAllByRole("checkbox")).toHaveLength(3);
    expect(within(item).getByText(/Pick any\./)).toBeTruthy();
    fireEvent.click(within(answers).getByRole("checkbox", { name: /Docs/ }));
    fireEvent.click(within(answers).getByRole("checkbox", { name: /Site/ }));
    fireEvent.change(within(answers).getByRole("textbox", { name: "Your own answer" }), { target: { value: "the wiki" } });
    fireEvent.click(within(item).getByRole("button", { name: "Send answer" }));
    await waitFor(() => expect(answerAsk).toHaveBeenCalledTimes(1));
    const req = answerAsk.mock.calls[0]![0] as { values: string[]; text: string; steps: unknown[] };
    expect(req.values).toEqual(["site", "docs"]);
    expect(req.text).toBe("the wiki");
    expect(req.steps).toEqual([]);
  });
});

describe("A Claude ask", () => {
  it("opens its session in the workspace the key belongs to (DECISIONS 103)", async () => {
    const base = changeDemo();
    const builder = create(BotSchema, {
      botKey: "claude:agent_01a",
      provider: "claude",
      providerBotId: "agent_01a",
      name: "Builder",
      health: BotHealth.NEEDS_YOU,
      receiptCompliance: -1,
    });
    const ask = create(InterruptSchema, {
      id: "int-claude-1",
      kind: InterruptKind.APPROVAL,
      state: InterruptState.OPEN,
      botKey: builder.botKey,
      runId: "run-claude-1",
      title: "Run: npm run build",
      createdAt: timestampFromDate(now),
      resolvable: true,
      ask: { kind: "permission", entryId: "sesn_01a:sevt_02", entryHash: "h1", prompt: "Run: npm run build", actions: [AskAction.APPROVE, AskAction.DENY], status: "pending" },
    });
    const claude = provider(ProviderHealth.OK, now, { provider: "claude", credentialSource: "keychain", workspaceId: "wrkspc_01team" });
    renderAt("/agent/claude:agent_01a", {
      ...base,
      async getSnapshot(req) {
        const s = await base.getSnapshot(req);
        return create(GetSnapshotResponseSchema, { ...s, bots: [...s.bots, builder], interrupts: [...s.interrupts, ask], providers: [...s.providers.filter((p) => p.provider !== "claude"), claude] });
      },
    });
    const d = await screen.findByRole("region", { name: "Builder asks" });
    expect(within(d).getByRole("link", { name: "Open in Claude" }).getAttribute("href")).toBe(
      "https://platform.claude.com/workspaces/wrkspc_01team/sessions/sesn_01a?event=sevt_02",
    );
    // Approve and Deny only: no words go with this one.
    expect(within(d).queryByRole("textbox", { name: /what to change/ })).toBeNull();
  });

  it("says no with what to change, as one answer that carries your words (DECISIONS 167)", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    renderAt("/agent/claude:agent_01a", { ...claudeAsk([AskAction.APPROVE, AskAction.DENY, AskAction.CHANGE]), answerAsk }, 0);
    const d = await screen.findByRole("region", { name: "Builder asks" });
    expect(row(d, "Approve once")).toBeTruthy();
    const send = within(d).getByRole("button", { name: "Deny and reply" });
    fireEvent.change(within(d).getByRole("textbox", { name: "Tell Builder what to change" }), { target: { value: "Build on the staging runner" } });
    fireEvent.click(send);
    await waitFor(() => expect(answerAsk).toHaveBeenCalledTimes(1));
    expect(answerAsk.mock.calls[0]![0]).toMatchObject({ interruptId: "int-claude-1", action: AskAction.CHANGE, text: "Build on the staging runner", values: [] });
  });
});

/** Builder, a Claude agent, waiting on one tool call that offers these actions. */
function claudeAsk(actions: AskAction[]): SemperData {
  const base = changeDemo();
  const builder = create(BotSchema, { botKey: "claude:agent_01a", provider: "claude", providerBotId: "agent_01a", name: "Builder", health: BotHealth.NEEDS_YOU, receiptCompliance: -1 });
  const ask = create(InterruptSchema, {
    id: "int-claude-1",
    kind: InterruptKind.APPROVAL,
    state: InterruptState.OPEN,
    botKey: builder.botKey,
    runId: "run-claude-1",
    title: "Run: npm run build",
    createdAt: timestampFromDate(now),
    resolvable: true,
    ask: { kind: "permission", entryId: "sesn_01a:sevt_02", entryHash: "h1", prompt: "Run: npm run build", actions, status: "pending" },
  });
  const claude = provider(ProviderHealth.OK, now, { provider: "claude", credentialSource: "keychain" });
  return {
    ...base,
    async getSnapshot(req) {
      const s = await base.getSnapshot(req);
      return create(GetSnapshotResponseSchema, { ...s, bots: [...s.bots, builder], interrupts: [...s.interrupts, ask], providers: [...s.providers, claude] });
    },
  };
}

/** social's ask as a sign-in form, made up. */
const SIGN_IN = {
  kind: "sign_in",
  prompt: "Sign in to Example",
  options: [],
  actions: [AskAction.SIGN_IN, AskAction.HAND_OFF],
  form: {
    title: "Sign in to Example",
    instruction: "Use the team account.",
    site: "app.example.com",
    saveAvailable: true,
    fields: [
      { id: "email", label: "Email", type: "text", required: true, defaultValue: "owner@example.com" },
      { id: "pass", label: "Password", type: "password", required: true, secret: true },
    ],
  },
};

const SECRET = {
  kind: "secret",
  prompt: "OpenAI key",
  options: [],
  actions: [AskAction.GIVE_SECRET, AskAction.HAND_OFF],
  form: {
    title: "OpenAI key",
    target: "The environment variable OPENAI_API_KEY on the agent's computer",
    fields: [{ id: "secret", label: "OpenAI key", type: "password", required: true, secret: true }],
  },
};

const TYPED = "correct-horse-battery";

function field(scope: HTMLElement, label: string): HTMLInputElement {
  return within(scope).getByLabelText(label) as HTMLInputElement;
}

describe("A sign-in or a secret answered in Semper", () => {
  it("shows the form: its words, each field with its label, the password masked for a password manager, the save box and one quiet line", async () => {
    renderAt("/agent/hermes:demo-social", withSocialAsk(SIGN_IN));
    const d = await dock();
    const form = within(d).getByRole("form", { name: "Sign in" });
    expect(within(d).getByText("Sign in to Example")).toBeTruthy();
    expect(within(form).getByText("Use the team account.")).toBeTruthy();
    const email = field(form, "Email");
    expect([email.type, email.autocomplete, email.value, email.required]).toEqual(["text", "username", "owner@example.com", true]);
    const pass = field(form, "Password");
    expect([pass.type, pass.autocomplete, pass.value]).toEqual(["password", "current-password", ""]);
    const save = within(form).getByRole("checkbox", { name: "Save in Hermes so the agent can sign in by itself next time" }) as HTMLInputElement;
    expect(save.checked).toBe(true);
    const signIn = within(form).getByRole("button", { name: "Sign in" }) as HTMLButtonElement;
    expect(signIn.disabled).toBe(true);
    fireEvent.change(pass, { target: { value: TYPED } });
    expect(signIn.disabled).toBe(false);
    expect(within(d).getByText("Semper sends this straight to Hermes and keeps no copy.")).toBeTruthy();
    expect(d.textContent).not.toMatch(/never handles/);
  });

  it("holds what you typed for the Undo window, sends it once, then forgets it", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    renderAt("/agent/hermes:demo-social", { ...withSocialAsk(SIGN_IN), answerAsk });
    const d = await dock();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    const form = within(d).getByRole("form", { name: "Sign in" });
    fireEvent.change(field(form, "Password"), { target: { value: TYPED } });
    fireEvent.click(within(form).getByRole("checkbox", { name: /Save in Hermes/ }));
    fireEvent.click(within(form).getByRole("button", { name: "Sign in" }));
    expect(within(d).getByText("Signing in in 5 s")).toBeTruthy();
    expect(field(d, "Password").disabled).toBe(true);
    act(() => vi.advanceTimersByTime(4_999));
    expect(answerAsk).not.toHaveBeenCalled();
    act(() => vi.advanceTimersByTime(1));
    expect(answerAsk).toHaveBeenCalledTimes(1);
    const req = answerAsk.mock.calls[0]![0] as {
      action: AskAction;
      entryHash: string;
      values: string[];
      text: string;
      steps: unknown[];
      formValues: { fieldId: string; value: string }[];
      saveInProvider: boolean;
    };
    expect(req.action).toBe(AskAction.SIGN_IN);
    expect(req.entryHash).not.toBe("");
    expect(req.formValues).toEqual([
      { fieldId: "email", value: "owner@example.com" },
      { fieldId: "pass", value: TYPED },
    ]);
    expect(req.saveInProvider).toBe(false);
    expect([req.values, req.text, req.steps]).toEqual([[], "", []]);
    // Once sent, no field on the page holds it.
    for (const input of Array.from(document.querySelectorAll("input"))) expect(input.value).not.toBe(TYPED);
  });

  it("Undo keeps what you typed and sends nothing", async () => {
    const answerAsk = vi.fn();
    renderAt("/agent/hermes:demo-social", { ...withSocialAsk(SIGN_IN), answerAsk });
    const d = await dock();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.change(field(d, "Password"), { target: { value: TYPED } });
    fireEvent.click(within(d).getByRole("button", { name: "Sign in" }));
    fireEvent.click(within(d).getByRole("button", { name: "Undo" }));
    act(() => vi.advanceTimersByTime(10_000));
    expect(answerAsk).not.toHaveBeenCalled();
    expect(field(d, "Password").value).toBe(TYPED);
    expect(field(d, "Password").disabled).toBe(false);
  });

  it("a secret: one masked field, where it goes, Send, and no save box", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    renderAt("/agent/hermes:demo-social", { ...withSocialAsk(SECRET), answerAsk }, 0);
    const d = await dock();
    const form = within(d).getByRole("form", { name: "The secret" });
    expect(within(form).getByText("Goes to: The environment variable OPENAI_API_KEY on the agent's computer")).toBeTruthy();
    expect(within(form).queryByRole("checkbox")).toBeNull();
    const key = field(form, "OpenAI key");
    expect([key.type, key.autocomplete]).toEqual(["password", "current-password"]);
    fireEvent.change(key, { target: { value: " sk-test-1 " } });
    fireEvent.click(within(form).getByRole("button", { name: "Send" }));
    await waitFor(() => expect(answerAsk).toHaveBeenCalledTimes(1));
    const req = answerAsk.mock.calls[0]![0] as { action: AskAction; formValues: { fieldId: string; value: string }[]; saveInProvider: boolean };
    expect([req.action, req.formValues, req.saveInProvider]).toEqual([AskAction.GIVE_SECRET, [{ fieldId: "secret", value: " sk-test-1 " }], false]);
  });

  it("while its switch is off, says so and lists what the form asks for", async () => {
    const off = { ...SIGN_IN, actions: [AskAction.HAND_OFF], whyNot: "Answering this from Semper is switched off. Answer it in its own app." };
    renderAt("/agent/hermes:demo-social", withSocialAsk(off));
    const d = await dock();
    expect(within(d).getByText(/Answering this from Semper is switched off/)).toBeTruthy();
    expect(within(d).getByText("It asks for: Email, Password.")).toBeTruthy();
    expect(within(d).queryByRole("form")).toBeNull();
    expect(d.querySelectorAll("input")).toHaveLength(0);
    expect(d.textContent).not.toMatch(/never handles/);
  });

  it("Skip says no to a sign-in: Skipping in 5 s with the form shown, then one AnswerAsk with nothing typed", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    const skippable = { ...SIGN_IN, actions: [AskAction.SIGN_IN, AskAction.SKIP, AskAction.REPLY, AskAction.HAND_OFF] };
    renderAt("/agent/hermes:demo-social", { ...withSocialAsk(skippable), answerAsk });
    const d = await dock();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.change(field(d, "Password"), { target: { value: TYPED } });
    fireEvent.click(within(d).getByRole("button", { name: "Skip" }));
    expect(within(d).getByText("Skipping in 5 s")).toBeTruthy();
    expect(field(d, "Password").disabled).toBe(true);
    act(() => vi.advanceTimersByTime(5_000));
    expect(answerAsk).toHaveBeenCalledTimes(1);
    const req = answerAsk.mock.calls[0]![0] as { action: AskAction; formValues: unknown[]; saveInProvider: boolean };
    expect([req.action, req.formValues, req.saveInProvider]).toEqual([AskAction.SKIP, [], false]);
  });

  it("a secret: say no in words, where the platform cannot turn one down", async () => {
    renderAt("/agent/hermes:demo-social", withSocialAsk({ ...SECRET, actions: [AskAction.GIVE_SECRET, AskAction.REPLY, AskAction.HAND_OFF] }));
    const d = await dock();
    expect(within(d).getByRole("textbox", { name: "Tell social what to change" })).toBeTruthy();
    expect(within(d).queryByRole("button", { name: "Skip" })).toBeNull();
    expect(within(d).getByText("To say no, say so below.")).toBeTruthy();
  });

  it("a form Semper does not fill: why, what it asks for, and Skip to say no", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    const vault = {
      ...SIGN_IN,
      actions: [AskAction.SKIP, AskAction.REPLY, AskAction.HAND_OFF],
      whyNot: "This form only saves to the platform's own vault, which Semper does not fill. Answer it there, or skip it.",
    };
    renderAt("/agent/hermes:demo-social", { ...withSocialAsk(vault), answerAsk }, 0);
    const d = await dock();
    expect(within(d).getByText(/only saves to the platform's own vault/)).toBeTruthy();
    expect(within(d).getByText("It asks for: Email, Password.")).toBeTruthy();
    expect(d.querySelectorAll("input")).toHaveLength(0);
    fireEvent.click(within(d).getByRole("button", { name: "Skip" }));
    await waitFor(() => expect(answerAsk).toHaveBeenCalledTimes(1));
    expect((answerAsk.mock.calls[0]![0] as { action: AskAction }).action).toBe(AskAction.SKIP);
  });

  it("shows every kind of field a form can have: a one-time code, a phone, a date, a checkbox and a pick from a list", async () => {
    const answerAsk = vi.fn().mockResolvedValue(answered(ActionState.QUEUED));
    const form = {
      ...SIGN_IN,
      form: {
        title: "Confirm it is you",
        fields: [
          { id: "otp_1", label: "Code from your phone", type: "otp", required: true, secret: true },
          { id: "phone", label: "Phone", type: "tel" },
          { id: "born", label: "Date of birth", type: "date" },
          { id: "terms", label: "I agree to the terms", type: "checkbox", required: true },
          { id: "region", label: "Region", type: "select", options: [{ label: "Europe", value: "eu" }, { label: "United States", value: "us" }] },
        ],
      },
    };
    renderAt("/agent/hermes:demo-social", { ...withSocialAsk(form), answerAsk }, 0);
    const d = await dock();
    const f = within(d).getByRole("form", { name: "Sign in" });
    const code = field(f, "Code from your phone");
    expect([code.type, code.autocomplete, code.inputMode]).toEqual(["text", "one-time-code", "numeric"]);
    expect([field(f, "Phone").type, field(f, "Date of birth").type]).toEqual(["tel", "date"]);
    const terms = within(f).getByRole("checkbox", { name: "I agree to the terms" }) as HTMLInputElement;
    const region = within(f).getByRole("combobox", { name: "Region" }) as HTMLSelectElement;
    expect(Array.from(region.options).map((o) => o.text)).toEqual(["Pick one", "Europe", "United States"]);
    const go = within(f).getByRole("button", { name: "Sign in" }) as HTMLButtonElement;
    fireEvent.change(code, { target: { value: "481516" } });
    expect(go.disabled).toBe(true); // the terms are required
    fireEvent.click(terms);
    fireEvent.change(region, { target: { value: "eu" } });
    expect(go.disabled).toBe(false);
    fireEvent.click(go);
    await waitFor(() => expect(answerAsk).toHaveBeenCalledTimes(1));
    const req = answerAsk.mock.calls[0]![0] as { formValues: { fieldId: string; value: string }[] };
    expect(req.formValues).toEqual([
      { fieldId: "otp_1", value: "481516" },
      { fieldId: "terms", value: "true" },
      { fieldId: "region", value: "eu" },
    ]);
  });

  it("names a form that is not a sign-in for what it is", () => {
    const form = (type: string) => create(AskSchema, { form: { fields: [{ id: "f", type }] } }).form;
    expect(askWords("sign_in", form("password"))).toBe("Sign in");
    expect(askWords("sign_in", form("otp"))).toBe("Sign in");
    expect(askWords("sign_in", form("text"))).toBe("Fill in a form");
    expect(askWords("sign_in")).toBe("Sign in");
    expect(askWords("permission")).toBe("Approve or deny");
  });

  it("a form that is not a sign-in says Send", async () => {
    const contact = { ...SIGN_IN, form: { title: "Where to ship it", fields: [{ id: "contact_name", label: "Name", type: "text", required: true }] } };
    renderAt("/agent/hermes:demo-social", withSocialAsk(contact));
    const d = await dock();
    const f = within(d).getByRole("form", { name: "The form" });
    expect(within(f).getByRole("button", { name: "Send" })).toBeTruthy();
  });

  it("a refusal shows the reason, and the form again to type it anew", async () => {
    const answerAsk = vi.fn().mockRejectedValue(new ConnectError("fill in Password", Code.InvalidArgument));
    renderAt("/agent/hermes:demo-social", { ...withSocialAsk(SIGN_IN), answerAsk }, 0);
    const d = await dock();
    fireEvent.change(field(d, "Password"), { target: { value: TYPED } });
    fireEvent.click(within(d).getByRole("button", { name: "Sign in" }));
    await waitFor(() => expect(within(d).getByText("Not answered: fill in Password.")).toBeTruthy());
    expect(field(d, "Password").disabled).toBe(false);
    expect(field(d, "Password").value).toBe("");
  });
});

describe("A deadline that is only Semper's guess (DECISIONS 273)", () => {
  // A deadline a platform does not state: Semper does not know one ended.
  function guessed(createdAt: Date, deadlineAt: Date): SemperData {
    const demo = changeDemo({ everyAsk: true });
    return {
      ...demo,
      async getSnapshot(req, opts) {
        const s = await demo.getSnapshot(req, opts);
        s.interrupts = s.interrupts.map((i) =>
          i.id === "demo-int-triage-tool"
            ? create(InterruptSchema, { ...i, createdAt: timestampFromDate(createdAt), deadlineAt: timestampFromDate(deadlineAt), deadlineHard: false })
            : i,
        );
        return s;
      },
    };
  }

  it("may expire, and never says it expires", async () => {
    renderAt("/", guessed(today(8, 53), today(9, 23)));
    const card = await inboxCard("Run: rm -rf /var/cache/build/*.");
    expect(within(card).getByText("may expire in 19 min")).toBeTruthy();
    expect(within(card).queryByText(/^expires/)).toBeNull();
  });

  it("past it, says it may have expired, and keeps the answers: the platform may still take one", async () => {
    renderAt("/", guessed(today(8, 0), today(8, 30)));
    const card = await inboxCard("Run: rm -rf /var/cache/build/*.");
    expect(within(card).getByText("It may have expired: Claude may refuse the answer.")).toBeTruthy();
    expect(within(card).getByText("waiting since 08:00")).toBeTruthy();
    expect(within(card).queryByText(/expired 08:30/)).toBeNull();
    expect(row(card, "Approve")).toBeTruthy();
  });
});
