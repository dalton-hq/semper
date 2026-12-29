import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { SendPromptResponseSchema, SendState } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { bot, today } from "../test/build";
import { fuzzyMatch, OutputAgent } from "./JumpTo";

const now = today(9, 4);

afterEach(() => {
  vi.useRealTimers();
  window.localStorage.clear();
});

function renderAt(path: string, data: SemperData = demoData(now), sendHoldMs?: number) {
  const history = createMemoryHistory({ initialEntries: [path] });
  render(<App data={data} since={new Date(now.getTime() - 7 * 86_400_000)} now={now} history={history} demo sendHoldMs={sendHoldMs} />);
  return history;
}

async function openJump(): Promise<HTMLInputElement> {
  await screen.findByRole("list", { name: "Agents" });
  fireEvent.keyDown(window, { key: "k", metaKey: true });
  return screen.getByRole("combobox", { name: "Jump to an agent, a chat, a view or an output" }) as HTMLInputElement;
}

function labels(): string[] {
  return within(screen.getByRole("listbox")).getAllByRole("option").map((o) => o.querySelector(".jump-option-label")?.textContent ?? "");
}

describe("fuzzyMatch", () => {
  it("matches letters in order", () => {
    expect(fuzzyMatch("mnn", "muninn")).toBe(true);
    expect(fuzzyMatch("", "anything")).toBe(true);
    expect(fuzzyMatch("BLG", "blog")).toBe(true);
    expect(fuzzyMatch("gb", "blog")).toBe(false);
  });
});

