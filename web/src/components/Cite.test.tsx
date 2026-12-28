import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { SendPromptResponseSchema, SendState } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { MAX_CITATIONS, getCitations } from "../lib/citations";
import { today } from "../test/build";
import { RELIABILITY, withGroupChats } from "../test/chats";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const BLOG = "claude:demo-blog";

afterEach(() => {
  vi.useRealTimers();
  document.getSelection()?.removeAllRanges();
});

/** Plain Vite's demo, with two group chats. */
function demo(): SemperData {
  return withGroupChats(demoData(now, { everyAsk: true }), now);
}

function renderAt(path: string, data: SemperData = demo(), sendHoldMs = 0) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />) };
}

/** The text node holding these words in a message (not the sidebar's preview of it). */
async function textNode(words: string): Promise<Text> {
  // The first render of the app is slow on a busy machine.
  const el = await screen.findByText(words, { selector: ".prose p, .run-summary, .bubble" });
  const node = [...el.childNodes].find((n): n is Text => n instanceof Text && n.data.includes(words));
  if (!node) throw new Error(`no text node for ${words}`);
  return node;
}

/** Selects `part` of one text node, or from one node to another, as a person's drag would. */
function select(from: Text, start: number, to: Text = from, end: number = start) {
  const range = document.createRange();
  range.setStart(from, start);
  range.setEnd(to, end);
  act(() => {
    const sel = document.getSelection()!;
    sel.removeAllRanges();
    sel.addRange(range);
    document.dispatchEvent(new Event("selectionchange"));
  });
}

async function selectWords(message: string, words: string) {
  const node = await textNode(message);
  const at = node.data.indexOf(words);
  select(node, at, node, at + words.length);
}

function citeButton() {
  return screen.queryByRole("button", { name: "Cite the selected words" });
}

async function cite(message: string, words: string, comment = "") {
  await selectWords(message, words);
  fireEvent.click(citeButton()!);
  const dialog = screen.getByRole("dialog", { name: "Cite the selected words" });
  if (comment) fireEvent.change(within(dialog).getByRole("textbox", { name: "Comment" }), { target: { value: comment } });
  fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
}

function chips(): HTMLElement[] {
  const tray = screen.queryByRole("list", { name: "Cited in this message" });
  return tray ? within(tray).getAllByRole("listitem") : [];
}

const TWO = "Two incidents this week, both from memory limits on the worker pool.";
const FILED = "I filed both. The second one paged twice before anyone looked.";

describe("Cite: what can be cited", () => {
  it("offers Cite for words inside one agent message", async () => {
    renderAt(`/agent/${RELIABILITY}`);
    await selectWords(TWO, "memory limits");
    expect(citeButton()).toBeTruthy();
    expect(citeButton()!.getAttribute("aria-keyshortcuts")).toContain("Meta+Shift+9");
  });

  it("offers nothing for a selection across two messages", async () => {
    renderAt(`/agent/${RELIABILITY}`);
    const a = await textNode(TWO);
    const b = await textNode(FILED);
    select(a, 4, b, 6);
    expect(citeButton()).toBeNull();
  });

  it("cuts a selection that runs on to the start of the next message, as a triple-click does", async () => {
    renderAt(`/agent/${RELIABILITY}`);
    const a = await textNode(TWO);
    const next = (await textNode(FILED)).parentElement!.closest<HTMLElement>("[data-cite-id]")!;
    select(a, 0);
    act(() => {
      const r = document.getSelection()!.getRangeAt(0);
      r.setEnd(next, 0);
      document.dispatchEvent(new Event("selectionchange"));
    });
    fireEvent.click(citeButton()!);
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Save" }));
    expect(getCitations(RELIABILITY).map((c) => c.text)).toEqual([TWO]);
  });

  it("offers nothing for a selection from your own message into an agent's", async () => {
    renderAt(`/agent/${BLOG}`);
    const mine = await textNode("Write up the OOMKilled triage notes as a post.");
    const theirs = await textNode("Drafting it now.");
    select(mine, 6, theirs, 8);
    expect(citeButton()).toBeNull();
  });

  it("offers nothing for your own message", async () => {
    renderAt(`/agent/${BLOG}`);
    const mine = await textNode("Write up the OOMKilled triage notes as a post.");
    select(mine, 0, mine, 8);
    expect(citeButton()).toBeNull();
  });

  it("goes away once the selection does", async () => {
    renderAt(`/agent/${RELIABILITY}`);
    await selectWords(TWO, "memory limits");
    act(() => {
      document.getSelection()!.removeAllRanges();
      document.dispatchEvent(new Event("selectionchange"));
    });
    expect(citeButton()).toBeNull();
  });
});

