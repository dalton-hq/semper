import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { BotSchema, SendPromptResponseSchema, SendState } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { MemberState, group, today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const LAUNCH = "grp_demo-launch";
const NOTE = "You are working on the v2 launch. Answer in one paragraph.";

afterEach(() => {
  vi.useRealTimers();
  window.localStorage.clear();
});

function renderAt(path: string, data: SemperData = demoData(now), sendHoldMs?: number) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />) };
}

function memberBoxes(): HTMLInputElement[] {
  return within(screen.getByRole("group", { name: "Who gets it" })).getAllByRole("checkbox") as HTMLInputElement[];
}

async function groupBox(): Promise<HTMLTextAreaElement> {
  return (await screen.findByRole("textbox", { name: /^Message Launch team/ })) as HTMLTextAreaElement;
}

describe("Groups in the sidebar", () => {
  it("lists saved groups with their most urgent light, how many agents and what needs you", async () => {
    renderAt("/");
    const list = await screen.findByRole("list", { name: "Saved groups" });
    const link = within(list).getByRole("link", { name: /Launch team/ });
    expect(link.getAttribute("href")).toBe(`/group/${LAUNCH}`);
    // social waits on a choice: the group shows it.
    expect(link.querySelector("[data-shape='dot-ring']")).toBeTruthy();
    expect(within(link).getByText("3 agents")).toBeTruthy();
    // One thing waits: the light says so, with no number beside it.
    expect(link.querySelector(".count")).toBeNull();
    expect(screen.getByRole("button", { name: "Make a group" })).toBeTruthy();
  });
});

