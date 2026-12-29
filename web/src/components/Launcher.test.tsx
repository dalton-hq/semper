import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { BotSchema, ListBatchesResponseSchema, ListRunsResponseSchema, SendPromptResponseSchema, SendState } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { today } from "../test/build";
import { resetFiles } from "../lib/attachments";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  vi.useRealTimers();
  window.localStorage.clear();
  resetFiles();
});

function renderAt(path: string, data: SemperData = demoData(now), sendHoldMs?: number) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />) };
}

/** The demo, plus a group and an agent gone from Grok Bot. */
function withGroupAndGone(): SemperData {
  const demo = demoData(now);
  return {
    ...demo,
    async getSnapshot(req, opts) {
      const snap = await demo.getSnapshot(req, opts);
      snap.bots.push(
        create(BotSchema, { botKey: "hermes:demo-ops", provider: "hermes", name: "ops-team", isGroup: true, receiptCompliance: -1 }),
        create(BotSchema, { botKey: "hermes:demo-oldie", provider: "hermes", name: "oldie", gone: true, receiptCompliance: -1 }),
      );
      return snap;
    },
  };
}

async function box(): Promise<HTMLTextAreaElement> {
  return (await screen.findByRole("textbox", { name: /^Message/ })) as HTMLTextAreaElement;
}

function chip(): HTMLButtonElement {
  return screen.getByRole("button", { name: /Pick another agent|Pick an agent/ }) as HTMLButtonElement;
}

function optionNames(): string[] {
  return within(screen.getByRole("listbox", { name: "Agents" }))
    .getAllByRole("option")
    .map((o) => o.querySelector(".picker-name")?.textContent ?? "");
}

