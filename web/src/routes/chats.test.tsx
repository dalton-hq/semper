// An agent's chats on screen (DECISIONS 334, 335): its page lists them, each
// is a thread of its own with a box of its own, and what named no chat is
// under Other. The data is made up here: one agent that reports through the
// connector, and one Semper reads in full.
import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import {
  GetRunResponseSchema,
  ListChatsRequestSchema,
  ListChatsResponseSchema,
  ListRunsRequestSchema,
  ListRunsResponseSchema,
  SearchThreadResponseSchema,
  SendPromptRequestSchema,
  SendPromptResponseSchema,
  SendState,
  type Bot,
  type Chat,
  type Interrupt,
  type Message,
  type Run,
  type SendPromptRequest,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { BotHealth, InterruptKind, MessageRole, RunState, bot, chat, interrupt, message, run, snapshot, today, yesterday } from "../test/build";
import { jobsLabel } from "../components/ChatList";

const now = today(9, 30);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const PLANNER = "claude-duet:planner";

/** The builders make Grok Bot agents: this one reports through the connector. */
const mine = <T extends { botKey: string }>(x: T): T => Object.assign(x, { botKey: PLANNER });

function inChat(id: string, o: Parameters<typeof run>[1]): Run {
  return Object.assign(mine(run("planner", o)), { chatId: id });
}

function chatOf(id: string, title: string, r: Run, o: Parameters<typeof chat>[3] = {}): Chat {
  const c = mine(chat("planner", id, title, { run: r, ...o }));
  return Object.assign(c, { lastRun: r });
}

interface World {
  bot?: Bot;
  runs?: Run[];
  chats?: Chat[];
  asks?: Interrupt[];
  messages?: Record<string, Message[]>;
  /** Chats only listChats has: older than what the snapshot holds. */
  older?: Chat[];
  hits?: { runId: string; entryId: string; chatId: string; parts: { text: string; match: boolean }[] }[];
}

const planner = () => bot("planner", BotHealth.IDLE, { botKey: PLANNER, provider: "claude-duet", route: "pickup" });

const said = { brief: "Your brief is ready: 5 meetings.", notes: "Sorted 9 notes. Three became tasks.", loose: "Read the wiki" };

/** The usual morning: a chat that asks, a finished one, a job, and a run that named no chat. */
function morning(): Required<Omit<World, "bot" | "older" | "hits">> {
  const asks = inChat("asks", { id: "r-asks", opened: today(8), state: RunState.WAITING_HUMAN, summary: "The review and the call overlap" });
  const notes = inChat("notes", { id: "r-notes", opened: today(7), closed: today(7, 11), summary: said.notes });
  const brief = inChat("brief", { id: "r-brief", opened: today(6), closed: today(6, 9), summary: said.brief });
  const loose = inChat("", { id: "r-loose", opened: yesterday(9), closed: yesterday(10), summary: said.loose });
  return {
    runs: [asks, notes, brief, loose],
    chats: [chatOf("asks", "Thursday's design review", asks), chatOf("notes", "Notes into tasks", notes), chatOf("brief", "Morning brief", brief, { job: true, runs: 12, writable: true })],
    asks: [mine(interrupt("planner", { kind: InterruptKind.QUESTION, title: "Which one should I move?", created: today(8, 5), runId: "r-asks", chatId: "asks" }))],
    messages: {
      "r-notes": [
        message("r-notes", "n1", MessageRole.BOT, "Checked in: Sort yesterday's notes", today(7), { asked: "Turn my notes into tasks." }),
        message("r-notes", "n2", MessageRole.BOT, `${said.notes}\n\nThe other six are ideas.`, today(7, 11)),
      ],
      "r-brief": [message("r-brief", "b1", MessageRole.BOT, "Checked in: Morning brief", today(6)), message("r-brief", "b2", MessageRole.BOT, said.brief, today(6, 9))],
      "r-asks": [message("r-asks", "a1", MessageRole.BOT, "Checked in: Clear the overlap", today(8), { asked: "Make sure nothing clashes." })],
      "r-loose": [message("r-loose", "l1", MessageRole.BOT, "Checked in.", yesterday(9)), message("r-loose", "l2", MessageRole.BOT, said.loose, yesterday(10))],
    },
  };
}

function dataOf(w: World, sent: SendPromptRequest[] = []): SemperData {
  const runs = w.runs ?? [];
  const chats = w.chats ?? [];
  return {
    ...demoData(now),
    getSnapshot: async () => snapshot({ bots: [w.bot ?? planner()], runs, chats, interrupts: w.asks, now }),
    listChats: async (req) => {
      const r = create(ListChatsRequestSchema, req);
      return create(ListChatsResponseSchema, { chats: [...chats, ...(w.older ?? [])].filter((c) => c.botKey === r.botKey), other: runs.some((x) => x.botKey === r.botKey && x.chatId === "") });
    },
    listRuns: async (req) => {
      const r = create(ListRunsRequestSchema, req);
      return create(ListRunsResponseSchema, { runs: runs.filter((x) => x.botKey === r.botKey && (r.chatId === undefined || x.chatId === r.chatId)) });
    },
    getRun: async (req) => create(GetRunResponseSchema, { run: runs.find((x) => x.id === req.runId), messages: w.messages?.[req.runId ?? ""] ?? [] }),
    searchThread: async () => create(SearchThreadResponseSchema, { hits: w.hits ?? [] }),
    sendPrompt: async (req) => {
      sent.push(create(SendPromptRequestSchema, req));
      return create(SendPromptResponseSchema, { nonce: `n${sent.length}`, state: SendState.QUEUED });
    },
  };
}

function open(path: string, w: World = morning(), o: { sent?: SendPromptRequest[]; holdMs?: number } = {}) {
  const history = createMemoryHistory({ initialEntries: [path] });
  render(<App data={dataOf(w, o.sent)} since={since} now={now} history={history} demo sendHoldMs={o.holdMs ?? 0} />);
  return history;
}

const box = () => screen.findByRole("textbox", { name: /Message planner/ });

async function say(text: string) {
  const el = await box();
  fireEvent.change(el, { target: { value: text } });
  fireEvent.keyDown(el, { key: "Enter" });
}

const rowNames = (list: HTMLElement, cls: string) => Array.from(list.querySelectorAll(cls)).map((e) => e.firstChild?.textContent);

describe("an agent's page (DECISIONS 334)", () => {
  it("lists its chats, its jobs apart, and Other, each a link to its thread", async () => {
    open(`/agent/${PLANNER}`);
    const chats = await screen.findByRole("region", { name: "Chats" });
    expect(rowNames(chats, ".chat-title")).toEqual(["Thursday's design review", "Notes into tasks"]);
    expect(within(chats).getByText("Which one should I move?")).toBeTruthy();
    expect(within(chats).getByRole("link", { name: /Notes into tasks/ }).getAttribute("href")).toBe("/agent/claude-duet%3Aplanner/chat/notes");
    const jobs = screen.getByRole("region", { name: "Scheduled jobs" });
    expect(within(jobs).getByText(/12 runs, /)).toBeTruthy();
    const other = await screen.findByRole("list", { name: "Other" });
    expect(within(other).getByRole("link").getAttribute("href")).toBe("/agent/claude-duet%3Aplanner/other");
    // No thread here, and the question is answered in its chat, not on this page.
    expect(document.querySelector("section.run")).toBeNull();
    expect(screen.queryByRole("region", { name: "planner asks" })).toBeNull();
  });

  it("names the repeated work after what it is: a bot made here may have no schedule", () => {
    expect(jobsLabel("semper")).toBe("Its job");
    expect(jobsLabel("local")).toBe("Jobs");
    expect(jobsLabel("claude-duet")).toBe("Scheduled jobs");
  });

  it("says whose account it is, once, and not for an agent Semper reads in full", async () => {
    open(`/agent/${PLANNER}`);
    expect(await screen.findByText("This is planner's own account. The word-for-word chat stays in Claude Duet.")).toBeTruthy();
  });

  it("adds the older chats the snapshot does not hold", async () => {
    const w = morning();
    open(`/agent/${PLANNER}`, { ...w, older: [chatOf("may", "Plan the May trip", inChat("may", { id: "r-may", opened: yesterday(1), summary: "Booked" }))] });
    expect(await screen.findByRole("link", { name: /Plan the May trip/ })).toBeTruthy();
  });

  it("shows words that wait for a chat on top, and where they go", async () => {
    const w = morning();
    const waits = inChat("", { id: "r-waits", opened: today(9, 29), state: RunState.SENDING, summary: "Book a table for Friday." });
    open(`/agent/${PLANNER}`, { ...w, runs: [waits, ...w.runs] });
    const list = await screen.findByRole("list", { name: "Waiting to be taken" });
    expect(within(list).getByText("Book a table for Friday.")).toBeTruthy();
    expect(within(list).getByText("Waits in Semper. The next chat planner checks in from takes it.")).toBeTruthy();
  });

  it("sends what you write here to no chat in particular", async () => {
    const sent: SendPromptRequest[] = [];
    open(`/agent/${PLANNER}`, morning(), { sent });
    await say("Book a table for Friday.");
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toMatchObject({ botKey: PLANNER, chatId: "", text: "Book a table for Friday." });
  });

  it("stays one thread for an agent with no chats", async () => {
    const w = morning();
    open(`/agent/${PLANNER}`, { ...w, chats: [], runs: w.runs.map((r) => Object.assign(r, { chatId: "" })) });
    await waitFor(() => expect(document.querySelectorAll("section.run")).toHaveLength(4));
    expect(document.querySelector(".chat-list")).toBeNull();
  });
});

describe("a chat (DECISIONS 334, 335)", () => {
  it("shows its own runs alone, under its title, with the way back to the agent", async () => {
    open(`/agent/${PLANNER}/chat/notes`);
    expect(await screen.findByRole("heading", { level: 1, name: "Notes into tasks" })).toBeTruthy();
    await screen.findByText("Turn my notes into tasks.");
    expect(document.querySelectorAll("section.run")).toHaveLength(1);
    expect(within(screen.getByRole("banner")).getByRole("link", { name: "planner" }).getAttribute("href")).toBe("/agent/claude-duet%3Aplanner");
  });

  it("reads as a conversation: your words as the agent tells them, then its report in full, said once", async () => {
    open(`/agent/${PLANNER}/chat/notes`);
    const asked = await screen.findByText("Turn my notes into tasks.");
    expect(asked.closest(".bubble")).toBeTruthy();
    expect(screen.getByText("You asked in Claude Duet, as planner tells it")).toBeTruthy();
    const thread = document.querySelector<HTMLElement>("section.run")!;
    expect(within(thread).getAllByText(/Sorted 9 notes/)).toHaveLength(1);
    expect(within(thread).getByText(/The other six are ideas\./)).toBeTruthy();
    // What it called the run is a name, not something it said to you.
    expect(within(thread).getByText("Checked in: Sort yesterday's notes").className).toContain("msg-checkin");
    expect(within(thread).queryByText("reported", { exact: true, selector: ".run-inferred" })).toBeNull();
    expect(screen.getByText(/The start of this chat in Semper\. This is planner's own account\./)).toBeTruthy();
  });

  it("keeps a job's report in the run's head: nobody asked for it", async () => {
    open(`/agent/${PLANNER}/chat/brief`);
    const thread = await waitFor(() => {
      const el = document.querySelector<HTMLElement>("section.run");
      expect(el?.textContent).toContain("Checked in: Morning brief");
      return el!;
    });
    expect(within(thread).getAllByText(said.brief)).toHaveLength(1);
    expect(screen.getByText(/The start of this job in Semper/)).toBeTruthy();
  });

  it("sends what you write in it to that chat", async () => {
    const sent: SendPromptRequest[] = [];
    open(`/agent/${PLANNER}/chat/notes`, morning(), { sent });
    await say("Renew the passport.");
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toMatchObject({ botKey: PLANNER, chatId: "notes" });
    expect(screen.getByText(/Waits in Semper until planner checks in from this chat/)).toBeTruthy();
  });

  it("keeps a send, and its Undo, in the chat it was written in", async () => {
    open(`/agent/${PLANNER}/chat/notes`, morning(), { holdMs: 60_000 });
    await say("Renew the passport.");
    expect(await screen.findByRole("button", { name: "Undo" })).toBeTruthy();
    // Not in another of its chats.
    fireEvent.click(within(screen.getByRole("list", { name: "planner's chats" })).getByRole("link", { name: /Morning brief/ }));
    await screen.findByRole("heading", { level: 1, name: "Morning brief" });
    expect(screen.queryByRole("button", { name: "Undo" })).toBeNull();
    expect(((await box()) as HTMLTextAreaElement).value).toBe("");
    // Back in its own: Undo puts the words in this box again.
    fireEvent.click(within(screen.getByRole("list", { name: "planner's chats" })).getByRole("link", { name: /Notes into tasks/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Undo" }));
    await waitFor(async () => expect(((await box()) as HTMLTextAreaElement).value).toBe("Renew the passport."));
  });

  it("has no box where Semper cannot write, and says why and where to", async () => {
    const w = morning();
    const job = chatOf("brief", "Morning brief", w.runs[2]!, { job: true, runs: 12, writable: false });
    open(`/agent/${PLANNER}/chat/brief`, { ...w, chats: [w.chats[0]!, w.chats[1]!, job] });
    expect(await screen.findByText(/This job runs on its schedule, so there is nobody to write to here/)).toBeTruthy();
    expect(screen.getByRole("link", { name: "write on its page" }).getAttribute("href")).toBe("/agent/claude-duet%3Aplanner");
    expect(screen.queryByRole("textbox", { name: /Message planner/ })).toBeNull();
  });

  it("says so for a chat Semper does not know", async () => {
    open(`/agent/${PLANNER}/chat/nope`);
    expect(await screen.findByText("Semper does not know this chat of planner.")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Go to its chats" })).toBeTruthy();
  });
});

describe("Other, and links to a run (DECISIONS 334)", () => {
  it("holds the runs that named no chat, and those alone", async () => {
    open(`/agent/${PLANNER}/other`);
    expect(await screen.findByRole("heading", { level: 1, name: "Other" })).toBeTruthy();
    expect(await screen.findByText(said.loose)).toBeTruthy();
    expect(document.querySelectorAll("section.run")).toHaveLength(1);
  });

  it("follows words it held into the chat that took them", async () => {
    const h = open(`/agent/${PLANNER}/other?run=r-notes`);
    await waitFor(() => expect(h.location.pathname).toBe("/agent/claude-duet%3Aplanner/chat/notes"));
    expect(h.location.search).toContain("r-notes");
  });

  it("opens a run where it is: in its chat, or under Other", async () => {
    const h = open("/run/r-notes");
    await waitFor(() => expect(h.location.pathname).toBe("/agent/claude-duet%3Aplanner/chat/notes"));
    expect(await screen.findByRole("heading", { level: 1, name: "Notes into tasks" })).toBeTruthy();
  });

  it("opens a run that named no chat under Other", async () => {
    const h = open("/run/r-loose");
    await waitFor(() => expect(h.location.pathname).toBe("/agent/claude-duet%3Aplanner/other"));
  });
});

describe("chats around the app (DECISIONS 334)", () => {
  it("lists them under the agent in the sidebar, what needs you first, and marks the one on screen alone", async () => {
    open(`/agent/${encodeURIComponent(PLANNER)}/chat/notes`);
    const list = await screen.findByRole("list", { name: "planner's chats" });
    expect(Array.from(list.querySelectorAll(".sb-chat-title")).map((e) => e.textContent)).toEqual(["Thursday's design review", "Notes into tasks", "Morning brief"]);
    expect(within(list).getByRole("link", { name: /Thursday's design review.*, needs you/ })).toBeTruthy();
    await waitFor(() => expect(within(list).getByRole("link", { name: /Notes into tasks/ }).getAttribute("aria-current")).toBe("page"));
    expect(document.querySelectorAll(".sb-agent[aria-current], .sb-chat[aria-current]")).toHaveLength(1);
  });

  it("folds a long list, and opens it on a click", async () => {
    const runs = Array.from({ length: 9 }, (_, i) => inChat(`c${i}`, { id: `r${i}`, opened: today(8 - i), summary: "Done" }));
    open("/", { runs, chats: runs.map((r, i) => chatOf(`c${i}`, `Chat ${i}`, r)) });
    const list = await screen.findByRole("list", { name: "planner's chats" });
    expect(within(list).getAllByRole("link")).toHaveLength(4);
    fireEvent.click(within(list).getByRole("button", { name: "Show 5 more" }));
    expect(within(list).getAllByRole("link")).toHaveLength(9);
    fireEvent.click(within(list).getByRole("button", { name: "Show fewer" }));
    expect(within(list).getAllByRole("link")).toHaveLength(4);
  });

  it("names the chat that asks in the Inbox", async () => {
    open("/");
    const chatName = await waitFor(() => {
      const el = document.querySelector(".inbox-chat");
      expect(el).toBeTruthy();
      return el!;
    });
    expect(chatName.textContent).toBe("Thursday's design review");
  });

  it("says which chat a search match is in, and opens it there", async () => {
    const h = open(`/agent/${PLANNER}/chat/asks`, { ...morning(), hits: [{ runId: "r-notes", entryId: "n2", chatId: "notes", parts: [{ text: "Sorted 9 ", match: false }, { text: "notes", match: true }] }] });
    await screen.findByRole("heading", { level: 1, name: "Thursday's design review" });
    fireEvent.click(screen.getByRole("button", { name: /Search this thread/ }));
    fireEvent.change(await screen.findByRole("combobox", { name: "Search planner's thread" }), { target: { value: "notes" } });
    const hit = await screen.findByRole("option");
    expect(hit.textContent).toContain("Sorted 9 notes");
    // The search looks in all of the agent's chats, so each match says which one it is in.
    expect(within(hit).getByText("Notes into tasks")).toBeTruthy();
    fireEvent.click(hit);
    await waitFor(() => expect(h.location.pathname).toBe("/agent/claude-duet%3Aplanner/chat/notes"));
  });
});