describe("Jump to (Cmd+K)", () => {
  it("keeps focus in the dialog and scrolls the active option into view", async () => {
    renderAt("/");
    const input = await openJump();
    const next = within(screen.getByRole("listbox")).getAllByRole("option")[1]!;
    next.scrollIntoView = vi.fn();
    fireEvent.keyDown(input, { key: "ArrowDown" });
    expect(next.scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });
    expect(input.getAttribute("aria-activedescendant")).toBe(next.id);
    for (const shiftKey of [false, true]) {
      expect(fireEvent.keyDown(input, { key: "Tab", shiftKey })).toBe(false);
      expect(document.activeElement).toBe(input);
    }
  });

  it("leaves confirmation and cancellation to the input method", async () => {
    const history = renderAt("/");
    const input = await openJump();
    fireEvent.change(input, { target: { value: "@blog Draft" } });
    fireEvent.keyDown(input, { key: "Enter", isComposing: true });
    fireEvent.keyDown(input, { key: "Escape", isComposing: true });
    expect(document.activeElement).toBe(input);
    expect(history.location.pathname).toBe("/");
    fireEvent.keyDown(input, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it.each(["/", "/settings"])("keeps shortcuts from opening a second window behind Settings at %s", async (path) => {
    const history = renderAt(path);
    await screen.findByRole("list", { name: "Agents" });
    if (path === "/") fireEvent.keyDown(window, { key: ",", metaKey: true });
    const settings = await screen.findByRole("dialog", { name: "Settings" });
    fireEvent.keyDown(window, { key: "k", ctrlKey: true });
    fireEvent.keyDown(window, { key: "O", shiftKey: true, metaKey: true });
    expect(screen.getAllByRole("dialog")).toEqual([settings]);
    expect(settings.contains(document.activeElement)).toBe(true);
    expect(history.location.pathname).toBe(path);
  });

  it("opens on Cmd+K, filters, and goes to the chosen agent on Enter", async () => {
    const history = createMemoryHistory({ initialEntries: ["/"] });
    render(<App data={demoData(now)} since={new Date(now.getTime() - 7 * 86_400_000)} now={now} history={history} demo />);
    await screen.findByRole("list", { name: "Agents" });
    fireEvent.keyDown(window, { key: "k", metaKey: true });
    const input = screen.getByRole("combobox", { name: "Jump to an agent, a chat, a view or an output" });
    expect(document.activeElement).toBe(input);
    fireEvent.change(input, { target: { value: "rsch" } });
    // The agent first, then what you can do for it.
    expect(labels()).toEqual(["research", "New deadline for research", "Add to favorites"]);
    fireEvent.keyDown(input, { key: "Enter" });
    expect(await screen.findByRole("heading", { level: 1, name: "research" })).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("closes on Escape", async () => {
    const history = createMemoryHistory({ initialEntries: ["/"] });
    render(<App data={demoData(now)} since={new Date(now.getTime() - 7 * 86_400_000)} now={now} history={history} demo />);
    await screen.findByRole("list", { name: "Agents" });
    fireEvent.click(screen.getByRole("button", { name: "Jump to an agent (⌘K)" }));
    fireEvent.keyDown(screen.getByRole("combobox"), { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

describe("Jump to: the extras (DESIGN 7.7)", () => {
  it("sends @agent message through the normal hold, with Undo in the thread", async () => {
    const sendPrompt = vi.fn();
    const history = renderAt("/", { ...demoData(now), sendPrompt });
    const input = await openJump();
    fireEvent.change(input, { target: { value: "@blog Draft the next post" } });
    expect(labels()).toEqual(["Send to blog"]);
    expect(within(screen.getByRole("listbox")).getByText("Draft the next post")).toBeTruthy();
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() => expect(history.location.pathname).toBe("/agent/claude%3Ademo-blog"));
    const bubble = (await screen.findByText("Draft the next post", { selector: ".bubble" })).closest(".msg-user") as HTMLElement;
    expect(within(bubble).getByText("Sending in 5 s")).toBeTruthy();
    fireEvent.click(within(bubble).getByRole("button", { name: "Undo" }));
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("sends it after the hold", async () => {
    const sendPrompt = vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
    renderAt("/", { ...demoData(now), sendPrompt });
    const input = await openJump();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.change(input, { target: { value: "@trg Check the alerts again" } });
    fireEvent.keyDown(input, { key: "Enter" });
    await act(async () => {});
    act(() => vi.advanceTimersByTime(4_999));
    expect(sendPrompt).not.toHaveBeenCalled();
    act(() => vi.advanceTimersByTime(1));
    expect(sendPrompt).toHaveBeenCalledTimes(1);
    expect(sendPrompt.mock.calls[0]![0]).toMatchObject({ botKey: "claude:demo-triage", text: "Check the alerts again" });
  });

  it("hands @group message to the group's page, where its review is, and sends nothing", async () => {
    const sendPrompt = vi.fn();
    const history = renderAt("/", { ...demoData(now), sendPrompt });
    const input = await openJump();
    fireEvent.change(input, { target: { value: "@launch Check in" } });
    expect(labels()).toEqual(["Message Launch team"]);
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() => expect(history.location.pathname).toBe("/group/grp_demo-launch"));
    expect(((await screen.findByRole("textbox", { name: /^Message Launch team/ })) as HTMLTextAreaElement).value).toBe("Check in");
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("says when no agent goes by that name", async () => {
    renderAt("/");
    const input = await openJump();
    fireEvent.change(input, { target: { value: "@zzz hello" } });
    expect(within(screen.getByRole("listbox")).getByText("No agent or group goes by that name.")).toBeTruthy();
  });

  it("answers the agent's open ask with the actions it has, held with Undo", async () => {
    const demo = demoData(now);
    const answerAsk = vi.fn(demo.answerAsk);
    const history = renderAt("/", { ...demo, answerAsk }, 0);
    const input = await openJump();
    fireEvent.change(input, { target: { value: "social" } });
    expect(labels()).toEqual(["social", "Answer social: Approve", "Answer social: Not now", "Skip social's question", "New deadline for social", "Add to favorites"]);
    fireEvent.click(within(screen.getByRole("listbox")).getByText("Answer social: Approve"));
    await waitFor(() => expect(history.location.pathname).toMatch(/^\/run\//));
    await waitFor(() => expect(answerAsk).toHaveBeenCalledTimes(1));
    expect(answerAsk.mock.calls[0]![0]).toMatchObject({ values: ["Approve"] });
  });

  it("lists the open thread's agent and what you can do for it first", async () => {
    renderAt("/agent/hermes:demo-social");
    await screen.findByRole("heading", { level: 1, name: "social" });
    fireEvent.keyDown(window, { key: "k", metaKey: true });
    expect(labels().slice(0, 5)).toEqual(["social", "Answer social: Approve", "Answer social: Not now", "Skip social's question", "New deadline for social"]);
  });

  it("opens the add form in the agent's Details on New deadline", async () => {
    const history = renderAt("/");
    const input = await openJump();
    fireEvent.change(input, { target: { value: "blog" } });
    fireEvent.click(within(screen.getByRole("listbox")).getByText("New deadline for blog"));
    await waitFor(() => expect(history.location.pathname).toBe("/agent/claude%3Ademo-blog"));
    const panel = await screen.findByRole("complementary", { name: "blog details" });
    expect(within(panel).getByRole("form", { name: "Add a deadline" })).toBeTruthy();
  });

  it("opens the form there too when that thread is already open", async () => {
    renderAt("/agent/claude:demo-blog");
    await screen.findByRole("heading", { level: 1, name: "blog" });
    fireEvent.keyDown(window, { key: "k", metaKey: true });
    fireEvent.click(within(screen.getByRole("listbox")).getByText("New deadline for blog"));
    const panel = await screen.findByRole("complementary", { name: "blog details" });
    expect(within(panel).getByRole("form", { name: "Add a deadline" })).toBeTruthy();
  });
});

describe("Jump to: favorites (DECISIONS 114)", () => {
  it("adds the selected agent to favorites, and the sidebar shows it there", async () => {
    renderAt("/");
    const input = await openJump();
    fireEvent.change(input, { target: { value: "rsch" } });
    const add = within(screen.getByRole("listbox")).getByText("Add to favorites").closest("li") as HTMLElement;
    expect(add.textContent).toContain("Keeps research at the top of the sidebar");
    fireEvent.click(add);
    const favs = await screen.findByRole("list", { name: "Favorites" });
    expect(within(favs).getByRole("link", { name: /research/ })).toBeTruthy();
    expect(within(screen.getByRole("list", { name: "Agents" })).queryByRole("link", { name: /^research/ })).toBeNull();
  });

  it("offers Remove from favorites for a starred agent, and takes it out", async () => {
    renderAt("/", demoData(now, { favorites: ["hermes:demo-research"] }));
    await screen.findByRole("list", { name: "Favorites" });
    const input = await openJump();
    fireEvent.change(input, { target: { value: "rsch" } });
    expect(labels()).toEqual(["research", "New deadline for research", "Remove from favorites"]);
    fireEvent.click(within(screen.getByRole("listbox")).getByText("Remove from favorites"));
    await waitFor(() => expect(screen.queryByRole("list", { name: "Favorites" })).toBeNull());
    expect(within(screen.getByRole("list", { name: "Agents" })).getByRole("link", { name: /^research/ })).toBeTruthy();
  });
});

describe("Jump to: what agents made and linked (DECISIONS 153)", () => {
  it("waits for the current search before letting Enter open an output", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    try {
      renderAt("/");
      const input = await openJump();
      fireEvent.change(input, { target: { value: "linear twice" } });
      await screen.findByText(/SEM-57: Scorer/, { selector: ".jump-option-label" });
      fireEvent.change(input, { target: { value: "that linkedin post" } });
      expect(within(screen.getByRole("listbox")).queryByRole("option")).toBeNull();
      expect(screen.getByText("Looking.")).toBeTruthy();
      fireEvent.keyDown(input, { key: "ArrowDown" });
      fireEvent.keyDown(input, { key: "Enter" });
      expect(open).not.toHaveBeenCalled();
      const first = await screen.findByText("a post on on-call load", { selector: ".jump-option-label" });
      expect(input.getAttribute("aria-activedescendant")).toBe(first.closest("li")?.id);
      fireEvent.keyDown(input, { key: "Enter" });
      expect(open).toHaveBeenCalledTimes(1);
    } finally {
      open.mockRestore();
    }
  });

  it.each([
    ["outputs", ["listOutputs"]],
    ["chats", ["listChats"]],
    ["chats or outputs", ["listChats", "listOutputs"]],
  ])("distinguishes a failed search of %s from no matches", async (what, calls) => {
    const down = Object.fromEntries(calls.map((c) => [c, vi.fn().mockRejectedValue(new Error("offline"))]));
    renderAt("/", { ...demoData(now), ...down });
    const input = await openJump();
    fireEvent.change(input, { target: { value: "zzqx nothing" } });
    const words = `Semper could not search ${what}.`;
    expect(await within(screen.getByRole("listbox")).findByText(words, {}, { timeout: 3000 })).toBeTruthy();
    expect(screen.getByText(words, { selector: '[role="status"]' })).toBeTruthy();
    expect(screen.queryByText("Nothing matches.")).toBeNull();
  });

  it("lists the outputs the words match under the agents, with the agent they came from", async () => {
    renderAt("/");
    const input = await openJump();
    fireEvent.change(input, { target: { value: "that linkedin post" } });
    const list = screen.getByRole("listbox");
    await waitFor(() => expect(labels()).toEqual(["a post on on-call load", "launch post"]));
    expect(within(list).getByText("What agents made and linked")).toBeTruthy();
    const first = within(list).getAllByRole("option")[0]!;
    expect(first.textContent).toContain("social");
    expect(first.querySelector(".agent-mark")).toBeTruthy();
    expect(screen.getByText("Enter opens it. Shift+Enter goes to the run it came from.")).toBeTruthy();
  });

  it("opens an output in the browser on Enter, and goes to its run on Shift+Enter", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    const history = renderAt("/");
    let input = await openJump();
    fireEvent.change(input, { target: { value: "linear twice" } });
    await waitFor(() => expect(labels()).toEqual(["SEM-57: Scorer looks at one pod twice"]));
    fireEvent.keyDown(input, { key: "Enter" });
    expect(open).toHaveBeenCalledWith("https://linear.app/example/issue/SEM-57/scorer-looks-at-one-pod-twice", "_blank", "noopener,noreferrer");
    input = await openJump();
    fireEvent.change(input, { target: { value: "linear twice" } });
    await waitFor(() => expect(labels()).toEqual(["SEM-57: Scorer looks at one pod twice"]));
    fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
    await waitFor(() => expect(history.location.pathname).toBe("/run/demo-muninn-0"));
    expect(open).toHaveBeenCalledTimes(1);
  });

  it("never asks for every output while the first words settle", async () => {
    const demo = demoData(now);
    const listOutputs = vi.fn(demo.listOutputs);
    renderAt("/", { ...demo, listOutputs });
    const input = await openJump();
    fireEvent.change(input, { target: { value: "linear twice" } });
    await waitFor(() => expect(labels()).toEqual(["SEM-57: Scorer looks at one pod twice"]));
    expect(listOutputs.mock.calls.map((c) => c[0].query)).toEqual(["linear twice"]);
  });

  it("does not look for outputs on one letter or an @ message", async () => {
    renderAt("/");
    const input = await openJump();
    fireEvent.change(input, { target: { value: "x" } });
    await new Promise((r) => setTimeout(r, 300));
    expect(screen.queryByText("What agents made and linked")).toBeNull();
    fireEvent.change(input, { target: { value: "@social linkedin" } });
    await new Promise((r) => setTimeout(r, 300));
    expect(screen.queryByText("What agents made and linked")).toBeNull();
  });
});

describe("Jump to: the agent an output came from", () => {
  it("shows a group chat as its members' makers, as the sidebar does", () => {
    const triage = bot("triage");
    const blog = bot("blog");
    const launch = bot("launch", undefined, { name: "Launch", isGroup: true, memberBotKeys: [blog.botKey, triage.botKey] });
    const { container } = render(<OutputAgent botKey={launch.botKey} bots={[triage, blog, launch]} />);
    expect(container.querySelector(".agent-mark")?.getAttribute("data-group")).toBe("true");
    expect([...container.querySelectorAll(".logo")].map((l) => l.getAttribute("data-platform"))).toEqual(["hermesagent"]);
    expect(container.textContent).toBe("Launch");
  });
});

