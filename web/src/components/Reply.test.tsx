import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { SendPromptResponseSchema, SendState } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { clearAllCitations, getCitations } from "../lib/citations";
import { clearReplies, getReplyTo } from "../lib/replies";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const BLOG = "claude:demo-blog";
const BUILDER = "claude:demo-builder";
// Its app has an address of its own to open.
const STANDUP = "claude-duet:standup";

afterEach(() => {
  clearReplies();
  clearAllCitations();
  vi.useRealTimers();
});

function demo(): SemperData {
  return demoData(now, { everyAsk: true });
}

/** The demo where Claude links a reply to the message it answers, as a provider may say it does. */
function linking(): SemperData {
  const data = demo();
  return {
    ...data,
    async getSnapshot(req, opts) {
      const s = await data.getSnapshot(req, opts);
      s.providers = s.providers.map((p) => (p.provider === "claude" ? { ...p, replies: true } : p));
      return s;
    },
  };
}

function renderAt(path: string, data: SemperData = demo(), sendHoldMs = 0) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />);
}

function accepted() {
  return vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
}

/** The message showing these words in the thread. */
async function message(words: string): Promise<HTMLElement> {
  const el = await screen.findByText(words, { selector: ".prose p, .reported-text" });
  return el.closest(".msg") as HTMLElement;
}

/** A message you sent, by its words. */
async function mine(words: string): Promise<HTMLElement> {
  const el = await screen.findByText(words, { selector: ".bubble, .bubble *" });
  return el.closest(".msg") as HTMLElement;
}

/** A message's action group: Reply and More. */
function actions(msg: HTMLElement): HTMLElement {
  return within(msg).getByRole("group", { name: "Message actions" });
}

function more(msg: HTMLElement): HTMLElement {
  return within(actions(msg)).getByRole("button", { name: "More" });
}

function menuItems(): string[] {
  return within(screen.getByRole("menu")).getAllByRole("menuitem").map((i) => i.textContent ?? "");
}

function box(): HTMLTextAreaElement {
  return screen.getByRole("textbox", { name: /^Message/ }) as HTMLTextAreaElement;
}

function replyTray(): HTMLElement | null {
  return document.querySelector(".reply-tray");
}

type Sent = { text: string; replyToEntryId: string };

/** The line over a message you sent that answers one. */
async function sentLine(): Promise<HTMLElement> {
  return waitFor(() => {
    const el = document.querySelector<HTMLElement>(".msg-user .msg-reply-to");
    if (!el) throw new Error("no reply line");
    return el;
  });
}

