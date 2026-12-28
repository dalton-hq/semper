import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { BotSchema, GroupMemberSchema, MemberState, NoteScope } from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { clearDrafts } from "../lib/drafts";
import { readSuggestCounts } from "../lib/suggestCounts";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

afterEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
  clearDrafts();
});

function renderAt(path: string, data: SemperData, sendHoldMs = 0) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />) };
}

function demo(): SemperData {
  return demoData(now, { acceptDelayMs: 0, clock: () => now });
}

async function box(): Promise<HTMLTextAreaElement> {
  return (await screen.findByRole("textbox", { name: /ask Semper/i })) as HTMLTextAreaElement;
}

async function chooseMode(name: string) {
  fireEvent.click(screen.getByRole("button", { name: /^Mode: .* Change mode$/ }));
  fireEvent.click(screen.getByRole("menuitemradio", { name }));
}

describe("Suggest in the box above the Inbox", () => {
  it("suggests agents after a pause, with why, and adds one only on a click", async () => {
    const data = demo();
    const send = vi.spyOn(data, "sendPrompt");
    renderAt("/", data);
    fireEvent.change(await box(), { target: { value: "draft the changelog for Friday" } });
    const list = await screen.findByRole("list", { name: "Suggested agents" });
    expect(within(list).getByText("Suggested: blog")).toBeTruthy();
    expect(within(list).getByText(/Its description: Drafts posts and opens pull requests on the site\./)).toBeTruthy();
    // A reason that ends with its own period is not given a second one.
    expect(list.textContent).not.toMatch(/\.\./);
    // Nothing was added: the box still asks Semper.
    expect(screen.getByRole("button", { name: "To everyone. Pick an agent" })).toBeTruthy();
    expect(screen.getByText("Semper answers from what it has seen. No agent is woken.")).toBeTruthy();
    fireEvent.click(within(list).getByRole("button", { name: "Add blog" }));
    expect(screen.getByRole("button", { name: "To blog. Pick another agent" })).toBeTruthy();
    expect(screen.getByText("Sends to blog in Claude now. 1 run.")).toBeTruthy();
    expect(send).not.toHaveBeenCalled();
  });

  it("never suggests more than 3, and a name decides", async () => {
    const data = demo();
    const suggest = vi.spyOn(data, "suggestTargets");
    renderAt("/", data);
    fireEvent.change(await box(), { target: { value: "ask blog, triage, research and inbox to check in" } });
    const list = await screen.findByRole("list", { name: "Suggested agents" });
    expect(within(list).getAllByRole("listitem").map((li) => li.textContent?.split(".")[0])).toEqual([
      "Suggested: blogYou named blog",
      "Suggested: triageYou named triage",
      "Suggested: researchYou named research",
    ]);
    expect(suggest).toHaveBeenCalled();
  });

  it("offers a named group, whose page has the review a group send needs", async () => {
    const { history } = renderAt("/", demo());
    fireEvent.change(await box(), { target: { value: "tell the Launch team the date moved" } });
    const list = await screen.findByRole("list", { name: "Suggested agents" });
    fireEvent.click(within(list).getByRole("button", { name: "Open Launch team with your message" }));
    await waitFor(() => expect(history.location.pathname).toBe("/group/grp_demo-launch"));
    expect(((await screen.findByRole("textbox", { name: "Message Launch team" })) as HTMLTextAreaElement).value).toBe("tell the Launch team the date moved");
  });

  it("counts a suggestion taken off again, and an agent picked that was not suggested, as misses", async () => {
    renderAt("/", demo(), 5_000);
    const el = await box();
    fireEvent.change(el, { target: { value: "draft the changelog for Friday" } });
    const list = await screen.findByRole("list", { name: "Suggested agents" });
    fireEvent.click(within(list).getByRole("button", { name: "Add blog" }));
    fireEvent.click(within(list).getByRole("button", { name: "Add inbox" }));
    fireEvent.click(screen.getByRole("button", { name: "Remove inbox" }));
    fireEvent.keyDown(el, { key: "Enter" });
    expect(readSuggestCounts()).toEqual({ sends: 1, taken: 1, missed: 1 });
  });
});

