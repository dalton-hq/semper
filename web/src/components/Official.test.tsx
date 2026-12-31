import { afterEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { App } from "../App";
import { demoData } from "../demo/snapshot";
import { SCOUT } from "../demo/official";
import {
  AskAction,
  BotSchema,
  GetProviderStatusResponseSchema,
  GetRunResponseSchema,
  GetSnapshotResponseSchema,
  MessageRole,
  MessageSchema,
  TimeSource,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { LIMITS_NOTE } from "../lib/official";
import { today } from "../test/build";

// Official mode in the app (DECISIONS 175): Grok Bot's agents report to
// Semper, every row of theirs is their own word, and what you write back
// waits in Semper or starts a run through the agent's routine.

const now = today(9, 4);
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);

function renderAt(path: string, data: SemperData, sendHoldMs?: number) {
  const history = createMemoryHistory({ initialEntries: [path] });
  return render(<App data={data} since={since} now={now} history={history} demo sendHoldMs={sendHoldMs} />);
}

/** Official mode as the demo has it: off until turned on. */
function notConnected(over: Partial<SemperData> = {}): SemperData {
  return {
    ...demoData(now),
    getProviderStatus: async () => create(GetProviderStatusResponseSchema, { providers: [] }),
    ...over,
  };
}

async function grokRow() {
  return screen.findByRole("listitem", { name: "Grok Bot" });
}

describe("official mode: scout's thread", () => {
  afterEach(() => window.localStorage.clear());

  it("labels each run reported, and says where a message to it goes", async () => {
    renderAt(`/agent/${SCOUT}`, demoData(now, { everyAsk: true }));
    expect(await screen.findByRole("heading", { level: 1, name: "scout" })).toBeTruthy();
    expect(await screen.findByText(/Read 14 release notes\. Two change how your agents sign in\./)).toBeTruthy();
    const runs = Array.from(document.querySelectorAll<HTMLElement>("section.run"));
    expect(runs.length).toBe(2);
    for (const run of runs) expect(within(run).getByText("reported")).toBeTruthy();
    // A report is said once: by the run's head, not again as a message under it (DECISIONS 331).
    await waitFor(() => expect(screen.queryByText("Reading the messages.")).toBeNull());
    for (const run of runs) {
      const said = run.querySelector(".run-summary > span")!.textContent!.trim();
      expect(run.textContent!.split(said)).toHaveLength(2);
    }
    expect(screen.queryByText("inferred")).toBeNull();
    expect(document.querySelector(".composer-hint")!.textContent).toMatch(/^Waits in Semper until scout checks in\. Enter to send\./);
  });

  it("shows what the agent wrote as text: no markdown, no links made from it", async () => {
    const demo = demoData(now, { everyAsk: true });
    const tricky = "**bold** <b>raw</b> [click](https://evil.example/steal)";
    const data: SemperData = {
      ...demo,
      async getRun(req, opts) {
        const res = await demo.getRun(req, opts);
        if (req.runId !== "demo-scout-1") return res;
        const extra = create(MessageSchema, { entryId: "rep_x", runId: "demo-scout-1", role: MessageRole.BOT, text: tricky, at: timestampFromDate(now), atSource: TimeSource.ENTRY });
        return create(GetRunResponseSchema, { ...res, messages: [...res.messages, extra] });
      },
    };
    renderAt(`/agent/${SCOUT}`, data);
    const shown = await screen.findByText(tricky);
    expect(shown.tagName).toBe("P");
    expect(document.querySelector('a[href="https://evil.example/steal"]')).toBeNull();
    expect(shown.querySelector("strong, b")).toBeNull();
  });

  it("says a held message waits in Semper, with Grok Bot's link to send it now when the share link is known", async () => {
    const demo = demoData(now, { everyAsk: true });
    const data: SemperData = {
      ...demo,
      async getSnapshot(req, opts) {
        const snap = await demo.getSnapshot(req, opts);
        return create(GetSnapshotResponseSchema, {
          ...snap,
          bots: snap.bots.map((b) => (b.botKey === SCOUT ? create(BotSchema, { ...b, appBotId: "bot_scout1" }) : b)),
        });
      },
      async getRun(req, opts) {
        const res = await demo.getRun(req, opts);
        if (req.runId !== "demo-scout-2") return res;
        const held = create(MessageSchema, {
          entryId: "n9:sent",
          runId: "demo-scout-2",
          role: MessageRole.USER,
          text: "Start with GitHub releases",
          at: timestampFromDate(now),
          atSource: TimeSource.SEEN,
          held: true,
        });
        return create(GetRunResponseSchema, { ...res, messages: [...res.messages, held] });
      },
    };
    renderAt(`/agent/${SCOUT}`, data);
    const line = (await screen.findByText("Waits in Semper until scout checks in.", { selector: ".msg-held, .msg-held *" })).closest(".msg-held")!;
    const link = within(line as HTMLElement).getByRole("link", { name: "Send it now in Grok Bot" });
    expect(link.getAttribute("href")).toBe("grokbot://app/v1/prompt?id=bot_scout1&text=Start%20with%20GitHub%20releases");
    // The top bar opens scout's chat with the same documented link, without text.
    expect(document.querySelector('a.topbar-open[href="grokbot://app/v1/prompt?id=bot_scout1"]')).toBeTruthy();
  });

  it("offers no link under an answer to an approval: its words alone say nothing of what for (DECISIONS 408)", async () => {
    const demo = demoData(now, { everyAsk: true });
    const data: SemperData = {
      ...demo,
      async getSnapshot(req, opts) {
        const snap = await demo.getSnapshot(req, opts);
        return create(GetSnapshotResponseSchema, {
          ...snap,
          bots: snap.bots.map((b) => (b.botKey === SCOUT ? create(BotSchema, { ...b, appBotId: "bot_scout1" }) : b)),
        });
      },
      async getRun(req, opts) {
        const res = await demo.getRun(req, opts);
        if (req.runId !== "demo-scout-2") return res;
        const yes = create(MessageSchema, {
          entryId: "n9:answer",
          runId: "demo-scout-2",
          role: MessageRole.USER,
          text: "Approved.",
          replyToEntryId: "apr_1",
          at: timestampFromDate(now),
          atSource: TimeSource.SEEN,
          held: true,
        });
        return create(GetRunResponseSchema, { ...res, messages: [...res.messages, yes] });
      },
    };
    renderAt(`/agent/${SCOUT}`, data);
    expect(await screen.findByText("Approved.")).toBeTruthy();
    expect(screen.getByText("Waits in Semper until scout checks in.", { selector: ".msg-held, .msg-held *" })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Send it now in Grok Bot" })).toBeNull();
  });

  it("says when a held message was handed over, once scout picked it up (DECISIONS 300)", async () => {
    const demo = demoData(now, { everyAsk: true });
    const handed = new Date(now.getTime() - 22 * 60_000);
    const data: SemperData = {
      ...demo,
      async getRun(req, opts) {
        const res = await demo.getRun(req, opts);
        if (req.runId !== "demo-scout-2") return res;
        const sent = create(MessageSchema, {
          entryId: "n9:sent",
          runId: "demo-scout-2",
          role: MessageRole.USER,
          text: "Start with GitHub releases",
          at: timestampFromDate(new Date(now.getTime() - 3_600_000)),
          atSource: TimeSource.SEEN,
          handedAt: timestampFromDate(handed),
        });
        return create(GetRunResponseSchema, { ...res, messages: [...res.messages, sent] });
      },
    };
    renderAt(`/agent/${SCOUT}`, data);
    const hh = String(handed.getHours()).padStart(2, "0");
    const mm = String(handed.getMinutes()).padStart(2, "0");
    const line = (await screen.findByText(`Handed over to scout at ${hh}:${mm}.`)).closest(".msg-held");
    expect(line).toBeTruthy();
    expect(screen.queryByText("Waits in Semper until scout checks in.", { selector: ".msg-held, .msg-held *" })).toBeNull();
  });

  it("says a pickup once: the line under your message, not a second note (DECISIONS 328)", async () => {
    const demo = demoData(now, { everyAsk: true });
    const at = timestampFromDate(new Date(now.getTime() - 22 * 60_000));
    const other = timestampFromDate(new Date(now.getTime() - 21 * 60_000));
    const data: SemperData = {
      ...demo,
      async getRun(req, opts) {
        const res = await demo.getRun(req, opts);
        if (req.runId !== "demo-scout-2") return res;
        const note = (entryId: string, when: typeof at, text: string) => create(MessageSchema, { entryId, runId: "demo-scout-2", role: MessageRole.SYSTEM, text, at: when });
        const sent = create(MessageSchema, { entryId: "n9:sent", runId: "demo-scout-2", role: MessageRole.USER, text: "Start with GitHub releases", at, atSource: TimeSource.SEEN, handedAt: at });
        return create(GetRunResponseSchema, {
          ...res,
          messages: [...res.messages, sent, note("ans_1", at, "Picked up 1 message from Semper."), note("ans_2", other, "Picked up 3 messages from Semper.")],
        });
      },
    };
    renderAt(`/agent/${SCOUT}`, data);
    await screen.findByText(/^Handed over to scout at /);
    expect(screen.queryByText(/Picked up 1 message from Semper/)).toBeNull();
    // Nothing on the page says what these three were: the note stays.
    expect(screen.getAllByText(/Picked up 3 messages from Semper/).length).toBeGreaterThan(0);
    // Semper itself took the message, so its time needs no word about where it came from.
    expect(screen.getByText("Start with GitHub releases").closest(".msg, [data-role], article, li, div")!.parentElement!.textContent).not.toContain("time Semper saw it");
  });

  it("answers scout's question: the answer waits in Semper, in the asking run", async () => {
    const data = demoData(now, { everyAsk: true, answerDeliverMs: 0 });
    const res = await data.answerAsk({ interruptId: "demo-int-scout-ask", action: AskAction.CHOOSE, values: ["Lobsters"], clientRequestId: "a1" });
    expect(res.status?.interruptId).toBe("demo-int-scout-ask");
    await waitFor(async () => {
      const run = await data.getRun({ runId: "demo-scout-2" });
      const held = run.messages.find((m) => m.role === MessageRole.USER);
      expect(held?.held).toBe(true);
      expect(held?.text).toBe("Lobsters");
      expect(held?.replyToEntryId).toBe("ask_demo_scout_1");
    });
    const snap = await data.getSnapshot({});
    expect(snap.interrupts.some((i) => i.id === "demo-int-scout-ask")).toBe(false);
    // A message to scout waits in Semper too.
    const sent = await data.sendPrompt({ botKey: SCOUT, text: "Also read Lobsters", clientRequestId: "s1" });
    expect(sent.state).toBeTruthy();
  });
});

describe("official mode: Settings, Connections", () => {
  afterEach(() => window.localStorage.clear());

  it("has one way to connect: Connect opens the guide, and nothing turns on by itself", async () => {
    const setUpOfficial = vi.fn();
    renderAt("/settings", notConnected({ setUpOfficial }));
    const row = await grokRow();
    expect(await within(row).findByText("Not connected")).toBeTruthy();
    expect(within(row).getByText("Your agents report to Semper through its tools, and your answers go back through each agent's own routine.")).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Connect" }));
    expect(await within(row).findByRole("region", { name: "Official mode setup" })).toBeTruthy();
    expect(setUpOfficial).not.toHaveBeenCalled();
  });

  it("says once what official mode cannot show", async () => {
    renderAt("/settings", notConnected());
    expect(await screen.findAllByText(LIMITS_NOTE)).toHaveLength(1);
  });

  it("walks through the guide: the key once, Tailscale, the connector, an agent and its routine, then a test", async () => {
    const setOfficialAgent = vi.fn();
    const demo = notConnected();
    const data: SemperData = {
      ...demo,
      async setOfficialAgent(req, opts) {
        setOfficialAgent(req);
        return demo.setOfficialAgent(req, opts);
      },
    };
    renderAt("/settings", data);
    const row = await grokRow();
    fireEvent.click(await within(row).findByRole("button", { name: "Connect" }));
    const guide = await within(row).findByRole("region", { name: "Official mode setup" });

    // 1. Turn on: the key, once.
    fireEvent.click(within(guide).getByRole("button", { name: "Turn on" }));
    expect(await within(guide).findByText("semper_mcp_demo_not_a_real_key")).toBeTruthy();
    fireEvent.click(within(guide).getByRole("button", { name: "Done, hide the key" }));
    expect(within(guide).queryByText("semper_mcp_demo_not_a_real_key")).toBeNull();
    expect(within(guide).getByText(/A key is set\./)).toBeTruthy();

    // 2. Tailscale: read on request only, and the exact command to run.
    expect(within(guide).getByText("tailscale serve --bg 7725")).toBeTruthy();
    const alternative = within(guide).getByText("Tailscale plugin unavailable?").closest("details")!;
    expect(alternative.open).toBe(false);
    expect(within(alternative).getByText(/public internet/)).toBeTruthy();
    expect(within(alternative).getByText("tailscale funnel --bg 7725")).toBeTruthy();
    expect(within(alternative).getByText("tailscale funnel --https=443 off")).toBeTruthy();
    expect(within(guide).getByText("Semper runs nothing for you: run this in Terminal.")).toBeTruthy();
    fireEvent.click(within(guide).getByRole("button", { name: "Look at Tailscale" }));
    expect(await within(guide).findByText("Tailscale is on and signed in, as demo-mac.tail0000.ts.net.")).toBeTruthy();
    // 3. The connector's address and header.
    expect(await within(guide).findByText("https://demo-mac.tail0000.ts.net/mcp")).toBeTruthy();
    expect(within(guide).getByText("Bearer <the key from step 1>")).toBeTruthy();
    // 4 and 5: the rule and the skill.
    expect(within(guide).getByText("Allow automatically when calling the Semper connector's tools.")).toBeTruthy();
    expect(within(guide).getByText("It tells your agents when to report, when to ask you, and when to ask for your approval first.")).toBeTruthy();
    expect(within(guide).getByText("Ask any agent to save it as a skill named Report to Semper. Every agent shares it. After an update, save it again.")).toBeTruthy();

    // 6. An agent, its line, and its routine; the key never shows again.
    expect(within(guide).getByText(/Each answer starts a run and uses some of your Grok Bot usage/)).toBeTruthy();
    fireEvent.change(within(guide).getByLabelText("An agent's Semper id, like blog"), { target: { value: "blog" } });
    fireEvent.click(within(guide).getByRole("button", { name: "Add agent" }));
    const agent = await within(guide).findByRole("listitem", { name: "blog" });
    expect(within(agent).getByText("Use the Report to Semper skill. Your Semper id is blog.")).toBeTruthy();
    expect(within(agent).getByText("Waits in Semper until blog checks in.")).toBeTruthy();
    const keyField = within(agent).getByLabelText("Its routine's key") as HTMLInputElement;
    expect(keyField.type).toBe("password");
    fireEvent.change(within(agent).getByLabelText("Its routine's webhook address (POST to)"), { target: { value: "https://evil.example/r/x" } });
    fireEvent.change(keyField, { target: { value: "rk_secret" } });
    fireEvent.click(within(agent).getByRole("button", { name: "Save" }));
    expect((await within(agent).findByRole("alert")).textContent).toMatch(/only to Grok Bot's own hosts/);
    expect(keyField.value).toBe("");
    fireEvent.change(within(agent).getByLabelText("Its routine's webhook address (POST to)"), { target: { value: "https://hooks.cursor.com/r/aut_1" } });
    fireEvent.change(keyField, { target: { value: "rk_secret" } });
    fireEvent.click(within(agent).getByRole("button", { name: "Save" }));
    expect(await within(guide).findByText("Answers go to its Semper inbox routine.")).toBeTruthy();
    expect(setOfficialAgent).toHaveBeenLastCalledWith({ key: "blog", webhookUrl: "https://hooks.cursor.com/r/aut_1", webhookKey: "rk_secret", shareLink: undefined });
    expect(document.body.textContent).not.toContain("rk_secret");

    // 7. Test it: waits for the first check-in after the click.
    fireEvent.click(within(guide).getByRole("button", { name: "Test it" }));
    expect(within(guide).getByText("Waiting for the first check-in...")).toBeTruthy();
  });

  it("says official mode is on, and how many agents report", async () => {
    renderAt("/settings", { ...demoData(now, { everyAsk: true }), getProviderStatus: async () => create(GetProviderStatusResponseSchema, { providers: [] }) });
    const row = await grokRow();
    expect(await within(row).findByText("Official mode")).toBeTruthy();
    expect(within(row).getByText("1 agent reports to Semper.")).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Open the guide" }));
    expect(await within(row).findByRole("region", { name: "Official mode setup" })).toBeTruthy();
  });
});

describe("reportedAsk", () => {
  it("takes a reply to an agent's open question as its answer, and nothing else", async () => {
    const { reportedAsk } = await import("../routes/agent.$botKey");
    const snap = await demoData(now, { everyAsk: true }).getSnapshot({});
    const ints = snap.interrupts.filter((i) => i.botKey === SCOUT);
    expect(reportedAsk("grokbot-official", ints, "ask_demo_scout_1")?.id).toBe("demo-int-scout-ask");
    expect(reportedAsk("grokbot-official", ints, undefined)).toBeUndefined();
    expect(reportedAsk("grokbot-official", ints, "other")).toBeUndefined();
    expect(reportedAsk("hermes", ints, "ask_demo_scout_1")).toBeUndefined();
    expect(reportedAsk("grokbot-official", ints, "ask_demo_scout_1", { noteIds: ["note_1"] })).toBeUndefined();
  });
});
