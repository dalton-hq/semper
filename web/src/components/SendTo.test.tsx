// "Send to…" (DECISIONS 210): words from one agent go to another's box as a
// quote that says where it came from, nothing is sent until the person
// presses Send there, and both threads show the hand-off.
import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import {
  HandedOffSchema,
  HandoffKind,
  HandoffSchema,
  MessageRole,
  MessageSchema,
  SendPromptResponseSchema,
  SendState,
  type GetRunResponse,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { addCitation, clearAllCitations, getCitations } from "../lib/citations";
import { sourceCitation } from "../lib/sendTo";
import { clearDrafts, getDraft } from "../lib/drafts";
import { clearReplies } from "../lib/replies";
import { takePicks } from "../lib/launcher";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
const BLOG = "claude:demo-blog";
const TRIAGE = "claude:demo-triage";

afterEach(() => {
  clearReplies();
  clearAllCitations();
  clearDrafts();
  takePicks();
  vi.useRealTimers();
});

function renderAt(path: string, data: SemperData = demoData(now, { everyAsk: true })) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return { history, ...render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={0} />) };
}

function accepted() {
  return vi.fn().mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.ACCEPTED }));
}

async function message(words: string): Promise<HTMLElement> {
  const el = await screen.findByText(words, { selector: ".prose p" });
  return el.closest(".msg") as HTMLElement;
}

async function openSendTo(words: string): Promise<HTMLElement> {
  const msg = await message(words);
  fireEvent.click(within(msg).getByRole("button", { name: "More" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "Send to…" }));
  return screen.getByRole("dialog", { name: "Send to…" });
}

function pick(dialog: HTMLElement, query: string) {
  const search = within(dialog).getByRole("combobox", { name: "Find an agent" });
  fireEvent.change(search, { target: { value: query } });
  fireEvent.keyDown(search, { key: "Enter" });
}