describe("A group's page", () => {
  it("explains the current recipients and a disabled send at the message box", async () => {
    renderAt(`/group/${LAUNCH}`);
    const el = await groupBox();
    const hint = () => document.getElementById(el.getAttribute("aria-describedby")!)?.textContent;
    expect(hint()).toContain("3 runs.");
    for (const member of memberBoxes()) fireEvent.click(member);
    expect(hint()).toBe("Tick at least one agent.");
    expect((screen.getByRole("button", { name: "Send to 0" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("says who gets a message, then sends to each under one Undo on the multi-agent page", async () => {
    const sendPrompt = vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
    const { history } = renderAt(`/group/${LAUNCH}`, { ...demoData(now), sendPrompt });
    expect(await screen.findByRole("heading", { level: 1, name: "Launch team" })).toBeTruthy();
    expect(screen.getByText("3 agents, 1 needs you")).toBeTruthy();
    expect(memberBoxes().map((b) => [b.name, b.checked])).toEqual([
      ["blog", true],
      ["social", true],
      ["research", true],
    ]);
    expect(screen.getByText(NOTE)).toBeTruthy();
    expect((screen.getByRole("checkbox", { name: "Put the group's note above your message" }) as HTMLInputElement).checked).toBe(true);
    expect(screen.getByRole("button", { name: "Send to 3" })).toBeTruthy();

    const el = await groupBox();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.change(el, { target: { value: "Draft the changelog for Friday." } });
    fireEvent.keyDown(el, { key: "Enter" });
    await act(async () => {});
    expect(history.location.pathname).toMatch(/^\/sent\//);
    expect(screen.getByRole("heading", { level: 1, name: "Your message to Launch team" })).toBeTruthy();
    expect(screen.getAllByRole("button", { name: "Undo" })).toHaveLength(1);
    act(() => vi.advanceTimersByTime(5_000));
    expect(sendPrompt).toHaveBeenCalledTimes(3);
    const reqs = sendPrompt.mock.calls.map((c) => c[0] as { botKey: string; text: string; groupId: string; batchId: string });
    expect(reqs.map((r) => r.botKey)).toEqual(["claude:demo-blog", "hermes:demo-social", "hermes:demo-research"]);
    expect(reqs.every((r) => r.groupId === LAUNCH && r.batchId !== "" && r.text === `${NOTE}\n\nDraft the changelog for Friday.`)).toBe(true);
  });

  // Chrome's scroll methods return a promise since 2026. Handed back from an
  // effect, React calls it on the way out, and the app fell over.
  it("can be left in a browser whose scrollTo returns a promise", async () => {
    const own = Object.getOwnPropertyDescriptor(Element.prototype, "scrollTo");
    Object.defineProperty(Element.prototype, "scrollTo", { configurable: true, writable: true, value: () => Promise.resolve() });
    try {
      // From the Inbox: the page then has its list from the start, and scrolls it.
      const { history } = renderAt("/");
      await screen.findByRole("list", { name: "Saved groups" });
      act(() => history.push(`/group/${LAUNCH}`));
      await groupBox();
      act(() => history.push("/"));
      await waitFor(() => expect(screen.queryByRole("textbox", { name: /^Message Launch team/ })).toBeNull());
      expect(screen.queryByText("Something went wrong!")).toBeNull();
      expect(screen.getByRole("heading", { level: 1, name: /Inbox/ })).toBeTruthy();
    } finally {
      if (own) Object.defineProperty(Element.prototype, "scrollTo", own);
      else delete (Element.prototype as { scrollTo?: unknown }).scrollTo;
    }
  });

  it("continues a list on Shift+Enter in the group's box (DECISIONS 191)", async () => {
    renderAt(`/group/${LAUNCH}`);
    const el = await groupBox();
    fireEvent.change(el, { target: { value: "1. Draft it" } });
    el.setSelectionRange(el.value.length, el.value.length);
    fireEvent.keyDown(el, { key: "Enter", shiftKey: true });
    expect(el.value).toBe("1. Draft it\n2. ");
  });

  it("leaves out an agent and the note for this send only", async () => {
    const sendPrompt = vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
    renderAt(`/group/${LAUNCH}`, { ...demoData(now), sendPrompt }, 0);
    const el = await groupBox();
    fireEvent.click(screen.getByRole("checkbox", { name: "social" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "Put the group's note above your message" }));
    expect(screen.getByRole("button", { name: "Send to 2" })).toBeTruthy();
    fireEvent.change(el, { target: { value: "Check in" } });
    fireEvent.keyDown(el, { key: "Enter" });
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledTimes(2));
    const reqs = sendPrompt.mock.calls.map((c) => c[0] as { botKey: string; text: string });
    expect(reqs.map((r) => [r.botKey, r.text])).toEqual([
      ["claude:demo-blog", "Check in"],
      ["hermes:demo-research", "Check in"],
    ]);
  });

  it("brings the message back to the group's page on Undo, without the note", async () => {
    const sendPrompt = vi.fn();
    const { history } = renderAt(`/group/${LAUNCH}`, { ...demoData(now), sendPrompt });
    const el = await groupBox();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    fireEvent.change(el, { target: { value: "Check in" } });
    fireEvent.keyDown(el, { key: "Enter" });
    await act(async () => {});
    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    await act(async () => {});
    act(() => vi.advanceTimersByTime(10_000));
    expect(sendPrompt).not.toHaveBeenCalled();
    vi.useRealTimers();
    await waitFor(() => expect(history.location.pathname).toBe(`/group/${LAUNCH}`));
    expect((await groupBox()).value).toBe("Check in");
  });

  it("shows each message sent to the group, newest first, with how each send went", async () => {
    const demo = demoData(now, { acceptDelayMs: 0, replyDelayMs: 0 });
    await demo.sendPrompt({ botKey: "claude:demo-blog", text: "Earlier", clientRequestId: "r1", batchId: "b-1", groupId: LAUNCH });
    await demo.sendPrompt({ botKey: "claude:demo-blog", text: "Later", clientRequestId: "r2", batchId: "b-2", groupId: LAUNCH });
    await waitFor(async () => expect((await demo.listBatches({ batchId: "b-2" })).batches[0]?.sends[0]?.state).toBe(SendState.ACCEPTED));
    renderAt(`/group/${LAUNCH}`, demo);
    const history = await screen.findByRole("list", { name: "Sent to Launch team" });
    const items = within(history).getAllByRole("listitem", { name: /^Message/ });
    expect(items.map((i) => i.querySelector(".bubble")?.textContent)).toEqual(["Later", "Earlier"]);
    expect(within(items[0]!).getByText("Sent")).toBeTruthy();
    expect(within(items[0]!).getByRole("link", { name: "See the answers" }).getAttribute("href")).toBe("/sent/b-2");
  });

  it("skips members that cannot get messages, and says why", async () => {
    const demo = demoData(now);
    const data: SemperData = {
      ...demo,
      async getSnapshot(req, opts) {
        const snap = await demo.getSnapshot(req, opts);
        snap.bots.push(create(BotSchema, { botKey: "hermes:demo-oldie", provider: "hermes", name: "oldie", gone: true, receiptCompliance: -1 }));
        snap.groups.push(group("grp_mixed", "Mixed", ["demo-muninn", ["demo-oldie", MemberState.GONE, "Removed from Hermes."]]));
        return snap;
      },
    };
    renderAt("/group/grp_mixed", data);
    await screen.findByRole("heading", { level: 1, name: "Mixed" });
    expect(memberBoxes().map((b) => b.name)).toEqual(["muninn"]);
    const skippedList = screen.getByRole("list", { name: "Skipped" });
    expect(skippedList.textContent).toBe("oldie: Removed from Hermes.");
    expect(screen.getByRole("button", { name: "Send to 1" })).toBeTruthy();
  });
});

describe("Editing a group in Details", () => {
  it("renames it, removes and adds agents, and changes the note, each with the version it saw", async () => {
    const demo = demoData(now);
    const saveGroup = vi.fn(demo.saveGroup);
    renderAt(`/group/${LAUNCH}`, { ...demo, saveGroup });
    await screen.findByRole("heading", { level: 1, name: "Launch team" });
    fireEvent.click(screen.getByRole("button", { name: "Details" }));
    const panel = screen.getByRole("complementary", { name: "Launch team details" });
    // Named as the kind it is, so it is not taken for a platform's group chat (DECISIONS 146).
    expect(within(panel).getByText("Saved group of 3 agents")).toBeTruthy();

    const name = within(panel).getByRole("textbox", { name: "Name" });
    fireEvent.change(name, { target: { value: "Launch crew" } });
    fireEvent.blur(name);
    await waitFor(() => expect(screen.getByRole("heading", { level: 1, name: "Launch crew" })).toBeTruthy());
    expect(saveGroup.mock.calls[0]![0]).toMatchObject({ groupId: LAUNCH, name: "Launch crew", baseVersion: "v1" });
    expect(within(panel).getByText("Saved.")).toBeTruthy();

    fireEvent.click(within(panel).getByRole("button", { name: "Remove social" }));
    await waitFor(() => expect(within(panel).queryByRole("button", { name: "Remove social" })).toBeNull());
    expect(saveGroup.mock.calls[1]![0]).toMatchObject({ memberBotKeys: ["claude:demo-blog", "hermes:demo-research"], baseVersion: "v2" });

    fireEvent.click(within(panel).getByRole("button", { name: "Add agents" }));
    fireEvent.click(within(panel).getByRole("button", { name: "Add triage" }));
    await waitFor(() => expect(within(panel).getByRole("button", { name: "Remove triage" })).toBeTruthy());

    const note = within(panel).getByRole("textbox", { name: "Note" });
    fireEvent.change(note, { target: { value: "Keep it short." } });
    fireEvent.blur(note);
    await waitFor(() => expect(saveGroup).toHaveBeenCalledTimes(4));
    expect(saveGroup.mock.calls[3]![0]).toMatchObject({ note: "Keep it short." });

    // Undo puts the last change back.
    fireEvent.click(within(panel).getByRole("button", { name: "Undo" }));
    await waitFor(() => expect(saveGroup).toHaveBeenCalledTimes(5));
    expect(saveGroup.mock.calls[4]![0]).toMatchObject({ note: NOTE });
  });

  it("says so when the group changed on another device", async () => {
    const demo = demoData(now);
    const saveGroup = vi.fn().mockRejectedValue(new ConnectError("This group changed on another device. Look again.", Code.FailedPrecondition));
    renderAt(`/group/${LAUNCH}`, { ...demo, saveGroup });
    await screen.findByRole("heading", { level: 1, name: "Launch team" });
    fireEvent.click(screen.getByRole("button", { name: "Details" }));
    const name = screen.getByRole("textbox", { name: "Name" });
    fireEvent.change(name, { target: { value: "Other" } });
    fireEvent.blur(name);
    expect(await screen.findByRole("alert")).toHaveProperty("textContent", "This group changed on another device. Look again.");
  });

  it("archives it once asked, and restores it", async () => {
    renderAt(`/group/${LAUNCH}`);
    await screen.findByRole("heading", { level: 1, name: "Launch team" });
    fireEvent.click(screen.getByRole("button", { name: "Details" }));
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    expect(screen.getByText("Archive Launch team? Past sends keep its name.")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Archive it" }));
    expect(await screen.findByText("Archived. Restore it to send to it.")).toBeTruthy();
    expect(screen.queryByRole("textbox", { name: /^Message Launch team/ })).toBeNull();
    const archived = screen.getByRole("list", { name: "Archived groups" });
    expect(within(archived).getByRole("link", { name: /Launch team/ })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Restore" }));
    expect(await groupBox()).toBeTruthy();
  });
});

describe("Making a group", () => {
  it("makes a new group from the sidebar", async () => {
    const { history } = renderAt("/");
    fireEvent.click(await screen.findByRole("button", { name: "Make a group" }));
    fireEvent.click(screen.getByRole("menuitem", { name: /New group/ }));
    expect(await screen.findByRole("heading", { level: 1, name: "New group" })).toBeTruthy();
    fireEvent.change(screen.getByRole("textbox", { name: "Name" }), { target: { value: "Watchers" } });
    fireEvent.click(screen.getByRole("checkbox", { name: "triage" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "muninn" }));
    fireEvent.click(screen.getByRole("button", { name: "Save the group" }));
    expect(await screen.findByRole("heading", { level: 1, name: "Watchers" })).toBeTruthy();
    expect(history.location.pathname).toMatch(/^\/group\/grp_/);
  });

  it("refuses a name another group has, in the daemon's words", async () => {
    renderAt("/groups/new");
    fireEvent.change(await screen.findByRole("textbox", { name: "Name" }), { target: { value: "launch team" } });
    fireEvent.click(screen.getByRole("checkbox", { name: "triage" }));
    fireEvent.click(screen.getByRole("button", { name: "Save the group" }));
    expect(await screen.findByRole("alert")).toHaveProperty("textContent", "Another group is called launch team.");
  });

  it("saves the agents of a message to several agents as a group", async () => {
    // Saved messages older than a week are dropped, counted from the clock: pin it to the day the tests pretend it is.
    vi.useFakeTimers({ now, toFake: ["Date"] });
    const at = now.getTime() - 60_000;
    window.localStorage.setItem(
      "semper.batches",
      JSON.stringify([{ id: "b1", text: "Check in", at, botKeys: ["claude:demo-triage", "hermes:demo-research"], keys: ["x1", "x2"] }]),
    );
    renderAt("/sent/b1");
    // A quick group says how long it stays, and how to keep it (DECISIONS 146).
    expect(await screen.findByText("A quick group: it stays under Groups for a week. Save it to keep it.")).toBeTruthy();
    fireEvent.click(await screen.findByRole("button", { name: "Save as group" }));
    const name = screen.getByRole("textbox", { name: "Group name" }) as HTMLInputElement;
    expect(name.value).toBe("triage and research");
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    const link = await screen.findByRole("link", { name: "Open triage and research" });
    expect(link.getAttribute("href")).toMatch(/^\/group\/grp_/);
  });
});
