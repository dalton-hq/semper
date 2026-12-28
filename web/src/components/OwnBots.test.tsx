import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { BotSchema, ChatKind, ChatSchema, GetOwnBotSetupResponseSchema, GetRunResponseSchema, ListRunsResponseSchema, MessageRole, RunTrigger, WatchEventsResponseSchema, type Bot, type Message, type WatchEventsResponse } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { message, run, snapshot, today } from "../test/build";

// Connect your own bot (DECISIONS 353): one line to copy for each kind, and a
// light that turns at the bot's first word. Nothing to turn on.

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

function renderAt(path: string, data: SemperData) {
  const history = createMemoryHistory({ initialEntries: [path] });
  render(<App data={data} since={since} now={now} history={history} />);
  return history;
}

/** A Semper with these bots, which can grow while the page is open. */
function own(bots: Bot[], more: Partial<SemperData> = {}): SemperData {
  return {
    ...demoData(now),
    getSnapshot: async () => snapshot({ bots, now }),
    getOwnBotSetup: async () => create(GetOwnBotSetupResponseSchema, { command: "/Users/ana/.semper/bin/semper", userHome: "/Users/ana", prompt: "Connect the bot in this project to Semper\n/Users/ana/.semper/bin/semper bot ask NAME" }),
    ...more,
  } as unknown as SemperData;
}

const local = (name: string, at: Date, route = "pickup") =>
  create(BotSchema, { botKey: `local:${name}`, providerBotId: name, name, provider: "local", route, lastActivityAt: timestampFromDate(at) });

const sheet = () => screen.findByRole("region", { name: "Connect your own bot" });