describe("Send to…", () => {
  it("opens the other agent's box with the words quoted and where they came from, and sends nothing", async () => {
    const sendPrompt = accepted();
    const { history } = renderAt(`/agent/${BLOG}`, { ...demoData(now, { everyAsk: true }), sendPrompt });
    const dialog = await openSendTo("Opened the pull request.");
    expect(within(dialog).getByText(/^From blog in Claude, /)).toBeTruthy();
    // The agent the words came from is not offered.
    fireEvent.change(within(dialog).getByRole("combobox", { name: "Find an agent" }), { target: { value: "blog" } });
    const self = within(dialog).getAllByRole("option").find((o) => o.textContent?.includes("blog"));
    expect(self?.getAttribute("aria-disabled")).toBe("true");
    expect(self?.textContent).toContain("Where it came from");

    pick(dialog, "triage");
    expect(within(dialog).getByText("Opens triage's box with this quoted. Nothing is sent until you press Send there.")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Open triage" }));

    await waitFor(() => expect(decodeURIComponent(history.location.pathname)).toBe(`/agent/${TRIAGE}`));
    const cites = getCitations(TRIAGE);
    expect(cites).toHaveLength(1);
    expect(cites[0]?.text).toBe("Opened the pull request.");
    expect(cites[0]?.from).toMatchObject({ botKey: BLOG, kind: "message" });
    expect(await screen.findByRole("button", { name: /^Show where it came from: From blog in Claude/ })).toBeTruthy();
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("sends the quote with the person's words and Enter, and the daemon keeps where it came from", async () => {
    const sendPrompt = accepted();
    const at = new Date(now.getTime() - 3_600_000);
    addCitation(
      TRIAGE,
      sourceCitation({ kind: "message", botKey: BLOG, botName: "blog", provider: "claude", runId: "run-blog", entryId: "e9", at, text: "Opened the pull request." }, now),
    );
    renderAt(`/agent/${TRIAGE}`, { ...demoData(now, { everyAsk: true }), sendPrompt });
    const box = await screen.findByRole("textbox", { name: "Message triage" });
    fireEvent.change(box, { target: { value: "Can you review it?" } });
    fireEvent.keyDown(box, { key: "Enter" });
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledTimes(1));
    const req = sendPrompt.mock.calls[0]![0] as { botKey: string; text: string; handoffs: { botKey: string; kind: HandoffKind; entryId: string }[] };
    expect(req.botKey).toBe(TRIAGE);
    // triage's pinned note goes above it, as with any message to triage.
    expect(req.text).toMatch(/\n\nFrom blog in Claude, .*:\n> Opened the pull request\.\n\nCan you review it\?$/);
    expect(req.handoffs).toHaveLength(1);
    expect(req.handoffs[0]).toMatchObject({ botKey: BLOG, kind: HandoffKind.MESSAGE, runId: "run-blog", entryId: "e9" });
  });

  it("several agents: New chat opens with them picked and the words quoted", async () => {
    const { history } = renderAt(`/agent/${BLOG}`);
    const dialog = await openSendTo("Opened the pull request.");
    pick(dialog, "triage");
    pick(dialog, "research");
    fireEvent.click(within(dialog).getByRole("button", { name: "Open New chat with 2 agents" }));
    await waitFor(() => expect(history.location.pathname).toBe("/new"));
    expect(getCitations("launcher")[0]?.from?.botKey).toBe(BLOG);
    expect(await screen.findByRole("button", { name: "Remove triage" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Remove research" })).toBeTruthy();
  });

  it("Cancel and Escape close it, and nothing moves", async () => {
    const { history } = renderAt(`/agent/${BLOG}`);
    let dialog = await openSendTo("Opened the pull request.");
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    dialog = await openSendTo("Opened the pull request.");
    fireEvent.keyDown(within(dialog).getByRole("combobox", { name: "Find an agent" }), { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(decodeURIComponent(history.location.pathname)).toBe(`/agent/${BLOG}`);
    expect(getCitations(TRIAGE)).toHaveLength(0);
  });

  it("the source says where its words went, and the message that took them says where they came from", async () => {
    const base = demoData(now, { everyAsk: true });
    let blogRun = "";
    let entry = "";
    const data: SemperData = {
      ...base,
      async getRun(req, opts) {
        const r: GetRunResponse = await base.getRun(req, opts);
        const first = r.messages.find((m) => m.text === "Opened the pull request.");
        if (first) {
          blogRun = req.runId ?? "";
          entry = first.entryId;
          r.handedOff = [
            create(HandedOffSchema, {
              from: create(HandoffSchema, { botKey: BLOG, runId: blogRun, entryId: entry, kind: HandoffKind.MESSAGE }),
              toBotKey: TRIAGE,
              state: SendState.ACCEPTED,
              at: timestampFromDate(now),
            }),
          ];
        }
        return r;
      },
    };
    renderAt(`/agent/${BLOG}`, data);
    const msg = await message("Opened the pull request.");
    await waitFor(() => expect(within(msg).getByText(/^Sent to/).textContent).toBe("Sent to triage"));
    expect(within(msg).getByRole("link", { name: "triage" })).toBeTruthy();

    // On triage's side, a message that carries the hand-off names where it came from.
    const triageData: SemperData = {
      ...base,
      async getRun(req, opts) {
        const r = await base.getRun(req, opts);
        r.messages.push(
          create(MessageSchema, {
            entryId: "handed-1",
            role: MessageRole.USER,
            text: "From blog in Claude, 09:00:\n> Opened the pull request.\n\nCan you review it?",
            at: timestampFromDate(now),
            handoffs: [create(HandoffSchema, { botKey: BLOG, runId: "run-blog", kind: HandoffKind.MESSAGE })],
          }),
        );
        return r;
      },
    };
    clearAllCitations();
    renderAt(`/agent/${TRIAGE}`, triageData);
    const handed = await screen.findAllByText(/^Handed over from/);
    expect(handed[0]!.closest(".msg-handed")?.textContent).toBe("Handed over from blog");
  });

  it("hands over an Inbox item from its card", async () => {
    renderAt("/");
    const buttons = await screen.findAllByRole("button", { name: "Send to…" });
    fireEvent.click(buttons[0]!);
    const dialog = screen.getByRole("dialog", { name: "Send to…" });
    expect(within(dialog).getByText(/^From .+ in .+, /)).toBeTruthy();
    expect(dialog.querySelector(".sendto-words")?.textContent).not.toBe("");
  });

  it("records no hand-off when the words go back to the agent they came from", async () => {
    const sendPrompt = accepted();
    renderAt(`/agent/${BLOG}`, { ...demoData(now, { everyAsk: true }), sendPrompt });
    addCitation(BLOG, sourceCitation({ kind: "message", botKey: BLOG, botName: "blog", provider: "claude", runId: "r1", entryId: "e1", text: "Done" }, now));
    const box = await screen.findByRole("textbox", { name: "Message blog" });
    fireEvent.change(box, { target: { value: "Again?" } });
    fireEvent.keyDown(box, { key: "Enter" });
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledTimes(1));
    expect((sendPrompt.mock.calls[0]![0] as { handoffs: unknown[] }).handoffs).toEqual([]);
  });
});

describe("Send back (DECISIONS 308)", () => {
  const RUN = "demo-triage-15";
  const REPORT = "Checked alerts, nothing new";

  /** triage's last run worked from blog's words; `sent`: its report went back already. */
  function handed(sent = false) {
    const base = demoData(now);
    const sendPrompt = accepted();
    const data: SemperData = {
      ...base,
      sendPrompt,
      async getRun(req, opts) {
        const r = await base.getRun(req, opts);
        if (req.runId !== RUN) return r;
        r.messages.unshift(
          create(MessageSchema, {
            entryId: "handed-1",
            role: MessageRole.USER,
            text: "Check the alerts.\n\nFrom blog in Claude, 07:00.",
            at: timestampFromDate(now),
            handoffs: [create(HandoffSchema, { botKey: BLOG, runId: "run-blog", kind: HandoffKind.MESSAGE })],
          }),
        );
        if (sent) {
          r.handedOff = [
            create(HandedOffSchema, { from: create(HandoffSchema, { botKey: TRIAGE, runId: RUN, kind: HandoffKind.RUN }), toBotKey: BLOG, state: SendState.HELD, at: timestampFromDate(now) }),
          ];
        }
        return r;
      },
    };
    return { data, sendPrompt };
  }

  function show(data: SemperData, holdMs: number) {
    const history = createMemoryHistory({ initialEntries: [`/agent/${TRIAGE}`] });
    return render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={holdMs} />);
  }

  it("sends a run's report to the agent whose words it worked from, in one click", async () => {
    const { data, sendPrompt } = handed();
    show(data, 0);
    fireEvent.click(await screen.findByRole("button", { name: "Send back to blog" }));
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledTimes(1));
    const sent = sendPrompt.mock.calls[0]![0] as { botKey: string; text: string; handoffs: unknown[] };
    expect(sent.botKey).toBe(BLOG);
    expect(sent.text).toMatch(/^Checked alerts, nothing new\n\nFrom triage in Claude, .*\.$/);
    expect(sent.handoffs).toEqual([expect.objectContaining({ botKey: TRIAGE, runId: RUN, kind: HandoffKind.RUN })]);
  });

  it("holds it for the Undo window, and Undo sends nothing and leaves blog's box empty", async () => {
    const { data, sendPrompt } = handed();
    show(data, 5_000);
    fireEvent.click(await screen.findByRole("button", { name: "Send back to blog" }));
    const hold = await screen.findByText(/^Sending back to blog in \d s/);
    fireEvent.click(within(hold).getByRole("button", { name: "Undo" }));
    expect(await screen.findByRole("button", { name: "Send back to blog" })).toBeTruthy();
    expect(sendPrompt).not.toHaveBeenCalled();
    expect(getCitations(BLOG)).toEqual([]);
    expect(getDraft(BLOG)).toBe("");
  });

  it("is gone once the report went back, and the run says so", async () => {
    show(handed(true).data, 0);
    expect((await screen.findByText(/^Sent its report to/)).textContent).toBe("Sent its report to blog");
    expect(screen.queryByRole("button", { name: /^Send back/ })).toBeNull();
  });

  it("says why when it was refused, and lets you try again", async () => {
    const { data, sendPrompt } = handed();
    sendPrompt.mockResolvedValue(create(SendPromptResponseSchema, { nonce: "n", state: SendState.REJECTED, error: "blog is full." }));
    show(data, 0);
    fireEvent.click(await screen.findByRole("button", { name: "Send back to blog" }));
    expect((await screen.findByRole("alert")).textContent).toContain("Not sent back: blog is full.");
    fireEvent.click(screen.getByRole("button", { name: "Send back to blog" }));
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledTimes(2));
  });

  it("is not on a run nobody handed over", async () => {
    show(demoData(now), 0);
    expect((await screen.findAllByText(REPORT)).length).toBeGreaterThan(0);
    expect(screen.queryByRole("button", { name: /^Send back/ })).toBeNull();
  });
});
