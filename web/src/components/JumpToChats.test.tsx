// Chats in Jump to (DECISIONS 379): every agent's, found by title.
import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { ListChatsRequestSchema, ListChatsResponseSchema, ListOutputsResponseSchema, OutputSchema, type Chat } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { InterruptKind, RunState, bot, chat, interrupt, run, snapshot, today, yesterday } from "../test/build";

const now = today(9, 30);

afterEach(() => vi.useRealTimers());

interface World {
  /** What the daemon finds, whatever the words. */
  found?: Chat[] | (() => Promise<Chat[]>);
  outputs?: string[];
}

const done = (name: string, summary: string, at: Date) => run(name, { summary, opened: at, closed: at });
const plan = chat("blog", "aaaa", "Launch plan", { run: done("blog", "Plan written", today(7)) });
const samePlan = chat("triage", "bbbb", "Launch plan", { run: done("triage", "Checked the plan", yesterday(9)) });

function world(w: World): { data: SemperData; asked: string[] } {
  const asked: string[] = [];
  const demo = demoData(now);
  const asks = chat("triage", "cccc", "Pager rota", { run: run("triage", { id: "r-rota", state: RunState.WAITING_HUMAN, opened: today(8) }) });
  const snap = snapshot({
    bots: [bot("blog"), bot("triage"), bot("nas", undefined, { botKey: "local:nas", provider: "local", name: "nas" })],
    chats: [asks, Object.assign(chat("nas", "dddd", "nas", { job: true }), { botKey: "local:nas" })],
    interrupts: [interrupt("triage", { kind: InterruptKind.QUESTION, title: "Who takes Friday?", created: today(8), runId: "r-rota", chatId: "cccc" })],
    now,
  });
  return {
    asked,
    data: {
      ...demo,
      getSnapshot: async () => snap,
      listOutputs: async () =>
        create(ListOutputsResponseSchema, {
          outputs: (w.outputs ?? []).map((title) => create(OutputSchema, { botKey: "hermes:blog", url: `https://example.com/${title}`, title, host: "example.com", runId: "r1" })),
        }),
      listChats: async (req) => {
        const r = create(ListChatsRequestSchema, req);
        if (r.query === "") return create(ListChatsResponseSchema, {});
        asked.push(r.query);
        const found = typeof w.found === "function" ? await w.found() : (w.found ?? []);
        return create(ListChatsResponseSchema, { chats: found.slice(0, r.limit) }); // as the daemon does
      },
    },
  };
}

async function open(w: World) {
  const { data, asked } = world(w);
  const history = createMemoryHistory({ initialEntries: ["/"] });
  render(<App data={data} since={yesterday(9)} now={now} history={history} demo />);
  await screen.findByRole("list", { name: "Agents" });
  fireEvent.keyDown(window, { key: "k", metaKey: true });
  const input = screen.getByRole("combobox", { name: "Jump to an agent, a chat, a view or an output" });
  return { history, input, asked };
}

const type = (input: HTMLElement, value: string) => fireEvent.change(input, { target: { value } });
const options = () => within(screen.getByRole("listbox")).queryAllByRole("option");
const labels = () => options().map((o) => o.querySelector(".jump-option-label")?.textContent ?? "");
const selected = () => options().find((o) => o.getAttribute("aria-selected") === "true");