describe("Connect your own bot", () => {
  it("has one line for every coding agent here and its first words, and the other ways folded (DECISIONS 386)", async () => {
    renderAt("/bots/connect", own([]));
    const s = await sheet();
    expect(await within(s).findByText("~/.semper/bin/semper connect")).toBeTruthy();
    expect(within(s).getByText("Check in with Semper, report what you are working on, and ask me one question there.")).toBeTruthy();
    const other = within(s).getByText("Another agent, or do it yourself").parentElement as HTMLDetailsElement;
    expect(other.open).toBe(false);
    expect(within(other).getByText(/Connect yourself to Semper/)).toBeTruthy();
    expect(within(s).getByText("claude mcp add -s user semper -- ~/.semper/bin/semper bot mcp")).toBeTruthy();
    expect(within(s).getByText("codex mcp add semper -- ~/.semper/bin/semper bot mcp")).toBeTruthy();
    expect(within(s).getByText("Waiting for its first word. This changes by itself.")).toBeTruthy();
  });

  it("writes the line for a script as its name and command are typed", async () => {
    renderAt("/bots/connect", own([]));
    const s = await sheet();
    fireEvent.click(within(s).getByRole("radio", { name: "A script" }));
    expect(await within(s).findByText("~/.semper/bin/semper bot run backup -- ./backup.sh")).toBeTruthy();
    fireEvent.change(within(s).getByRole("textbox", { name: "Name" }), { target: { value: "Nightly Dump" } });
    fireEvent.change(within(s).getByRole("textbox", { name: "Its command" }), { target: { value: "pg_dump app | gzip > app.gz" } });
    expect(within(s).getByText("~/.semper/bin/semper bot run nightly-dump -- sh -c 'pg_dump app | gzip > app.gz'")).toBeTruthy();
  });

  it("makes a command one to talk to, and says what it may do", async () => {
    renderAt("/bots/connect", own([]));
    const s = await sheet();
    fireEvent.click(within(s).getByRole("radio", { name: "A command to talk to" }));
    expect(await within(s).findByText("~/.semper/bin/semper bot listen claude --remember -- claude -p")).toBeTruthy();
    fireEvent.click(within(s).getByRole("radio", { name: "Ollama" }));
    expect(within(s).getByText("~/.semper/bin/semper bot listen local --remember -- ollama run llama3.2")).toBeTruthy();
    expect(within(s).getByText(/without asking in Semper first/)).toBeTruthy();
  });

  it("has the daemon's own prompt for the coding agent in a bot's project (DECISIONS 387)", async () => {
    renderAt("/bots/connect", own([]));
    const s = await sheet();
    fireEvent.click(within(s).getByRole("radio", { name: "Your own code" }));
    expect((await within(s).findByText(/Connect the bot in this project to Semper/)).textContent).toContain("/Users/ana/.semper/bin/semper bot ask NAME");
    expect(within(s).getByText("Waiting for its first word. This changes by itself.")).toBeTruthy();
  });

  it("is offered on the first run, above the platforms", async () => {
    const history = renderAt("/", { ...own([]), getSnapshot: async () => snapshot({ bots: [], providers: [], now }) } as SemperData);
    fireEvent.click(await screen.findByRole("link", { name: "Connect it" }));
    await waitFor(() => expect(history.location.pathname).toBe("/bots/connect"));
  });

  it("goes from one row of Settings to the other, with Settings open", async () => {
    renderAt("/settings", own([]));
    const mine = await screen.findByRole("listitem", { name: "Your own bots" });
    fireEvent.click(within(mine).getByRole("button", { name: "Connect one" }));
    fireEvent.click(await within(mine).findByRole("radio", { name: "Elsewhere" }));
    fireEvent.click(within(mine).getByRole("button", { name: "Set up another MCP agent" }));
    const other = await screen.findByRole("region", { name: "Another MCP agent setup" });
    // It runs on this computer after all: no address, no sign-in.
    fireEvent.click(within(mine).getByRole("button", { name: "Close" }));
    fireEvent.click(within(other).getByRole("button", { name: "Connect it with one line" }));
    expect(await within(mine).findByRole("region", { name: "Connect your own bot" })).toBeTruthy();
  });

  it("turns at the first word of a new bot, and opens it", async () => {
    const bots = [local("old", new Date(now.getTime() - 3_600_000))];
    let announce: () => void = () => {};
    const announced = new Promise<void>((resolve) => (announce = resolve));
    const history = renderAt(
      "/bots/connect",
      own(bots, {
        async *watchEvents(_req, options): AsyncGenerator<WatchEventsResponse> {
          yield create(WatchEventsResponseSchema, { heartbeat: true });
          await announced;
          yield create(WatchEventsResponseSchema, { seq: 900n, type: "bot.updated", entity: { case: "bot", value: bots.at(-1)! } });
          await new Promise<void>((resolve) => options?.signal?.addEventListener("abort", () => resolve()));
        },
      }),
    );
    const s = await sheet();
    await within(s).findByText("Waiting for its first word. This changes by itself.");
    bots.push(local("blog", new Date()));
    act(announce);
    const open = await within(s).findByRole("link", { name: "Open blog" }, { timeout: 4_000 });
    fireEvent.click(open);
    await waitFor(() => expect(history.location.pathname).toBe("/agent/local%3Ablog"));
  });

  it("sends a bot that runs elsewhere to the connector, and a phone to the computer", async () => {
    renderAt("/bots/connect", own([], { getOwnBotSetup: async () => Promise.reject(new ConnectError("local only", Code.PermissionDenied)) } as Partial<SemperData>));
    const s = await sheet();
    expect((await within(s).findByRole("alert")).textContent).toContain("Do this on the computer the bot runs on");
    fireEvent.click(within(s).getByRole("radio", { name: "Elsewhere" }));
    fireEvent.click(within(s).getByRole("button", { name: "Set up another MCP agent" }));
    expect(await screen.findByRole("region", { name: "Another MCP agent setup" })).toBeTruthy();
  });

  it("is a row in Settings, Connections, ready from the start", async () => {
    renderAt("/settings", own([]));
    const row = await screen.findByRole("listitem", { name: "Your own bots" });
    expect(within(row).getByText("Ready")).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Connect one" }));
    expect(await within(row).findByText("~/.semper/bin/semper connect")).toBeTruthy();
  });

  it("is a click away for someone who opened New bot", async () => {
    const history = renderAt("/bots/new", own([]));
    fireEvent.click(await screen.findByRole("link", { name: "Connect one you have" }));
    await waitFor(() => expect(history.location.pathname).toBe("/bots/connect"));
  });
});