describe("Reply to a message (DECISIONS 193)", () => {
  it("aims the composer at an agent's message, and the send answers it", async () => {
    const sendPrompt = accepted();
    renderAt(`/agent/${BLOG}`, { ...linking(), sendPrompt });
    const msg = await message("Opened the pull request.");
    fireEvent.click(within(msg).getByRole("button", { name: "Reply" }));
    const tray = replyTray();
    expect(tray?.textContent).toContain("Replying to blog");
    expect(tray?.textContent).toContain("Opened the pull request.");
    expect(document.activeElement).toBe(box());

    fireEvent.change(box(), { target: { value: "Ship it" } });
    fireEvent.keyDown(box(), { key: "Enter" });
    const req = (sendPrompt.mock.calls[0] as unknown as [Sent])[0];
    // The provider links the reply, so the words go as typed (under the demo's pinned note).
    expect(req.text.endsWith("\n\nShip it")).toBe(true);
    expect(req.text).not.toContain("wrote:");
    expect(req.replyToEntryId).toBe(msg.id.replace(/^msg-/, ""));
    expect(req.replyToEntryId).not.toBe("");
    expect(replyTray()).toBeNull();
    expect(getReplyTo(BLOG)).toBeUndefined();
    // Your message says what it answers.
    expect((await sentLine()).textContent).toBe("In reply to blog: Opened the pull request.");
  });

  it("quotes the message where the provider cannot link a reply", async () => {
    const sendPrompt = accepted();
    renderAt(`/agent/${BUILDER}`, { ...demo(), sendPrompt });
    const msg = await message("Nightly build passed: 214 tests, no failures.");
    fireEvent.click(within(msg).getByRole("button", { name: "Reply" }));
    const name = replyTray()?.querySelector(".cite-chip-who")?.textContent?.replace(/^Replying to /, "");
    expect(name).toBeTruthy();
    fireEvent.change(box(), { target: { value: "Why so few?" } });
    fireEvent.keyDown(box(), { key: "Enter" });
    const req = (sendPrompt.mock.calls[0] as unknown as [Sent])[0];
    expect(req.text.endsWith(`${name} wrote:\n> Nightly build passed: 214 tests, no failures.\n\nWhy so few?`)).toBe(true);
    expect(req.replyToEntryId).toBe("");
  });

  it("does not send the quote alone: send stays off until there are words", async () => {
    renderAt(`/agent/${BLOG}`);
    const msg = await message("Opened the pull request.");
    fireEvent.click(within(msg).getByRole("button", { name: "Reply" }));
    expect((screen.getByRole("button", { name: "Send" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("stops replying on the cross, or on Escape", async () => {
    renderAt(`/agent/${BLOG}`);
    const msg = await message("Opened the pull request.");
    fireEvent.click(within(msg).getByRole("button", { name: "Reply" }));
    fireEvent.click(screen.getByRole("button", { name: "Stop replying" }));
    expect(replyTray()).toBeNull();

    fireEvent.click(within(msg).getByRole("button", { name: "Reply" }));
    expect(replyTray()).not.toBeNull();
    fireEvent.keyDown(box(), { key: "Escape" });
    expect(replyTray()).toBeNull();
  });

  it("puts the reply back on Undo", async () => {
    renderAt(`/agent/${BLOG}`, linking(), 5_000);
    const msg = await message("Opened the pull request.");
    fireEvent.click(within(msg).getByRole("button", { name: "Reply" }));
    fireEvent.change(box(), { target: { value: "Ship it" } });
    fireEvent.keyDown(box(), { key: "Enter" });
    expect(replyTray()).toBeNull();
    // The held bubble says what it answers.
    const line = await sentLine();
    expect(line.textContent).toBe("In reply to blog: Opened the pull request.");
    const held = line.closest(".msg") as HTMLElement;
    act(() => {
      fireEvent.click(within(held).getByRole("button", { name: "Undo" }));
    });
    expect(box().value).toBe("Ship it");
    expect(replyTray()?.textContent).toContain("Replying to blog");
  });

  it("offers no Reply where the agent cannot get messages", async () => {
    const data = demo();
    const snap = await data.getSnapshot({});
    const bot = snap.bots.find((b) => b.botKey === BLOG)!;
    const getSnapshot = vi.fn(async () => {
      const s = await data.getSnapshot({});
      s.bots = s.bots.map((b) => (b.botKey === BLOG ? { ...bot, gone: true } : b));
      return s;
    });
    renderAt(`/agent/${BLOG}`, { ...data, getSnapshot });
    const msg = await message("Opened the pull request.");
    expect(within(msg).queryByRole("button", { name: "Reply" })).toBeNull();
  });
});

describe("A message's actions: Reply and More (DECISIONS 194)", () => {
  it("shows Reply as an icon button with a name and a tooltip, beside More, and no Reply word in the gutter", async () => {
    renderAt(`/agent/${BLOG}`);
    const msg = await message("Opened the pull request.");
    const reply = within(actions(msg)).getByRole("button", { name: "Reply" });
    expect(reply.getAttribute("title")).toBe("Reply");
    expect(reply.textContent).toBe("");
    expect(reply.querySelector("svg")).not.toBeNull();
    expect(more(msg).getAttribute("title")).toBe("More");
    expect(more(msg).getAttribute("aria-haspopup")).toBe("menu");
    expect(more(msg).getAttribute("aria-expanded")).toBe("false");
    expect(msg.querySelector(".msg-meta")?.textContent).not.toContain("Reply");
    expect(msg.querySelector(".msg-reply")).toBeNull();
  });

  it("More opens a menu of the message's other actions", async () => {
    renderAt(`/agent/${STANDUP}`);
    const msg = await message("Notes are drafted. Posting to #team.");
    fireEvent.click(more(msg));
    expect(more(msg).getAttribute("aria-expanded")).toBe("true");
    expect(menuItems()).toEqual(["Cite", "Send to…", "Copy text", "Open in Duet"]);
    expect(document.activeElement?.textContent).toBe("Cite");
  });

  it("Copy text puts the message's words on the clipboard and closes the menu", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    renderAt(`/agent/${BLOG}`);
    const msg = await message("Opened the pull request.");
    fireEvent.click(more(msg));
    fireEvent.click(screen.getByRole("menuitem", { name: "Copy text" }));
    expect(writeText).toHaveBeenCalledWith("Opened the pull request.");
    expect(screen.queryByRole("menu")).toBeNull();
    expect(document.activeElement).toBe(more(msg));
  });

  it("Cite quotes the whole message in the next one", async () => {
    renderAt(`/agent/${BLOG}`);
    const msg = await message("Opened the pull request.");
    fireEvent.click(more(msg));
    fireEvent.click(screen.getByRole("menuitem", { name: "Cite" }));
    const cites = getCitations(BLOG);
    expect(cites).toHaveLength(1);
    expect(cites[0]?.text).toBe("Opened the pull request.");
    expect(cites[0]?.source).toBe(`m:${msg.id.replace(/^msg-/, "")}`);
    expect(screen.queryByRole("menu")).toBeNull();
    expect(document.activeElement).toBe(box());
  });

  it("works from the keyboard: arrows open the menu and move in it, Escape closes it back on More", async () => {
    renderAt(`/agent/${STANDUP}`);
    const msg = await message("Notes are drafted. Posting to #team.");
    const button = more(msg);
    button.focus();
    fireEvent.keyDown(button, { key: "ArrowDown" });
    expect(document.activeElement?.textContent).toBe("Cite");
    fireEvent.keyDown(document.activeElement!, { key: "ArrowDown" });
    expect(document.activeElement?.textContent).toBe("Send to…");
    fireEvent.keyDown(document.activeElement!, { key: "ArrowDown" });
    expect(document.activeElement?.textContent).toBe("Copy text");
    fireEvent.keyDown(document.activeElement!, { key: "End" });
    expect(document.activeElement?.textContent).toBe("Open in Duet");
    fireEvent.keyDown(document.activeElement!, { key: "ArrowDown" });
    expect(document.activeElement?.textContent).toBe("Cite");
    fireEvent.keyDown(document.activeElement!, { key: "ArrowUp" });
    expect(document.activeElement?.textContent).toBe("Open in Duet");
    fireEvent.keyDown(document.activeElement!, { key: "Home" });
    expect(document.activeElement?.textContent).toBe("Cite");
    fireEvent.keyDown(document.activeElement!, { key: "Escape" });
    expect(screen.queryByRole("menu")).toBeNull();
    expect(document.activeElement).toBe(button);
    expect(button.getAttribute("aria-expanded")).toBe("false");
  });

  it("closes the menu on a click outside it", async () => {
    renderAt(`/agent/${BLOG}`);
    const msg = await message("Opened the pull request.");
    fireEvent.click(more(msg));
    expect(screen.getByRole("menu")).toBeTruthy();
    fireEvent.pointerDown(document.body);
    expect(screen.queryByRole("menu")).toBeNull();
  });
});

describe("Reply on a message you sent (DECISIONS 194)", () => {
  it("quotes your message, even where the provider links a reply to an agent's", async () => {
    const sendPrompt = accepted();
    renderAt(`/agent/${BLOG}`, { ...linking(), sendPrompt });
    const msg = await mine("Write up the OOMKilled triage notes as a post.");
    fireEvent.click(within(actions(msg)).getByRole("button", { name: "Reply" }));
    expect(replyTray()?.textContent).toContain("Replying to you");
    expect(document.activeElement).toBe(box());
    fireEvent.change(box(), { target: { value: "Shorter, please" } });
    fireEvent.keyDown(box(), { key: "Enter" });
    const req = (sendPrompt.mock.calls[0] as unknown as [Sent])[0];
    expect(req.text.endsWith("You wrote:\n> Write up the OOMKilled triage notes as a post.\n\nShorter, please")).toBe(true);
    expect(req.replyToEntryId).toBe("");
  });

  it("offers Copy text in its menu, and no Cite: you cite an agent's words", async () => {
    renderAt(`/agent/${BLOG}`);
    const msg = await mine("Write up the OOMKilled triage notes as a post.");
    fireEvent.click(more(msg));
    expect(menuItems()).toEqual(["Copy text"]);
  });
});
