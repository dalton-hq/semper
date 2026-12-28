import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { NoteScope } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { note, today } from "../test/build";
import { Composer } from "./Composer";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const freeze = note("note_freeze", "Freeze deploys until Monday.", new Date(2026, 10, 13, 7, 0));
const moved = note("note_moved", "The launch moved to 21 Nov.", new Date(2026, 10, 13, 8, 0));

afterEach(() => {
  vi.useRealTimers();
  window.localStorage.clear();
  window.sessionStorage.clear();
});

function renderAt(path: string, data: SemperData, sendHoldMs = 0) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />) };
}

/** The demo with notes pinned through its own PinNote, as the daemon would have them. */
async function withNotes(...pins: { text: string; scope?: NoteScope; groupId?: string; botKeys?: string[] }[]): Promise<SemperData> {
  const data = demoData(now, { acceptDelayMs: 0, clock: () => now });
  for (const p of pins) await data.pinNote({ text: p.text, scope: p.scope ?? NoteScope.EVERYONE, groupId: p.groupId, botKeys: p.botKeys });
  return data;
}

describe("the thread composer's notes", () => {
  it("says which note goes above the message, and sends it with the note", () => {
    const onSend = vi.fn();
    render(<Composer botKey="hermes:blog" botName="blog" onSend={onSend} notes={[moved, freeze]} />);
    expect(screen.getByRole("button", { name: "Adds 2 notes above your message." })).toBeTruthy();
    fireEvent.change(screen.getByRole("textbox", { name: "Message blog" }), { target: { value: "Draft the changelog" } });
    fireEvent.keyDown(screen.getByRole("textbox", { name: "Message blog" }), { key: "Enter" });
    expect(onSend).toHaveBeenCalledWith(
      "Note pinned in Semper on 13 Nov: The launch moved to 21 Nov.\nNote pinned in Semper on 13 Nov: Freeze deploys until Monday.\n\nDraft the changelog",
      { noteIds: ["note_moved", "note_freeze"], draftText: "Draft the changelog" },
    );
  });

  it("opens to the exact lines, and Remove leaves a note out of this message only", () => {
    const onSend = vi.fn();
    render(<Composer botKey="hermes:blog" botName="blog" onSend={onSend} notes={[freeze]} />);
    const summary = screen.getByRole("button", { name: "Adds 1 note: Freeze deploys until Monday." });
    expect(summary.getAttribute("aria-expanded")).toBe("false");
    // Under the box, so a docked ask above it meets the box directly.
    const box = screen.getByRole("textbox", { name: "Message blog" });
    expect(box.compareDocumentPosition(summary) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    fireEvent.click(summary);
    const list = screen.getByRole("list", { name: "Notes above this message" });
    expect(within(list).getByText("Note pinned in Semper on 13 Nov: Freeze deploys until Monday.")).toBeTruthy();
    fireEvent.click(within(list).getByRole("button", { name: "Remove the note Freeze deploys until Monday. from this message" }));
    expect(screen.getByRole("button", { name: "The note waits for your next message." })).toBeTruthy();
    fireEvent.change(screen.getByRole("textbox", { name: "Message blog" }), { target: { value: "Go" } });
    fireEvent.keyDown(screen.getByRole("textbox", { name: "Message blog" }), { key: "Enter" });
    expect(onSend).toHaveBeenCalledWith("Go");
  });

  it("shows nothing when no note waits", () => {
    render(<Composer botKey="hermes:blog" botName="blog" onSend={() => {}} notes={[]} />);
    expect(screen.queryByText(/Adds/)).toBeNull();
  });
});

describe("a note through the app", () => {
  it("goes once with the next message to an agent, then no longer shows", async () => {
    const data = await withNotes({ text: "Freeze deploys until Monday." });
    const send = vi.spyOn(data, "sendPrompt");
    renderAt("/agent/claude%3Ademo-blog", data);
    const box = (await screen.findByRole("textbox", { name: "Message blog" })) as HTMLTextAreaElement;
    expect(await screen.findByRole("button", { name: "Adds 1 note: Freeze deploys until Monday." })).toBeTruthy();
    fireEvent.change(box, { target: { value: "Draft the changelog" } });
    fireEvent.keyDown(box, { key: "Enter" });
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1));
    const req = send.mock.calls[0]![0];
    expect(req.text).toBe("Note pinned in Semper on 13 Nov: Freeze deploys until Monday.\n\nDraft the changelog");
    expect(req.noteIds).toHaveLength(1);
    await waitFor(() => expect(screen.queryByRole("button", { name: /Adds 1 note/ })).toBeNull());
  });

  it("is listed from the Inbox's quiet line, with who it went to, and can be removed", async () => {
    const data = await withNotes({ text: "Freeze deploys until Monday." }, { text: "Answer in one paragraph.", scope: NoteScope.AGENTS, botKeys: ["claude:demo-blog"] });
    renderAt("/", data);
    const line = await screen.findByRole("button", { name: "2 pinned notes" });
    fireEvent.click(line);
    const dialog = screen.getByRole("dialog", { name: "Pinned notes" });
    expect(within(dialog).getByText("Freeze deploys until Monday.")).toBeTruthy();
    expect(within(dialog).getByText("For everyone")).toBeTruthy();
    expect(within(dialog).getByText("For blog")).toBeTruthy();
    expect(within(dialog).getAllByText("Not sent yet. Each agent gets it with your next message to it.").length).toBe(2);
    expect(within(dialog).getByText(/2 notes, about \d+ tokens in all/)).toBeTruthy();
    // Who has each note, behind a button that says what it does.
    const show = within(dialog).getAllByRole("button", { name: "Show agents" })[0]!;
    fireEvent.click(show);
    expect(within(dialog).getByRole("list", { name: "Who has this note" })).toBeTruthy();
    expect(within(dialog).getByRole("button", { name: "Hide agents" })).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove the note Answer in one paragraph." }));
    expect(await within(dialog).findByText("Note removed. Runs already going may still use it.")).toBeTruthy();
    await waitFor(() => expect(within(dialog).queryByText("Answer in one paragraph.")).toBeNull());
  });

  it("is not offered when nothing is pinned", async () => {
    renderAt("/", demoData(now));
    await screen.findByRole("textbox", { name: /Message|Ask/ });
    expect(screen.queryByRole("button", { name: /pinned note/ })).toBeNull();
  });
});