describe("a chat with your own bot", () => {
  const chat = (writable: boolean) => create(ChatSchema, { botKey: "local:helper", id: "c1", title: "The shop", kind: writable ? ChatKind.CHAT : ChatKind.JOB, writable, openedAt: timestampFromDate(today(8, 0)), lastActivityAt: timestampFromDate(today(8, 5)) });
  const open = (writable: boolean, summary: string, messages: Message[], path = "/agent/local%3Ahelper/chat/c1") => {
    const bot = Object.assign(local("helper", today(8, 5), writable ? "listening" : "pickup"), { name: "helper" });
    const r = Object.assign(run("helper", { id: "r1", opened: today(8, 0), closed: today(8, 5), summary }), { botKey: "local:helper", chatId: "c1", trigger: RunTrigger.UNSPECIFIED });
    renderAt(path, own([bot], {
      getSnapshot: async () => Object.assign(snapshot({ bots: [bot], runs: [r], now }), { chats: [chat(writable)] }),
      listRuns: async () => create(ListRunsResponseSchema, { runs: [r] }),
      getRun: async () => create(GetRunResponseSchema, { run: r, messages }),
    } as Partial<SemperData>));
  };

  it("shows its answer as it was written, once, and your words once", async () => {
    open(true, "Got it. Two orders:", [
      message("r1", "u1", MessageRole.USER, "What is new in the shop today?", today(8, 0)),
      message("r1", "c1", MessageRole.BOT, "Checked in: What is new in the shop", today(8, 0)),
      message("r1", "b1", MessageRole.BOT, "**Got it.** Two orders:\n\n- a lamp\n- a chair", today(8, 5)),
    ]);
    const said = await screen.findByText("Got it.", { selector: ".prose strong" });
    const thread = said.closest<HTMLElement>("section.run")!;
    expect(within(thread).getByText("a lamp", { selector: "li" })).toBeTruthy();
    expect(thread.textContent).not.toContain("Checked in:");
    expect(within(thread).getAllByText(/Got it\./)).toHaveLength(1);
    expect(thread.textContent).not.toContain("Semper does not read");
  });

  it("shows what a script printed as it was printed", async () => {
    open(false, "Copied 312 files", [
      message("r1", "c1", MessageRole.BOT, "Started.", today(8, 0)),
      message("r1", "b1", MessageRole.BOT, "Copied 312 files\n\n* one\n* two", today(8, 5)),
    ]);
    const out = await screen.findByText(/\* one/, { selector: ".reported-text" });
    const thread = out.closest<HTMLElement>("section.run")!;
    expect(within(thread).getByText("Ran")).toBeTruthy();
    expect(within(thread).queryByText("Started.")).toBeNull();
    expect(within(thread).getAllByText(/Copied 312 files/)).toHaveLength(1);
  });

  it("opens a script that does one thing at its runs, with no list of one in between", async () => {
    for (const path of ["/agent/local%3Ahelper", "/agent/local%3Ahelper/chat/c1"]) {
      open(false, "Copied 312 files", [message("r1", "b1", MessageRole.BOT, "Copied 312 files", today(8, 5))], path);
      expect(await screen.findByRole("heading", { level: 1, name: "helper" })).toBeTruthy();
      await waitFor(() => expect(document.querySelectorAll("section.run")).toHaveLength(1));
      expect(screen.queryByRole("list", { name: "helper's chats" })).toBeNull();
      expect(screen.getByText(/It does not read messages/)).toBeTruthy();
      cleanup();
    }
  });

  it("shows what a script asked and what it did then in one thread, until it has two jobs", async () => {
    const bot = Object.assign(local("shop", today(8, 5), "pickup"), { name: "shop" });
    const thread = (id: string, kind: ChatKind, h: number) => create(ChatSchema, { botKey: "local:shop", id, title: id, kind, openedAt: timestampFromDate(today(h, 0)), lastActivityAt: timestampFromDate(today(h, 5)) });
    const did = (id: string, chatId: string, h: number, summary: string) =>
      Object.assign(run("shop", { id, opened: today(h, 0), closed: today(h, 5), summary }), { botKey: "local:shop", chatId, trigger: RunTrigger.UNSPECIFIED });
    const show = (chats: ReturnType<typeof thread>[], path: string) => {
      const runs = [did("r2", "Reports", 8, "Refunded three orders"), did("r1", "Refund them?", 7, "Got your answer and went on.")];
      renderAt(path, own([bot], {
        getSnapshot: async () => Object.assign(snapshot({ bots: [bot], runs, now }), { chats }),
        listRuns: async () => create(ListRunsResponseSchema, { runs }),
        getRun: async (req: { runId?: string }) => create(GetRunResponseSchema, { run: runs.find((r) => r.id === req.runId), messages: [] }),
      } as Partial<SemperData>));
    };
    const two = [thread("Reports", ChatKind.JOB, 8), thread("Refund them?", ChatKind.CHAT, 7)];
    // The Inbox opens the question's own address: it is the same thread.
    for (const path of ["/agent/local%3Ashop", "/agent/local%3Ashop/chat/Refund%20them%3F"]) {
      show(two, path);
      await waitFor(() => expect(document.querySelectorAll("section.run")).toHaveLength(2));
      expect([...document.querySelectorAll("section.run .run-summary")].map((x) => x.textContent)).toEqual(["Got your answer and went on.", "Refunded three orders"]);
      cleanup();
    }
    show([...two, thread("Nightly", ChatKind.JOB, 6)], "/agent/local%3Ashop");
    expect(await screen.findByRole("list", { name: "shop's chats" })).toBeTruthy();
  });

  it("lists the chats of a bot you can write to, one too", async () => {
    open(true, "Hello", [], "/agent/local%3Ahelper");
    expect(await screen.findByRole("list", { name: "helper's chats" })).toBeTruthy();
    expect(document.querySelectorAll("section.run")).toHaveLength(0);
  });
});