describe("Jump to: chats (DECISIONS 379)", () => {
  it("lists the chats the words find, each with the agent it is with, and opens one on Enter", async () => {
    const { history, input, asked } = await open({ found: [plan, samePlan] });
    type(input, "launch plan");
    await waitFor(() => expect(labels()).toEqual(["Launch plan", "Launch plan"]));
    expect(asked).toEqual(["launch plan"]);
    expect(screen.getByText("Chats", { selector: ".jump-group" })).toBeTruthy();
    const [first, second] = options();
    expect(first!.textContent).toContain("blog");
    expect(first!.textContent).toContain("Plan written");
    expect(second!.textContent).toContain("triage");
    fireEvent.keyDown(input, { key: "ArrowDown" });
    expect(selected()).toBe(options()[1]);
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() => expect(history.location.pathname).toBe("/agent/hermes%3Atriage/chat/bbbb"));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("shows what waits for you, in the light and in words, from the page's own copy", async () => {
    const old = chat("triage", "cccc", "Pager rota", { run: done("triage", "An older answer", yesterday(9)) });
    const { input } = await open({ found: [old] });
    type(input, "rota");
    await waitFor(() => expect(labels()).toEqual(["Pager rota"]));
    const row = options()[0]!;
    expect(row.textContent).toContain("Who takes Friday?");
    expect(within(row).getByText(/needs you/)).toBeTruthy();
    expect(row.querySelector(".light-shape")?.getAttribute("data-state")).toBe("needs");
  });

  it("says how often a job ran", async () => {
    const job = chat("blog", "eeee", "Regular work", { job: true, runs: 63, run: done("blog", "Two posts", today(6)) });
    const { input } = await open({ found: [job] });
    type(input, "regular");
    await waitFor(() => expect(labels()).toEqual(["Regular work"]));
    expect(options()[0]!.textContent).toContain("63 runs");
  });

  it("does not list the one thread of a script next to the script itself", async () => {
    const one = Object.assign(chat("nas", "dddd", "nas", { job: true, runs: 3 }), { botKey: "local:nas" });
    const { input } = await open({ found: [one, plan] });
    type(input, "nas");
    await waitFor(() => expect(labels()).toContain("Launch plan"));
    expect(labels().filter((l) => l === "nas")).toHaveLength(1);
  });

  it("still lists six chats when a script's own thread is among the best", async () => {
    const one = Object.assign(chat("nas", "dddd", "nas", { job: true, runs: 3 }), { botKey: "local:nas" });
    const plans = Array.from({ length: 8 }, (_, i) => chat("blog", `ppp${i}`, `nas plan ${i}`, { run: done("blog", "Plan written", today(7)) }));
    const { input } = await open({ found: [one, ...plans] });
    type(input, "nas");
    await waitFor(() => expect(labels().filter((l) => l.startsWith("nas plan"))).toHaveLength(6));
  });

  it("asks for no chats before two letters, or in an @ message", async () => {
    const { input, asked } = await open({ found: [plan] });
    expect(screen.queryByText("Chats", { selector: ".jump-group" })).toBeNull();
    type(input, "l");
    await new Promise((r) => setTimeout(r, 300));
    type(input, "@blog launch");
    await new Promise((r) => setTimeout(r, 300));
    expect(asked).toEqual([]);
    expect(labels()).toEqual(["Send to blog"]);
  });

  it("keeps the row you are on when chats come in above it", async () => {
    let answer: (c: Chat[]) => void = () => {};
    const { input } = await open({ found: () => new Promise<Chat[]>((r) => (answer = r)), outputs: ["Launch post", "Launch notes"] });
    type(input, "launch");
    await waitFor(() => expect(labels()).toEqual(["Launch post", "Launch notes"]));
    fireEvent.keyDown(input, { key: "ArrowDown" });
    expect(selected()?.textContent).toContain("Launch notes");
    await act(async () => answer([plan]));
    await waitFor(() => expect(labels()).toEqual(["Launch plan", "Launch post", "Launch notes"]));
    expect(selected()?.textContent).toContain("Launch notes");
    expect(input.getAttribute("aria-activedescendant")).toBe(selected()!.id);
  });

  it("never opens a chat the words no longer match, while the next answer is on its way", async () => {
    const waits: ((c: Chat[]) => void)[] = [];
    const { history, input } = await open({ found: () => new Promise<Chat[]>((r) => waits.push(r)) });
    type(input, "launch");
    await waitFor(() => expect(waits).toHaveLength(1));
    await act(async () => waits[0]!([plan, samePlan]));
    await waitFor(() => expect(labels()).toEqual(["Launch plan", "Launch plan"]));
    type(input, "launch triage");
    expect(options().map((o) => o.querySelector(".jump-output-agent")?.textContent)).toEqual(["triage"]);
    type(input, "budget");
    expect(labels()).toEqual([]);
    fireEvent.keyDown(input, { key: "Enter" });
    expect(history.location.pathname).toBe("/");
    expect(screen.getByRole("dialog", { name: "Jump to" })).toBeTruthy();
  });

  it("says that nothing matches only once it has looked, and how many matched", async () => {
    let answer: (c: Chat[]) => void = () => {};
    const { input } = await open({ found: () => new Promise<Chat[]>((r) => (answer = r)) });
    type(input, "zzqq");
    expect(screen.queryByText("Nothing matches.")).toBeNull();
    await new Promise((r) => setTimeout(r, 250));
    expect(screen.queryByText("Nothing matches.")).toBeNull();
    await act(async () => answer([]));
    expect(await screen.findByText("Nothing matches.")).toBeTruthy();
    type(input, "launch plan");
    await new Promise((r) => setTimeout(r, 250));
    await act(async () => answer([plan, samePlan]));
    await waitFor(() => expect(screen.getByText("2 matches")).toBeTruthy());
  });

  it("scrolls to the row the arrow keys reach, and leaves the list alone for the mouse", async () => {
    const seen: string[] = [];
    const real = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (this: Element) {
      seen.push(this.querySelector(".jump-option-label")?.textContent ?? "");
    };
    try {
      const { input } = await open({ found: [plan, samePlan], outputs: ["Launch post"] });
      type(input, "launch");
      await waitFor(() => expect(labels()).toHaveLength(3));
      seen.length = 0;
      fireEvent.keyDown(input, { key: "ArrowDown" });
      fireEvent.keyDown(input, { key: "ArrowDown" });
      expect(seen).toEqual(["Launch plan", "Launch post"]);
      fireEvent.mouseMove(options()[0]!);
      expect(seen).toHaveLength(2);
    } finally {
      Element.prototype.scrollIntoView = real;
    }
  });
});