describe("Note mode in the box above the Inbox", () => {
  it("pins the text for everyone after the hold, and sends nothing", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const data = demoData(now, { acceptDelayMs: 0, clock: () => now });
    const pin = vi.spyOn(data, "pinNote");
    const send = vi.spyOn(data, "sendPrompt");
    renderAt("/", data, 5_000);
    const box = (await screen.findByRole("textbox", { name: /ask Semper/i })) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: "/note Freeze deploys until Monday." } });
    expect(screen.getByText("Pins a note for everyone. Nothing is sent now. Each agent gets it with your next message to it.")).toBeTruthy();
    fireEvent.keyDown(box, { key: "Enter" });
    expect(await screen.findByText(/Pinning the note in 5 s/)).toBeTruthy();
    expect(pin).not.toHaveBeenCalled();
    await act(async () => {
      vi.advanceTimersByTime(5_000);
    });
    await waitFor(() => expect(pin).toHaveBeenCalledTimes(1));
    expect(pin.mock.calls[0]![0]).toMatchObject({ text: "Freeze deploys until Monday.", scope: NoteScope.EVERYONE });
    expect(send).not.toHaveBeenCalled();
    expect(await screen.findByRole("button", { name: "1 pinned note" })).toBeTruthy();
  });

  it("takes the note back with Undo, and the text comes back", async () => {
    const data = demoData(now, { acceptDelayMs: 0, clock: () => now });
    const pin = vi.spyOn(data, "pinNote");
    renderAt("/", data, 5_000);
    const box = (await screen.findByRole("textbox", { name: /ask Semper/i })) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: "/note Freeze deploys." } });
    fireEvent.keyDown(box, { key: "Enter" });
    fireEvent.click(await screen.findByRole("button", { name: "Undo" }));
    expect(box.value).toBe("/note Freeze deploys.");
    expect(pin).not.toHaveBeenCalled();
  });
});

describe("notes on a group page", () => {
  it("says which member gets a note, and sends each member its own text", async () => {
    const data = await withNotes({ text: "Answer in one paragraph.", scope: NoteScope.AGENTS, botKeys: ["claude:demo-blog"] });
    const send = vi.spyOn(data, "sendPrompt");
    renderAt("/group/grp_demo-launch", data);
    const who = await screen.findByRole("group", { name: "Who gets it" });
    expect(within(who).getByText("plus 1 note")).toBeTruthy();
    expect(within(who).getAllByText(/plus/)).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Adds 1 note: Answer in one paragraph." }));
    expect(screen.getByText("For blog")).toBeTruthy();
    const box = screen.getByRole("textbox", { name: "Message Launch team" });
    fireEvent.change(box, { target: { value: "Draft the launch post" } });
    fireEvent.keyDown(box, { key: "Enter" });
    await waitFor(() => expect(send).toHaveBeenCalledTimes(3));
    const blog = send.mock.calls.find((c) => c[0].botKey === "claude:demo-blog")![0];
    expect(blog.text).toBe(
      "Note pinned in Semper on 13 Nov: Answer in one paragraph.\n\nYou are working on the v2 launch. Answer in one paragraph.\n\nDraft the launch post",
    );
    expect(blog.noteIds).toHaveLength(1);
    const social = send.mock.calls.find((c) => c[0].botKey === "hermes:demo-social")![0];
    expect(social.text).toBe("You are working on the v2 launch. Answer in one paragraph.\n\nDraft the launch post");
    expect(social.noteIds).toEqual([]);
  });

  it("pins a note for the group, and lists the group's notes", async () => {
    const data = demoData(now, { acceptDelayMs: 0, clock: () => now });
    const pin = vi.spyOn(data, "pinNote");
    const send = vi.spyOn(data, "sendPrompt");
    renderAt("/group/grp_demo-launch", data);
    const box = await screen.findByRole("textbox", { name: "Message Launch team" });
    fireEvent.change(box, { target: { value: "The launch moved to 21 Nov." } });
    fireEvent.click(screen.getByRole("button", { name: "Pin as a note for Launch team" }));
    await waitFor(() => expect(pin).toHaveBeenCalledWith(expect.objectContaining({ text: "The launch moved to 21 Nov.", scope: NoteScope.GROUP, groupId: "grp_demo-launch" })));
    const list = await screen.findByRole("list", { name: "Pinned for Launch team" });
    expect(within(list).getByText("The launch moved to 21 Nov.")).toBeTruthy();
    expect(within(list).getByText("For Launch team")).toBeTruthy();
    expect(send).not.toHaveBeenCalled();
    // The members' composers now carry it.
    expect(await screen.findByRole("button", { name: "Adds 1 note: The launch moved to 21 Nov." })).toBeTruthy();
  });
});