describe("Send to everyone", () => {
  it("comes only from a choice, says the count first, and reviews before anything goes", async () => {
    const data = demo();
    const send = vi.spyOn(data, "sendPrompt");
    renderAt("/", data);
    const el = await box();
    fireEvent.change(el, { target: { value: "Check in before the launch" } });
    await chooseMode("Send to everyone");
    expect(screen.getByText("Sends to all 7 agents after a review. 7 runs.")).toBeTruthy();
    fireEvent.keyDown(el, { key: "Enter" });
    const sheet = screen.getByRole("dialog", { name: "Send to all 7 agents? 7 runs." });
    expect(send).not.toHaveBeenCalled();
    const who = within(sheet).getByRole("list", { name: "Who gets it" });
    expect(within(who).getAllByRole("checkbox")).toHaveLength(7);
    expect(within(sheet).getByText("The message, the same for all 7:")).toBeTruthy();
    expect(within(sheet).getByRole("button", { name: "Pin it as a note instead: 0 runs now" })).toBeTruthy();
    expect(within(sheet).getByText(/7 runs\. Semper cannot tell what these runs cost\./)).toBeTruthy();
    fireEvent.click(within(who).getByRole("checkbox", { name: /standup/ }));
    expect(screen.getByRole("dialog", { name: "Send to 6 of 7 agents? 6 runs." })).toBeTruthy();
    fireEvent.click(within(sheet).getByRole("button", { name: "Send to 6" }));
    await waitFor(() => expect(send).toHaveBeenCalledTimes(6));
    const batches = new Set(send.mock.calls.map((c) => c[0].batchId));
    expect(batches.size).toBe(1);
    expect(send.mock.calls.map((c) => c[0].botKey)).not.toContain("claude-duet:standup");
  });

  it("offers the suggested agents instead, and pinning a note instead sends nothing", async () => {
    const data = demo();
    const send = vi.spyOn(data, "sendPrompt");
    const pin = vi.spyOn(data, "pinNote");
    renderAt("/", data);
    const el = await box();
    fireEvent.change(el, { target: { value: "draft the changelog for Friday" } });
    await screen.findByRole("list", { name: "Suggested agents" });
    await chooseMode("Send to everyone");
    fireEvent.keyDown(el, { key: "Enter" });
    let sheet = screen.getByRole("dialog", { name: /Send to all 7 agents/ });
    fireEvent.click(within(sheet).getByRole("button", { name: "Send to the 2 suggested agents" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByText("Sends to 2 agents now, each on its own. 2 runs.")).toBeTruthy();

    await chooseMode("Send to everyone");
    fireEvent.keyDown(el, { key: "Enter" });
    sheet = screen.getByRole("dialog", { name: /Send to all 7 agents/ });
    fireEvent.click(within(sheet).getByRole("button", { name: "Pin it as a note instead: 0 runs now" }));
    await waitFor(() => expect(pin).toHaveBeenCalledWith(expect.objectContaining({ text: "draft the changelog for Friday", scope: NoteScope.EVERYONE })));
    expect(send).not.toHaveBeenCalled();
  });

  it("shows an agent whose text differs, with its notes, and sends each its own text", async () => {
    const data = demo();
    await data.pinNote({ text: "Answer in one paragraph.", scope: NoteScope.AGENTS, botKeys: ["claude:demo-blog"] });
    const send = vi.spyOn(data, "sendPrompt");
    renderAt("/", data);
    const el = await box();
    fireEvent.change(el, { target: { value: "Check in" } });
    await chooseMode("Send to everyone");
    fireEvent.keyDown(el, { key: "Enter" });
    const sheet = await screen.findByRole("dialog", { name: /Send to all 7 agents/ });
    expect(within(sheet).getByText("The message:")).toBeTruthy();
    fireEvent.click(within(sheet).getByRole("button", { name: "blog gets plus 1 note. Show its text" }));
    expect(within(sheet).getByText(/Note pinned in Semper on 13 Nov: Answer in one paragraph\.\s+Check in/)).toBeTruthy();
    fireEvent.click(within(sheet).getByRole("button", { name: "Send to 7" }));
    await waitFor(() => expect(send).toHaveBeenCalledTimes(7));
    const blog = send.mock.calls.find((c) => c[0].botKey === "claude:demo-blog")![0];
    expect(blog.text).toBe("Note pinned in Semper on 13 Nov: Answer in one paragraph.\n\nCheck in");
    expect(blog.noteIds).toHaveLength(1);
    const triage = send.mock.calls.find((c) => c[0].botKey === "claude:demo-triage")![0];
    expect(triage.text).toBe("Check in");
  });

  it("is refused above 10 agents, and the line says how to go on", async () => {
    const base = demo();
    const data: SemperData = {
      ...base,
      async getSnapshot(req, opts) {
        const snap = await base.getSnapshot(req, opts);
        for (let i = 1; i <= 7; i++) {
          const botKey = `hermes:extra-${i}`;
          snap.bots.push(create(BotSchema, { botKey, provider: "hermes", name: `extra${i}`, receiptCompliance: -1 }));
          snap.everyone.push(create(GroupMemberSchema, { botKey, state: MemberState.READY }));
        }
        return snap;
      },
    };
    renderAt("/", data);
    const el = await box();
    fireEvent.change(el, { target: { value: "Check in" } });
    await chooseMode("Send to everyone");
    expect(screen.getByText("You have 14 agents. Semper sends to at most 10 at once. Pick 10, or pin a note.")).toBeTruthy();
    expect((screen.getByRole("button", { name: "Review the send to everyone" }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.keyDown(el, { key: "Enter" });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("keeps the mode when the menu closes with Escape or a click outside", async () => {
    renderAt("/", demo());
    await box();
    fireEvent.click(screen.getByRole("button", { name: "Mode: Ask Semper. Change mode" }));
    fireEvent.keyDown(screen.getByRole("menu", { name: "Mode" }), { key: "Escape" });
    expect(screen.queryByRole("menu")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Mode: Ask Semper. Change mode" }));
    fireEvent.mouseDown(document.body);
    expect(screen.queryByRole("menu")).toBeNull();
    expect(screen.getByRole("button", { name: "Mode: Ask Semper. Change mode" })).toBeTruthy();
  });

  it("is offered under an answer", async () => {
    renderAt("/", demo());
    const el = await box();
    fireEvent.change(el, { target: { value: "who is stuck?" } });
    fireEvent.keyDown(el, { key: "Enter" });
    fireEvent.click(await screen.findByRole("button", { name: "Send to everyone" }));
    expect(screen.getByText("Sends to all 7 agents after a review. 7 runs.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Mode: Send to everyone. Change mode" })).toBeTruthy();
  });
});