describe("Cite: the popover and the chips", () => {
  it("adds a chip without a comment, with the member who wrote it in a group chat", async () => {
    renderAt(`/agent/${RELIABILITY}`);
    await cite(TWO, "both from memory limits");
    expect(screen.queryByRole("dialog")).toBeNull();
    const [chip] = chips();
    expect(chip).toBeTruthy();
    expect(chip!.textContent).toContain("research");
    expect(chip!.textContent).toContain("both from memory limits");
    expect(getCitations(RELIABILITY)[0]).toMatchObject({ text: "both from memory limits", comment: "", author: "research", source: expect.stringMatching(/^m:/) });
    // Save brings you to the box.
    expect(document.activeElement).toBe(screen.getByRole("textbox", { name: /^Message/ }));
  });

  it("adds a chip with its comment, and Enter saves", async () => {
    renderAt(`/agent/${RELIABILITY}`);
    await selectWords(FILED, "paged twice");
    fireEvent.click(citeButton()!);
    const field = within(screen.getByRole("dialog")).getByRole("textbox", { name: "Comment" });
    expect(field.getAttribute("placeholder")).toBe("Add a comment (optional)");
    expect(document.activeElement).toBe(field);
    fireEvent.change(field, { target: { value: "Who was on call?" } });
    fireEvent.keyDown(field, { key: "Enter" });
    const [chip] = chips();
    expect(chip!.textContent).toContain("paged twice");
    expect(chip!.textContent).toContain("Who was on call?");
  });

  it("opens with ⇧⌘9 and closes on Escape without citing", async () => {
    renderAt(`/agent/${RELIABILITY}`);
    await selectWords(TWO, "memory limits");
    fireEvent.keyDown(window, { key: "(", code: "Digit9", metaKey: true, shiftKey: true });
    const field = within(screen.getByRole("dialog")).getByRole("textbox", { name: "Comment" });
    fireEvent.keyDown(field, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(chips()).toHaveLength(0);
  });

  it("closes on Escape when the focus has left the popover", async () => {
    renderAt(`/agent/${RELIABILITY}`);
    await selectWords(TWO, "memory limits");
    fireEvent.click(citeButton()!);
    act(() => (document.activeElement as HTMLElement).blur());
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("removes a chip", async () => {
    renderAt(`/agent/${RELIABILITY}`);
    await cite(TWO, "memory limits");
    fireEvent.click(screen.getByRole("button", { name: "Remove the citation memory limits" }));
    expect(chips()).toHaveLength(0);
    expect(getCitations(RELIABILITY)).toHaveLength(0);
  });

  it(`takes ${MAX_CITATIONS} at most, and says so`, async () => {
    renderAt(`/agent/${RELIABILITY}`);
    for (const w of ["Two", "incidents", "this", "week", "worker"]) await cite(TWO, w);
    expect(chips()).toHaveLength(MAX_CITATIONS);
    await selectWords(FILED, "paged");
    fireEvent.click(citeButton()!);
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByRole("alert").textContent).toBe(`A message takes ${MAX_CITATIONS} citations at most. Remove one from the box to cite this.`);
    expect((within(dialog).getByRole("button", { name: "Save" }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(chips()).toHaveLength(MAX_CITATIONS);
  });

  it("keeps the chips with the agent's draft across a thread switch", async () => {
    const { history } = renderAt(`/agent/${RELIABILITY}`);
    await cite(TWO, "memory limits", "Is it the pool?");
    act(() => history.push(`/agent/${BLOG}`));
    await screen.findByRole("textbox", { name: "Message blog" });
    expect(chips()).toHaveLength(0);
    act(() => history.push(`/agent/${RELIABILITY}`));
    await screen.findByRole("textbox", { name: /^Message reliability/ });
    expect(chips()).toHaveLength(1);
    expect(chips()[0]!.textContent).toContain("Is it the pool?");
  });

  it("shows the words in the thread from the chip", async () => {
    renderAt(`/agent/${RELIABILITY}`);
    await cite(TWO, "memory limits");
    fireEvent.click(within(chips()[0]!).getByRole("button", { name: "Show in the thread: research, memory limits" }));
    // jsdom has no CSS highlights: the whole message is marked instead of its words.
    const marked = document.querySelector("[data-cite-marked]");
    expect(marked?.textContent).toContain(TWO);
  });
});

describe("Cite: sending", () => {
  function accepted() {
    return vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
  }

  it("sends each quote before your words, its comment under it, and shows them as quotes", async () => {
    const sendPrompt = accepted();
    renderAt(`/agent/${RELIABILITY}`, { ...demo(), sendPrompt });
    await cite(TWO, "both from memory limits", "Is it the pool?");
    await cite(FILED, "paged twice");
    const box = screen.getByRole("textbox", { name: /^Message/ });
    fireEvent.change(box, { target: { value: "Raise the limits." } });
    fireEvent.keyDown(box, { key: "Enter" });
    const req = (sendPrompt.mock.calls[0] as unknown as [{ text: string; replyToEntryId: string }])[0];
    // The pinned note goes above, as with any message (DECISIONS 110); then the quotes, then your words.
    const at = req.text.indexOf("research wrote:");
    expect(req.text.slice(0, at)).toMatch(/^Note pinned in Semper on [^\n]+\n\n$/);
    expect(req.text.slice(at)).toBe("research wrote:\n> both from memory limits\n\nIs it the pool?\n\ntriage wrote:\n> paged twice\n\nRaise the limits.");
    // Text only: no reply to a message (DECISIONS 155).
    expect(req.replyToEntryId).toBe("");
    expect(chips()).toHaveLength(0);
    const quotes = document.querySelectorAll(".msg-user .bubble-quote");
    expect([...quotes].map((q) => q.textContent)).toEqual(["both from memory limits", "paged twice"]);
  });

  it("sends citations alone", async () => {
    const sendPrompt = accepted();
    renderAt(`/agent/${BLOG}`, { ...demo(), sendPrompt });
    await cite("Opened the pull request.", "pull request", "Link it here");
    const send = screen.getByRole("button", { name: "Send" }) as HTMLButtonElement;
    expect(send.disabled).toBe(false);
    fireEvent.click(send);
    // blog has a pinned note: it goes above the quotes, as above any message (DECISIONS 110).
    expect((sendPrompt.mock.calls[0] as unknown as [{ text: string }])[0].text).toMatch(/^Note pinned in Semper on [^\n]+\n\n> pull request\n\nLink it here$/);
  });

  it("Undo puts back your words and the chips", async () => {
    const sendPrompt = accepted();
    renderAt(`/agent/${RELIABILITY}`, { ...demo(), sendPrompt }, 5_000);
    await cite(TWO, "memory limits");
    const box = screen.getByRole("textbox", { name: /^Message/ }) as HTMLTextAreaElement;
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.change(box, { target: { value: "Raise them" } });
    fireEvent.keyDown(box, { key: "Enter" });
    expect(chips()).toHaveLength(0);
    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    expect(box.value).toBe("Raise them");
    expect(chips()).toHaveLength(1);
    act(() => vi.advanceTimersByTime(10_000));
    expect(sendPrompt).not.toHaveBeenCalled();
  });
});

describe("Cite: the answers to a message sent to several agents", () => {
  it("cites an answer into that agent's draft, and says it waits", async () => {
    renderAt("/sent/demo-quick-1");
    await selectWords("Two pages, both for the worker pool running out of memory.", "running out of memory");
    fireEvent.click(citeButton()!);
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Save" }));
    expect(getCitations("claude:demo-triage").map((c) => c.text)).toEqual(["running out of memory"]);
    expect(getCitations("hermes:demo-research")).toHaveLength(0);
    expect(await screen.findByText("1 citation waits in your next message to triage.")).toBeTruthy();
  });
});