describe("Launcher", () => {
  it("opens at /new with a large box, focused, on the agent you last talked to", async () => {
    renderAt("/new");
    const el = await box();
    expect(document.activeElement).toBe(el);
    // The demo's newest run you started is blog's.
    expect(chip().getAttribute("aria-label")).toBe("To blog. Pick another agent");
    expect(el.placeholder).toBe("Message blog, or type @ to pick an agent");
    const mode = document.getElementById(el.getAttribute("aria-describedby")!);
    expect(mode?.textContent).toMatch(/^Sends to blog/);
    expect(mode?.classList.contains("hint-shortcuts")).toBe(false);
    expect(screen.getByText(/^Shift\+Enter for a new line/).classList.contains("hint-shortcuts")).toBe(true);
    expect(screen.getByRole("group", { name: "Recent agents" })).toBeTruthy();
  });

  it("continues a list on Shift+Enter (DECISIONS 191)", async () => {
    renderAt("/new");
    const el = await box();
    fireEvent.change(el, { target: { value: "- this week or the next" } });
    el.setSelectionRange(el.value.length, el.value.length);
    fireEvent.keyDown(el, { key: "Enter", shiftKey: true });
    expect(el.value).toBe("- this week or the next\n- ");
  });

  it("prefers the agent you wrote to last in this browser", async () => {
    window.localStorage.setItem("semper.lastAgent", "hermes:demo-research");
    renderAt("/new");
    await box();
    expect(chip().getAttribute("aria-label")).toBe("To research. Pick another agent");
  });

  it("picks an agent from the chip with fuzzy search, arrows and Enter", async () => {
    renderAt("/new");
    await box();
    fireEvent.click(chip());
    const search = screen.getByRole("combobox", { name: "Find an agent" });
    expect(document.activeElement).toBe(search);
    fireEvent.change(search, { target: { value: "mnn" } });
    expect(optionNames()).toEqual(["muninn"]);
    fireEvent.change(search, { target: { value: "" } });
    const first = optionNames()[0];
    fireEvent.keyDown(search, { key: "ArrowDown" });
    fireEvent.keyDown(search, { key: "Enter" });
    expect(screen.queryByRole("listbox")).toBeNull();
    const picked = chip().getAttribute("aria-label");
    expect(picked).not.toBe(`To ${first}. Pick another agent`);
    expect(document.activeElement).toBe(await box());
  });

  it("opens the picker on @, picks with Enter and takes the @word out", async () => {
    renderAt("/new");
    const el = await box();
    fireEvent.change(el, { target: { value: "Check the alerts @trg", selectionStart: 21, selectionEnd: 21 } });
    expect(optionNames()).toEqual(["triage"]);
    expect(el.getAttribute("aria-activedescendant")).toBeTruthy();
    fireEvent.keyDown(el, { key: "Enter" });
    expect(screen.queryByRole("listbox")).toBeNull();
    expect(chipNames()).toEqual(["blog", "triage"]);
    expect(el.value).toBe("Check the alerts ");
  });

  it("adds an agent next to the suggested one, never in its place", async () => {
    renderAt("/new");
    await box();
    expect(chipNames()).toEqual(["blog"]);
    fireEvent.click(screen.getByRole("button", { name: "Add an agent" }));
    fireEvent.change(screen.getByRole("combobox", { name: "Find an agent" }), { target: { value: "trg" } });
    fireEvent.keyDown(screen.getByRole("combobox", { name: "Find an agent" }), { key: "Enter" });
    expect(chipNames()).toEqual(["blog", "triage"]);
    // The suggested agent is on the list, so the picker says so.
    fireEvent.click(screen.getByRole("button", { name: "Add an agent" }));
    const blog = within(screen.getByRole("listbox")).getByText("blog").closest("[role=option]") as HTMLElement;
    expect(blog.getAttribute("aria-disabled")).toBe("true");
    expect(within(blog).getByText("Added")).toBeTruthy();
  });

  it("adds a recent agent on click, and takes it off on a second click", async () => {
    renderAt("/new");
    await box();
    const recents = screen.getByRole("group", { name: "Recent agents" });
    const other = within(recents)
      .getAllByRole("button")
      .find((b) => b.getAttribute("aria-pressed") === "false")!;
    const name = other.textContent ?? "";
    fireEvent.click(other);
    expect(chipNames()).toEqual(["blog", name]);
    expect(other.getAttribute("aria-pressed")).toBe("true");
    fireEvent.click(other);
    expect(chipNames()).toEqual(["blog"]);
  });

  it("closes the @ picker on Escape and keeps the text", async () => {
    renderAt("/new");
    const el = await box();
    fireEvent.change(el, { target: { value: "@mu", selectionStart: 3, selectionEnd: 3 } });
    expect(screen.getByRole("listbox")).toBeTruthy();
    fireEvent.keyDown(el, { key: "Escape" });
    expect(screen.queryByRole("listbox")).toBeNull();
    expect(el.value).toBe("@mu");
  });

  it("offers a group chat like an agent (DECISIONS 124), refuses gone agents, and says why", async () => {
    renderAt("/new", withGroupAndGone());
    await box();
    fireEvent.click(chip());
    const list = screen.getByRole("listbox");
    const group = within(list).getByText("ops-team").closest("[role=option]")!;
    const gone = within(list).getByText("oldie").closest("[role=option]")!;
    expect(group.getAttribute("aria-disabled")).toBeNull();
    expect(within(gone as HTMLElement).getByText("Removed from Hermes, so it cannot get messages.")).toBeTruthy();
    // The gone agent comes last, a click does nothing, and the arrows never land on it.
    expect(optionNames().at(-1)).toBe("oldie");
    fireEvent.click(gone);
    expect(screen.getByRole("listbox")).toBeTruthy();
    const search = screen.getByRole("combobox", { name: "Find an agent" });
    fireEvent.keyDown(search, { key: "ArrowDown", repeat: false });
    for (let i = 0; i < 12; i++) fireEvent.keyDown(search, { key: "ArrowDown" });
    expect(list.querySelector('[aria-selected="true"]')?.getAttribute("aria-disabled")).toBeNull();
    fireEvent.keyDown(search, { key: "Enter" });
    expect(chip().getAttribute("aria-label")).not.toMatch(/oldie/);
    // The group chat can be picked.
    fireEvent.click(chip());
    fireEvent.click(within(screen.getByRole("listbox")).getByText("ops-team").closest("[role=option]")!);
    expect(chip().getAttribute("aria-label")).toMatch(/ops-team/);
  });

  it("sends through SendPrompt and opens the agent's thread, where the message shows as it goes out", async () => {
    const demo = demoData(now);
    const sendPrompt = vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n1", state: SendState.ACCEPTED }));
    const { history } = renderAt("/new", { ...demo, sendPrompt }, 0);
    const el = await box();
    fireEvent.change(el, { target: { value: "Draft the next post" } });
    fireEvent.keyDown(el, { key: "Enter" });
    await waitFor(() => expect(history.location.pathname).toBe("/agent/claude%3Ademo-blog"));
    expect(await screen.findByRole("heading", { level: 1, name: "blog" })).toBeTruthy();
    expect(screen.getByText("Draft the next post", { selector: ".bubble" })).toBeTruthy();
    const req = (sendPrompt.mock.calls[0] as unknown as [{ botKey: string; text: string; clientRequestId: string }])[0];
    expect(req.botKey).toBe("claude:demo-blog");
    expect(req.text).toBe("Draft the next post");
    expect(req.clientRequestId).toMatch(/^[0-9a-f-]{36}$/);
    // It becomes the agent you talked to last.
    expect(window.localStorage.getItem("semper.lastAgent")).toBe("claude:demo-blog");
  });

  it("holds the message in the thread with Undo, like the composer", async () => {
    const demo = demoData(now);
    const sendPrompt = vi.fn();
    renderAt("/new", { ...demo, sendPrompt });
    const el = await box();
    fireEvent.change(el, { target: { value: "Draft the next post" } });
    fireEvent.keyDown(el, { key: "Enter" });
    const bubble = (await screen.findByText("Draft the next post", { selector: ".bubble" })).closest(".msg-user") as HTMLElement;
    expect(within(bubble).getByText("Sending in 5 s")).toBeTruthy();
    fireEvent.click(within(bubble).getByRole("button", { name: "Undo" }));
    expect((screen.getByRole("textbox", { name: "Message blog" }) as HTMLTextAreaElement).value).toBe("Draft the next post");
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("keeps send off without text", async () => {
    renderAt("/new");
    await box();
    expect((screen.getByRole("button", { name: "Send" }) as HTMLButtonElement).disabled).toBe(true);
  });
});

describe("New chat entry points", () => {
  it("has a compact launcher above the Inbox", async () => {
    renderAt("/");
    expect(await box()).toBeTruthy();
    expect(screen.getByRole("list", { name: "Needs you, soonest first" })).toBeTruthy();
    expect(screen.queryByRole("group", { name: "Recent agents" })).toBeNull();
  });

  it("opens from the sidebar and with Shift+Cmd+O", async () => {
    const { history } = renderAt("/agent/claude:demo-blog");
    await screen.findByRole("heading", { level: 1, name: "blog" });
    expect(screen.getByRole("link", { name: /New chat/ }).getAttribute("href")).toBe("/new");
    fireEvent.keyDown(window, { key: "O", metaKey: true, shiftKey: true });
    await waitFor(() => expect(history.location.pathname).toBe("/new"));
    expect(screen.getByRole("heading", { level: 1, name: "New chat" })).toBeTruthy();
  });
});

/** Types "@name" at the end of the message and picks the best match with Enter. */
function atPick(el: HTMLTextAreaElement, name: string) {
  const v = `${el.value}@${name}`;
  fireEvent.change(el, { target: { value: v, selectionStart: v.length, selectionEnd: v.length } });
  fireEvent.keyDown(el, { key: "Enter" });
}

function cardNames(): string[] {
  return within(screen.getByRole("list", { name: "Agents it went to" }))
    .getAllByRole("listitem")
    .map((li) => li.querySelector(".sent-agent-name")?.textContent ?? "");
}

function card(name: string): HTMLElement {
  return screen.getByRole("article", { name });
}

function chipNames(): string[] {
  return within(screen.getByRole("group", { name: "To" }))
    .getAllByRole("button", { name: /^To / })
    .map((b) => b.textContent ?? "");
}

/** The demo, plus six more agents, so ten can be picked. */
function withMore(): SemperData {
  const demo = demoData(now);
  return {
    ...demo,
    async getSnapshot(req, opts) {
      const snap = await demo.getSnapshot(req, opts);
      for (let i = 1; i <= 6; i++) {
        snap.bots.push(create(BotSchema, { botKey: `hermes:demo-extra${i}`, provider: "hermes", name: `extra${i}`, receiptCompliance: -1 }));
      }
      return snap;
    },
  };
}

describe("Sending to several agents", () => {
  it("adds agents with @, lists them in a review line, and says how many on the send button", async () => {
    renderAt("/new");
    const el = await box();
    // Every pick adds; the suggested agent stays until you take it off.
    atPick(el, "trg");
    expect(chipNames()).toEqual(["blog", "triage"]);
    atPick(el, "mnn");
    atPick(el, "rsch");
    expect(chipNames()).toEqual(["blog", "triage", "muninn", "research"]);
    expect(el.value).toBe("");
    const review = document.querySelector(".launcher-review") as HTMLElement;
    expect(review.textContent).toBe("To blog, triage, muninn and research.");
    // Each with its maker's logo (DECISIONS 404).
    expect(review.querySelectorAll(".review-agent .agent-mark")).toHaveLength(4);
    expect(screen.getByRole("button", { name: "Send to 4 agents" })).toBeTruthy();
    // An agent already on the list cannot be added twice.
    const v = "@mun";
    fireEvent.change(el, { target: { value: v, selectionStart: v.length, selectionEnd: v.length } });
    const muninn = within(screen.getByRole("listbox")).getByText("muninn").closest("[role=option]") as HTMLElement;
    expect(muninn.getAttribute("aria-disabled")).toBe("true");
    expect(within(muninn).getByText("Added")).toBeTruthy();
  });

  it("takes the last agent off with Backspace in an empty box, or with its remove button", async () => {
    renderAt("/new");
    const el = await box();
    atPick(el, "trg");
    atPick(el, "mnn");
    atPick(el, "rsch");
    fireEvent.keyDown(el, { key: "Backspace" });
    expect(chipNames()).toEqual(["blog", "triage", "muninn"]);
    fireEvent.click(screen.getByRole("button", { name: "Remove triage" }));
    fireEvent.click(screen.getByRole("button", { name: "Remove blog" }));
    expect(chipNames()).toEqual(["muninn"]);
    expect(screen.getByRole("button", { name: "Send" })).toBeTruthy();
  });

  it("stops at ten agents and says so", async () => {
    renderAt("/new", withMore());
    await box();
    // The suggested agent is the first of the ten.
    for (let i = 0; i < 9; i++) {
      fireEvent.click(screen.getByRole("button", { name: "Add an agent" }));
      const next = within(screen.getByRole("listbox"))
        .getAllByRole("option")
        .find((o) => o.getAttribute("aria-disabled") === null)!;
      fireEvent.click(next);
    }
    expect(chipNames()).toHaveLength(10);
    expect((screen.getByRole("button", { name: "Add an agent" }) as HTMLButtonElement).disabled).toBe(true);
    expect(document.querySelector(".launcher-review")?.textContent).toMatch(/One message can go to 10 agents at most\.$/);
    const el = await box();
    fireEvent.change(el, { target: { value: "@", selectionStart: 1, selectionEnd: 1 } });
    expect(within(screen.getByRole("listbox")).getByText(/One message can go to 10 agents at most\. Take one off to add another\./)).toBeTruthy();
  });

  it("opens a view of the message and each agent, held under one Undo that brings it all back", async () => {
    const sendPrompt = vi.fn();
    const { history } = renderAt("/new", { ...demoData(now), sendPrompt });
    const el = await box();
    atPick(el, "trg");
    atPick(el, "mnn");
    atPick(el, "rsch");
    fireEvent.click(screen.getByRole("button", { name: "Remove blog" }));
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.change(el, { target: { value: "Check in" } });
    fireEvent.keyDown(el, { key: "Enter" });
    await act(async () => {});
    expect(history.location.pathname).toMatch(/^\/sent\//);
    expect(screen.getByRole("heading", { level: 1, name: "Your message to triage, muninn and 1 more" })).toBeTruthy();
    expect(screen.getByText("Check in", { selector: ".bubble" })).toBeTruthy();
    expect(cardNames()).toEqual(["triage", "muninn", "research"]);
    // Each answer has the logo of the bot that writes it (DECISIONS 404).
    for (const [name, maker] of [["triage", "claude"], ["muninn", "hermesagent"], ["research", "hermesagent"]] as const) {
      expect(card(name).querySelector(".agent-mark .logo")?.getAttribute("data-platform"), name).toBe(maker);
    }
    expect(screen.getAllByText("Waiting")).toHaveLength(3);
    expect(screen.getByText("Sending in 5 s")).toBeTruthy();
    expect(screen.getAllByRole("button", { name: "Undo" })).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    await act(async () => {});
    act(() => vi.advanceTimersByTime(10_000));
    expect(sendPrompt).not.toHaveBeenCalled();
    vi.useRealTimers();
    await waitFor(() => expect(history.location.pathname).toBe("/new"));
    expect((await box()).value).toBe("Check in");
    expect(chipNames()).toEqual(["triage", "muninn", "research"]);
  });

  it("sends one SendPrompt per agent after 5 s, each with its own request id", async () => {
    const sendPrompt = vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
    const { history } = renderAt("/new", { ...demoData(now), sendPrompt });
    const el = await box();
    atPick(el, "trg");
    atPick(el, "mnn");
    atPick(el, "rsch");
    fireEvent.click(screen.getByRole("button", { name: "Remove blog" }));
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.change(el, { target: { value: "Check in" } });
    fireEvent.keyDown(el, { key: "Enter" });
    act(() => vi.advanceTimersByTime(4_999));
    expect(sendPrompt).not.toHaveBeenCalled();
    expect(window.localStorage.getItem("semper.batches")).toBeNull();
    act(() => vi.advanceTimersByTime(1));
    expect(sendPrompt).toHaveBeenCalledTimes(3);
    expect(window.localStorage.getItem("semper.batches")).toContain("Check in");
    const reqs = sendPrompt.mock.calls.map((c) => c[0] as { botKey: string; text: string; clientRequestId: string; batchId: string });
    expect(reqs.map((r) => r.botKey)).toEqual(["claude:demo-triage", "hermes:demo-muninn", "hermes:demo-research"]);
    expect(reqs.every((r) => r.text === "Check in")).toBe(true);
    expect(new Set(reqs.map((r) => r.clientRequestId)).size).toBe(3);
    // Each send carries the page's batch id, so Semper keeps them together.
    expect(new Set(reqs.map((r) => r.batchId))).toEqual(new Set([history.location.pathname.split("/").pop()]));
    vi.useRealTimers();
    await waitFor(() => expect(screen.getAllByText("Sent. Waiting for its answer.")).toHaveLength(3));
    const muninn = card("muninn");
    expect(within(muninn).getByRole("link", { name: "Open muninn's thread" }).getAttribute("href")).toBe("/agent/hermes%3Ademo-muninn");
  });

  it("shows each agent's answer in its card as it comes in", async () => {
    renderAt("/new", demoData(now), 0);
    const el = await box();
    atPick(el, "trg");
    atPick(el, "mnn");
    fireEvent.click(screen.getByRole("button", { name: "Remove blog" }));
    fireEvent.change(el, { target: { value: "Check in" } });
    fireEvent.keyDown(el, { key: "Enter" });
    const triage = await waitFor(() => card("triage"));
    expect(await within(triage).findByText("Checked the alerts again. Nothing new since the last run.", {}, { timeout: 4000 })).toBeTruthy();
    expect(within(triage).getByText("reported back")).toBeTruthy();
    const muninn = card("muninn");
    expect(await within(muninn).findByText(/I merged the two issues into one/, {}, { timeout: 4000 })).toBeTruthy();
  });

  it("shows a refused send in its card, with its own Retry", async () => {
    const sendPrompt = vi.fn((req: { botKey?: string }) =>
      Promise.resolve(
        req.botKey === "hermes:demo-muninn" && sendPrompt.mock.calls.filter((c) => c[0].botKey === req.botKey).length === 1
          ? create(SendPromptResponseSchema, { state: SendState.REJECTED, error: "Sends are off for this agent" })
          : create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }),
      ),
    );
    renderAt("/new", { ...demoData(now), sendPrompt }, 0);
    const el = await box();
    atPick(el, "trg");
    atPick(el, "mnn");
    fireEvent.click(screen.getByRole("button", { name: "Remove blog" }));
    fireEvent.change(el, { target: { value: "Check in" } });
    fireEvent.keyDown(el, { key: "Enter" });
    const muninn = await waitFor(() => card("muninn"));
    expect(await within(muninn).findByText("Not sent: Sends are off for this agent.")).toBeTruthy();
    expect(screen.getAllByRole("button", { name: "Retry" })).toHaveLength(1);
    fireEvent.click(within(muninn).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(within(card("muninn")).getByText("Sent. Waiting for its answer.")).toBeTruthy());
    const muninnIds = sendPrompt.mock.calls.map((c) => c[0] as { botKey: string; clientRequestId: string }).filter((r) => r.botKey === "hermes:demo-muninn");
    expect(muninnIds).toHaveLength(2);
    expect(muninnIds[0]!.clientRequestId).not.toBe(muninnIds[1]!.clientRequestId);
  });

  it("never offers an old group's controls for a new message after a reload", async () => {
    vi.useFakeTimers({ now, toFake: ["Date"] });
    const old = { id: "b-old", text: "Yesterday", at: now.getTime() - 60_000, botKeys: ["claude:demo-blog", "claude:demo-triage"], keys: ["send-1", "send-2"] };
    window.localStorage.setItem("semper.batches", JSON.stringify([old]));
    const { history } = renderAt("/new", demoData(now), 60_000);
    const el = await box();
    atPick(el, "trg");
    fireEvent.change(el, { target: { value: "Today" } });
    fireEvent.keyDown(el, { key: "Enter" });
    expect(await screen.findByRole("button", { name: "Send now" })).toBeTruthy();
    const current = history.location.pathname;
    await act(async () => history.push("/sent/b-old"));
    expect(await screen.findByText("Yesterday", { selector: ".bubble" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Send now" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Undo" })).toBeNull();
    expect(screen.queryAllByText("Waiting")).toHaveLength(0);
    await act(async () => history.push(current));
    fireEvent.click(await screen.findByRole("button", { name: "Undo" }));
    expect((await box()).value).toBe("Today");
    expect(window.localStorage.getItem("semper.batches")).not.toContain("Today");
    expect(window.localStorage.getItem("semper.batches")).toContain("Yesterday");
  });

  it("shows the recorded delivery outcomes after a reload, one per agent even after a retry", async () => {
    const sends = [
      { botKey: "hermes:demo-muninn", clientRequestId: "r1", state: SendState.REJECTED, error: "Busy" },
      { botKey: "claude:demo-triage", clientRequestId: "r2", state: SendState.REJECTED, error: "Offline" },
      { botKey: "hermes:demo-muninn", clientRequestId: "r3", state: SendState.UNKNOWN },
    ];
    const listBatches = async () => create(ListBatchesResponseSchema, { batches: [{ id: "b-past", text: "Check in", sends }] });
    renderAt("/sent/b-past", { ...demoData(now), listBatches });
    await screen.findByText("Check in", { selector: ".bubble" });
    expect(cardNames()).toEqual(["muninn", "triage"]);
    expect(within(card("muninn")).getByText(/before sending again/)).toBeTruthy();
    expect(within(card("triage")).getByText("Not sent: Offline.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("keeps the view after a reload, from what this browser remembers", async () => {
    // Saved messages older than a week are dropped, counted from the clock: pin it to the day the tests pretend it is.
    vi.useFakeTimers({ now, toFake: ["Date"] });
    const at = now.getTime() - 60_000;
    window.localStorage.setItem(
      "semper.batches",
      JSON.stringify([{ id: "b1", text: "Check in", at, botKeys: ["claude:demo-triage", "hermes:demo-research"], keys: ["x1", "x2"] }]),
    );
    renderAt("/sent/b1");
    // Named as its quick group is in the sidebar (DECISIONS 146).
    expect(await screen.findByRole("heading", { level: 1, name: "Your message to triage and research" })).toBeTruthy();
    expect(screen.getByText(/^Quick group, sent /)).toBeTruthy();
    expect(cardNames()).toEqual(["triage", "research"]);
  });

  it("lists the messages you sent to several agents on New chat, your quick groups, to go back to their answers", async () => {
    // Saved messages older than a week are dropped, counted from the clock: pin it to the day the tests pretend it is.
    vi.useFakeTimers({ now, toFake: ["Date"] });
    const at = now.getTime() - 60_000;
    window.localStorage.setItem(
      "semper.batches",
      JSON.stringify([{ id: "b1", text: "Check in", at, botKeys: ["claude:demo-triage", "hermes:demo-research"], keys: ["x1", "x2"] }]),
    );
    renderAt("/new");
    await box();
    const earlier = screen.getByRole("list", { name: "Quick groups" });
    const link = within(earlier).getByRole("link", { name: /Check in/ });
    expect(link.getAttribute("href")).toBe("/sent/b1");
    expect(link.textContent).toMatch(/triage and research/);
  });

  it("follows each answer by the run its send landed in, from Semper's record after a reload (DECISIONS 034)", async () => {
    const demo = demoData(now, { replyDelayMs: 0, acceptDelayMs: 0 });
    // The thread's run list is empty: only the run id leads to the answer.
    const data: SemperData = { ...demo, listRuns: async () => create(ListRunsResponseSchema, { runs: [] }) };
    for (const [i, botKey] of ["claude:demo-triage", "hermes:demo-muninn"].entries()) {
      await demo.sendPrompt({ botKey, text: "Check in", clientRequestId: `r${i}`, batchId: "b-other-device" });
    }
    await waitFor(async () => {
      const b = await demo.listBatches({ batchId: "b-other-device" });
      expect(b.batches[0]?.sends.every((s) => s.runId !== "")).toBe(true);
    });
    renderAt("/sent/b-other-device", data);
    expect(await screen.findByRole("heading", { level: 1, name: "Your message to triage and muninn" })).toBeTruthy();
    expect(cardNames()).toEqual(["triage", "muninn"]);
    expect(await within(card("triage")).findByText("Checked the alerts again. Nothing new since the last run.", {}, { timeout: 4000 })).toBeTruthy();
    expect(await within(card("muninn")).findByText(/I merged the two issues into one/, {}, { timeout: 4000 })).toBeTruthy();
  });

  it("says so when it does not have the message any more", async () => {
    renderAt("/sent/nope");
    expect(await screen.findByText("Semper no longer has this message. It keeps a week of them in this browser.")).toBeTruthy();
    expect(screen.getByRole("link", { name: "New chat" }).getAttribute("href")).toBe("/new");
  });
});


describe("Launcher files (DECISIONS 133)", () => {
  it("keeps the send destination visible when a file is refused but the words can go", async () => {
    renderAt("/new");
    const el = await box();
    fireEvent.change(el, { target: { value: "Check this" } });
    const page = new File(["page"], "page.html", { type: "text/html" });
    fireEvent.paste(el, { clipboardData: { files: [page], getData: () => "" } });
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("cannot send page.html");
    const mode = screen.getByText(/^Sends to blog/);
    expect(el.getAttribute("aria-describedby")).toBe(`${mode.id} ${alert.id}`);
  });

  it("sends a pasted screenshot to each agent picked, by id, under one Undo", async () => {
    const data = demoData(now);
    const sendPrompt = vi.spyOn(data, "sendPrompt");
    renderAt("/new", data, 0);
    const el = await box();
    atPick(el, "trg");
    fireEvent.paste(el, {
      clipboardData: { files: [new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47, 1, 2])], "image.png", { type: "image/png" })], types: ["Files"], getData: () => "" },
    });
    expect(await within(screen.getByRole("list", { name: "Files to send" })).findByRole("img")).toBeTruthy();
    fireEvent.change(el, { target: { value: "Same screen for both of you" } });
    const send = screen.getByRole("button", { name: /Send to 2 agents/ }) as HTMLButtonElement;
    await waitFor(() => expect(send.disabled).toBe(false));
    fireEvent.click(send);
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledTimes(2));
    const reqs = sendPrompt.mock.calls.map((c) => c[0] as { attachments: { id: string }[] });
    expect(reqs.every((r) => r.attachments.length === 1)).toBe(true);
    expect(reqs[0]!.attachments[0]!.id).toBe(reqs[1]!.attachments[0]!.id);
  });

  it("keeps files to a message: Ask Semper takes text only", async () => {
    renderAt("/new", demoData(now), 0);
    const el = await box();
    fireEvent.paste(el, { clipboardData: { files: [new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], "a.png", { type: "image/png" })], types: ["Files"], getData: () => "" } });
    fireEvent.change(el, { target: { value: "/ask what needs me?" } });
    expect(await screen.findByText("Files go only with a message to agents. Ask Semper and notes take text only.")).toBeTruthy();
  });
});
