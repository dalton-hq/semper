import { describe, expect, it, vi } from "vitest";
import { durationFromMs, timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { ConnectError } from "@connectrpc/connect";
import { ActionState, AskAction, BotHealth, InterruptKind, InterruptState, MessageRole, RunSource, RunState, RunTrigger, SendState } from "../gen/semper/v1/semper_pb";
import { demoData } from "./snapshot";
import { waiting } from "../lib/interrupts";
import { today } from "../test/build";

const now = today(9, 4);
const since = new Date(now.getTime() - 12 * 3_600_000);

describe("demo data", () => {
  it("has the seven made-up agents of the mock's demo night", async () => {
    const snap = await demoData(now).getSnapshot({ since: timestampFromDate(since) });
    expect(snap.bots.map((b) => b.name).sort()).toEqual(["blog", "inbox", "muninn", "research", "social", "standup", "triage"]);
    expect(snap.providers[0]?.provider).toBe("hermes");
  });

  it("waits on two asks, a missed deadline and a blocked question, in that order", async () => {
    const snap = await demoData(now).getSnapshot({ since: timestampFromDate(since) });
    const rows = waiting(snap).map((i) => [snap.bots.find((b) => b.botKey === i.botKey)?.name, i.kind]);
    expect(rows).toEqual([
      ["standup", InterruptKind.APPROVAL],
      ["social", InterruptKind.APPROVAL],
      ["standup", InterruptKind.MISSED_DUTY],
      ["muninn", InterruptKind.QUESTION],
    ]);
  });

  it("has runs with and without reports, one failure, and one agent at work", async () => {
    const snap = await demoData(now).getSnapshot({ since: timestampFromDate(since) });
    const runs = [...snap.recentRuns, ...snap.openRuns];
    expect(runs.some((r) => r.source === RunSource.RECEIPT)).toBe(true);
    expect(runs.some((r) => r.source === RunSource.INFERRED)).toBe(true);
    expect(runs.filter((r) => r.state === RunState.FAILED)).toHaveLength(1);
    expect(snap.openRuns.filter((r) => r.state === RunState.RUNNING)).toHaveLength(1);
  });

  it("only returns closed runs active after since", async () => {
    const data = demoData(now);
    const all = await data.getSnapshot({ since: timestampFromDate(new Date(now.getTime() - 7 * 24 * 3_600_000)) });
    const recent = await data.getSnapshot({ since: timestampFromDate(new Date(now.getTime() - 3_600_000)) });
    expect(recent.recentRuns.length).toBeLessThan(all.recentRuns.length);
    expect(recent.openRuns.length).toBe(all.openRuns.length);
  });

  it("serves every run's messages, and lists an agent's runs newest first", async () => {
    const data = demoData(now);
    const snap = await data.getSnapshot({});
    for (const r of [...snap.recentRuns, ...snap.openRuns]) {
      const got = await data.getRun({ runId: r.id });
      expect(got.run?.id).toBe(r.id);
      expect(got.messages.length).toBe(r.messageCount);
    }
    const list = await data.listRuns({ botKey: "claude:demo-blog" });
    expect(list.runs.map((r) => r.summary)).toEqual([
      "Drafted a post on OOMKilled triage and opened a PR",
      "Scheduled the OOMKilled post for 10:00",
    ]);
    await expect(data.getRun({ runId: "nope" })).rejects.toThrow(/not found/);
  });
});

describe("demo sends", () => {
  const fast = { acceptDelayMs: 1, replyDelayMs: 5, clock: () => new Date(now.getTime() + 60_000) };

  // Polls instead of sleeping a fixed time, so a busy machine does not fail these.
  const eventually = (check: () => Promise<void>) => vi.waitFor(check, { timeout: 5_000, interval: 10 });

  it("queues a message, then records it and a scripted reply that closes the run", async () => {
    const data = demoData(now, fast);
    const res = await data.sendPrompt({ botKey: "claude:demo-blog", text: "Write the release notes", clientRequestId: "c1" });
    expect(res.state).toBe(SendState.QUEUED);
    expect(res.nonce).not.toBe("");
    await eventually(async () => {
      const runs = await data.listRuns({ botKey: "claude:demo-blog" });
      const run = runs.runs[0]!;
      expect(run.trigger).toBe(RunTrigger.SEMPER);
      expect(run.state).toBe(RunState.SUCCEEDED);
      expect(run.source).toBe(RunSource.RECEIPT);
      const got = await data.getRun({ runId: run.id });
      expect(got.messages.map((m) => [m.role, m.text])).toEqual([
        [MessageRole.USER, "Write the release notes"],
        [MessageRole.BOT, "On it. I will open a pull request when the draft is ready."],
      ]);
    });
  });

  it("keeps sends made together as one batch, with the run each landed in, and at most ten per batch", async () => {
    const data = demoData(now, fast);
    await data.sendPrompt({ botKey: "claude:demo-blog", text: "Check in", clientRequestId: "c1", batchId: "b-1" });
    await data.sendPrompt({ botKey: "claude:demo-triage", text: "Check in", clientRequestId: "c2", batchId: "b-1" });
    await eventually(async () => {
      const { batches } = await data.listBatches({ batchId: "b-1" });
      expect(batches).toHaveLength(1);
      expect(batches[0]!.text).toBe("Check in");
      expect(batches[0]!.sends.map((s) => [s.botKey, s.clientRequestId, s.state])).toEqual([
        ["claude:demo-blog", "c1", SendState.ACCEPTED],
        ["claude:demo-triage", "c2", SendState.ACCEPTED],
      ]);
      expect(batches[0]!.sends.every((s) => s.runId !== "")).toBe(true);
    });
    for (let i = 3; i <= 10; i++) await data.sendPrompt({ botKey: "claude:demo-blog", text: "Check in", clientRequestId: `c${i}`, batchId: "b-1" });
    await expect(data.sendPrompt({ botKey: "claude:demo-blog", text: "Check in", clientRequestId: "c11", batchId: "b-1" })).rejects.toThrow(
      "Semper sends to at most 10 agents at once.",
    );
    expect((await data.listBatches({})).batches.map((b) => b.id)).toEqual(["b-1"]);
  });

  it("answers the question a blocked run asked, so it leaves the Inbox", async () => {
    const data = demoData(now, fast);
    await data.sendPrompt({ botKey: "hermes:demo-muninn", text: "Yes, merge them", clientRequestId: "c2" });
    await eventually(async () => {
      const snap = await data.getSnapshot({});
      expect(waiting(snap).map((i) => i.id)).not.toContain("demo-int-muninn-question");
      const got = await data.getRun({ runId: "demo-muninn-9" });
      expect(got.messages.at(-2)?.text).toBe("Yes, merge them");
      expect(snap.bots.find((b) => b.name === "muninn")?.health).toBe(BotHealth.IDLE);
    });
  });

  it("keeps an ask open when you only write to the agent", async () => {
    const data = demoData(now, fast);
    await data.sendPrompt({ botKey: "hermes:demo-social", text: "Looks good", clientRequestId: "c3" });
    // Wait for the scripted reply, then check the ask is still open.
    await eventually(async () => {
      const got = await data.getRun({ runId: "demo-social-1" });
      expect(got.messages.at(-1)?.role).toBe(MessageRole.BOT);
      expect(got.messages.some((m) => m.text === "Looks good")).toBe(true);
    });
    const got = await data.getRun({ runId: "demo-social-1" });
    expect(got.run?.state).toBe(RunState.WAITING_HUMAN);
    const snap = await data.getSnapshot({});
    expect(waiting(snap).some((i) => i.id === "demo-int-social-ask")).toBe(true);
  });

  it("returns the first answer for a request id it has seen, and refuses bad sends", async () => {
    const data = demoData(now, fast);
    const a = await data.sendPrompt({ botKey: "claude:demo-blog", text: "Once", clientRequestId: "same" });
    const b = await data.sendPrompt({ botKey: "claude:demo-blog", text: "Once", clientRequestId: "same" });
    expect(b).toBe(a);
    expect((await data.sendPrompt({ botKey: "hermes:nobody", text: "Hi", clientRequestId: "x1" })).state).toBe(SendState.REJECTED);
    expect((await data.sendPrompt({ botKey: "claude:demo-blog", text: "  ", clientRequestId: "x2" })).state).toBe(SendState.REJECTED);
    await eventually(async () => {
      const runs = await data.listRuns({ botKey: "claude:demo-blog" });
      expect(runs.runs.filter((r) => r.trigger === RunTrigger.SEMPER)).toHaveLength(1);
    });
  });

  it("tells watchers each step, after the seq they asked from", async () => {
    const data = demoData(now, fast);
    const snap = await data.getSnapshot({});
    const ctrl = new AbortController();
    const seen: string[] = [];
    const done = (async () => {
      for await (const ev of data.watchEvents({ afterSeq: snap.seq }, { signal: ctrl.signal })) {
        if (ev.heartbeat) continue;
        expect(ev.seq > snap.seq).toBe(true);
        seen.push(ev.type);
        if (ev.type === "send.accepted") expect(ev.entity.case === "send" && ev.entity.value.clientRequestId).toBe("c4");
      }
    })();
    await data.sendPrompt({ botKey: "claude:demo-blog", text: "Hello", clientRequestId: "c4" });
    await eventually(async () => {
      expect(seen.filter((t) => t === "run.updated").length).toBeGreaterThanOrEqual(2);
    });
    ctrl.abort();
    await done;
    expect(seen[0]).toBe("send.accepted");
    expect(seen).toContain("message.recorded");
    expect(seen).toContain("run.updated");
    expect(seen).toContain("bot.updated");
  });
});

describe("demo answers", () => {
  const fast = { answerDeliverMs: 5, answerConfirmMs: 5, replyDelayMs: 5, clock: () => new Date(now.getTime() + 60_000) };
  const eventually = (check: () => Promise<void>) => vi.waitFor(check, { timeout: 5_000, interval: 10 });

  it("carries social's choice with its options and what Semper can do, and standup's approval that waits in its own app", async () => {
    const snap = await demoData(now).getSnapshot({});
    const social = snap.interrupts.find((i) => i.id === "demo-int-social-ask")!;
    expect(social.ask?.options.map((o) => [o.label, o.value, o.primary])).toEqual([
      ["Approve", "Approve", false],
      ["Not now", "Not now", false],
    ]);
    expect(social.ask?.actions).toEqual([AskAction.CHOOSE, AskAction.SKIP, AskAction.CUSTOM]);
    const standup = snap.interrupts.find((i) => i.id === "demo-int-standup-ask")!;
    expect(standup.ask?.actions).toEqual([AskAction.CUSTOM]);
    expect(standup.ask?.details.map((d) => [d.key, d.value])).toEqual([["in_app", "yes"]]);
    const run = await demoData(now).getRun({ runId: "demo-social-1" });
    expect(run.messages.find((m) => m.ask)?.ask?.entryId).toBe(social.ask?.entryId);
  });

  it("answers a choice: queued, delivered, then the ask shows the answer and leaves the Inbox, with an event at each step", async () => {
    const data = demoData(now, fast);
    const snap = await data.getSnapshot({});
    const ask = snap.interrupts.find((i) => i.id === "demo-int-social-ask")!.ask!;
    const ctrl = new AbortController();
    const seen: string[] = [];
    const watching = (async () => {
      for await (const ev of data.watchEvents({ afterSeq: snap.seq }, { signal: ctrl.signal })) {
        if (!ev.heartbeat) seen.push(ev.type);
      }
    })();
    const res = await data.answerAsk({ interruptId: "demo-int-social-ask", entryHash: ask.entryHash, action: AskAction.CHOOSE, values: ["Approve"], clientRequestId: "a1" });
    expect(res.status?.state).toBe(ActionState.QUEUED);
    expect(res.interrupt?.state).toBe(InterruptState.RESOLVING);
    // The same request id twice is one answer.
    expect(await data.answerAsk({ interruptId: "demo-int-social-ask", action: AskAction.CHOOSE, values: ["Approve"], clientRequestId: "a1" })).toBe(res);
    await eventually(async () => {
      const after = await data.getSnapshot({});
      expect(waiting(after).map((i) => i.id)).not.toContain("demo-int-social-ask");
      const run = await data.getRun({ runId: "demo-social-1" });
      expect(run.messages.find((m) => m.ask)?.ask?.answeredValue).toBe("Approve");
      expect(run.run?.state).toBe(RunState.SUCCEEDED);
    });
    ctrl.abort();
    await watching;
    expect(seen.filter((t) => t.startsWith("action."))).toEqual(["action.requested", "action.delivered"]);
    expect(seen).toContain("interrupt.resolved");
  });

  it("skips a choice, which clears it", async () => {
    const data = demoData(now, fast);
    await data.answerAsk({ interruptId: "demo-int-social-ask", action: AskAction.SKIP, clientRequestId: "a2" });
    await eventually(async () => {
      const after = await data.getSnapshot({});
      expect(waiting(after).map((i) => i.id)).not.toContain("demo-int-social-ask");
      const run = await data.getRun({ runId: "demo-social-1" });
      expect(run.messages.find((m) => m.ask)?.ask?.skipped).toBe(true);
    });
  });

  it("refuses what Semper cannot do, a value that is not an option, a stale ask, and a second answer in flight", async () => {
    const data = demoData(now, fast);
    const refused = (p: Promise<unknown>) => p.then(() => "", (e: unknown) => (e instanceof ConnectError ? e.rawMessage : "?"));
    expect(await refused(data.answerAsk({ interruptId: "demo-int-standup-ask", action: AskAction.CHOOSE, values: ["x"], clientRequestId: "b1" }))).not.toBe("");
    expect(await refused(data.answerAsk({ interruptId: "demo-int-social-ask", action: AskAction.CHOOSE, values: ["Maybe"], clientRequestId: "b2" }))).toBe("Pick one of the options");
    expect(await refused(data.answerAsk({ interruptId: "demo-int-social-ask", entryHash: "old", action: AskAction.SKIP, clientRequestId: "b3" }))).toBe(
      "The ask changed since you saw it",
    );
    await data.answerAsk({ interruptId: "demo-int-social-ask", action: AskAction.SKIP, clientRequestId: "b4" });
    expect(await refused(data.answerAsk({ interruptId: "demo-int-social-ask", action: AskAction.SKIP, clientRequestId: "b5" }))).toBe("An answer is already on its way");
  });
});

describe("demo Not now and Dismiss", () => {
  const clock = () => new Date(now.getTime() + 60_000);
  const refused = (p: Promise<unknown>) => p.then(() => "", (e: unknown) => (e instanceof ConnectError ? e.rawMessage : "?"));

  it("snoozes an item for its time, then brings it back, with an event each time", async () => {
    vi.useFakeTimers();
    try {
      const data = demoData(now, { clock });
      const before = await data.getSnapshot({});
      const res = await data.snoozeInterrupt({ interruptId: "demo-int-muninn-question", duration: durationFromMs(3_600_000) });
      expect(res.interrupt?.state).toBe(InterruptState.SNOOZED);
      expect(res.interrupt?.snoozedUntil && timestampDate(res.interrupt.snoozedUntil).getTime()).toBe(clock().getTime() + 3_600_000);
      let snap = await data.getSnapshot({});
      expect(waiting(snap).map((i) => i.id)).not.toContain("demo-int-muninn-question");
      expect(snap.interrupts.find((i) => i.id === "demo-int-muninn-question")?.state).toBe(InterruptState.SNOOZED);
      expect(snap.bots.find((b) => b.name === "muninn")?.health).not.toBe(BotHealth.NEEDS_YOU);
      expect(snap.seq).toBeGreaterThan(before.seq);

      await vi.advanceTimersByTimeAsync(3_600_000);
      snap = await data.getSnapshot({});
      expect(waiting(snap).map((i) => i.id)).toContain("demo-int-muninn-question");
      expect(snap.bots.find((b) => b.name === "muninn")?.health).toBe(BotHealth.NEEDS_YOU);
    } finally {
      vi.useRealTimers();
    }
  });

  it("dismisses an item, and marks a missed deadline as done", async () => {
    const data = demoData(now, { clock });
    const res = await data.dismissInterrupt({ interruptId: "demo-int-standup-ask" });
    expect(res.interrupt).toMatchObject({ state: InterruptState.DISMISSED, resolution: "dismissed" });
    const done = await data.dismissInterrupt({ interruptId: "demo-int-standup-missed", markDutyMet: true });
    expect(done.interrupt?.resolution).toBe("marked_met");
    const snap = await data.getSnapshot({});
    expect(snap.interrupts.map((i) => i.id)).not.toContain("demo-int-standup-ask");
    expect(snap.interrupts.map((i) => i.id)).not.toContain("demo-int-standup-missed");
  });

  it("refuses what the daemon refuses", async () => {
    const data = demoData(now, { clock });
    expect(await refused(data.snoozeInterrupt({ interruptId: "nope" }))).toBe("Nothing waits with that id");
    expect(await refused(data.snoozeInterrupt({ interruptId: "demo-int-social-ask", duration: durationFromMs(60_000) }))).toBe("Snooze for 5 minutes to 7 days");
    expect(await refused(data.dismissInterrupt({ interruptId: "demo-int-social-ask", markDutyMet: true }))).toBe("Only a missed deadline can be marked as done");
    await data.dismissInterrupt({ interruptId: "demo-int-social-ask" });
    expect(await refused(data.dismissInterrupt({ interruptId: "demo-int-social-ask" }))).toBe("This no longer waits for you");
  });
});

describe("demo Ask Semper", () => {
  it("answers from the demo night like the daemon, and sends nothing", async () => {
    const data = demoData(now);
    const sendPrompt = vi.spyOn(data, "sendPrompt");
    const stuck = (await data.askSemper({ text: "who is stuck?" })).answer!;
    expect(stuck.title).toBe("Stuck now");
    expect(stuck.rows.map((r) => r.botKey)).toEqual(["claude-duet:standup", "hermes:demo-social", "hermes:demo-muninn"]);
    expect(stuck.coverage).toMatch(/^From 7 agents\. .*Hermes read 4 s ago\./);
    const needs = (await data.askSemper({ text: "what needs me?" })).answer!;
    expect(needs.rows).toHaveLength(4);
    expect(needs.rows[0]!.text).toBe("Waits for you: May I post the team notes in #team?");
    const blog = (await data.askSemper({ text: "what did blog do today" })).answer!;
    expect(blog.kind).toBe("agent");
    expect(blog.title).toBe("blog, today");
    expect(blog.rows[0]?.text).toBe("Drafted a post on OOMKilled triage and opened a PR");
    const made = (await data.askSemper({ text: "what did agents ship today?" })).answer!;
    expect(made.rows.some((r) => r.url === "https://github.com/example/site/pull/142")).toBe(true);
    const joke = (await data.askSemper({ text: "tell me a joke" })).answer!;
    expect(joke.understood).toBe(false);
    expect(sendPrompt).not.toHaveBeenCalled();
  });
});

describe("demo deadlines", () => {
  const blog = {
    id: "post-reviewed",
    botKey: "claude:demo-blog",
    name: "Post reviewed",
    schedule: "0 17 * * 5",
    timeZone: "Europe/London",
  };

  it("adds, lists and deletes a deadline, telling the watchers each time", async () => {
    const data = demoData(now);
    const events: string[] = [];
    const ctrl = new AbortController();
    void (async () => {
      for await (const ev of data.watchEvents({ afterSeq: 0n }, { signal: ctrl.signal })) if (ev.type) events.push(ev.type);
    })();
    const saved = await data.upsertDuty({ duty: blog, createOnly: true });
    expect(saved.duty?.nextDue).toHaveLength(5);
    expect(saved.duty?.grace?.seconds).toBe(900n);
    expect((await data.listDuties({})).duties.map((d) => d.id)).toContain("post-reviewed");
    await data.deleteDuty({ dutyId: "post-reviewed" });
    expect((await data.listDuties({})).duties.map((d) => d.id)).not.toContain("post-reviewed");
    await new Promise((r) => setTimeout(r, 0));
    ctrl.abort();
    expect(events).toEqual(expect.arrayContaining(["duty.defined", "duty.removed"]));
  });

  it("refuses like the daemon, in one sentence", async () => {
    const data = demoData(now);
    const refused = async (duty: Partial<typeof blog>, createOnly = true) => {
      try {
        await data.upsertDuty({ duty: { ...blog, ...duty }, createOnly });
        return "";
      } catch (e) {
        return ConnectError.from(e).rawMessage;
      }
    };
    expect(await refused({ id: "blog-daily" })).toBe("A deadline with the id blog-daily exists already: pick another id.");
    expect(await refused({ id: "standup-notes" }, false)).toBe("The id standup-notes belongs to a deadline of another agent: pick another id.");
    expect(await refused({ id: "null" })).toBe('"null" cannot be a deadline id: pick another.');
    expect(await refused({ schedule: "0 25 * * *" })).toBe('The hour "25" is out of range: use 0 to 23.');
    expect(await refused({ timeZone: "Mars/Base" })).toBe('Semper does not know the time zone "Mars/Base": use a name like Europe/London.');
    expect(await refused({ botKey: "hermes:nobody" })).toBe("Semper does not know the agent hermes:nobody.");
  });

  it("deleting a missed deadline ends its missed interrupt", async () => {
    const data = demoData(now);
    await data.deleteDuty({ dutyId: "standup-notes" });
    const snap = await data.getSnapshot({});
    expect(snap.interrupts.some((i) => i.kind === InterruptKind.MISSED_DUTY)).toBe(false);
    await expect(data.deleteDuty({ dutyId: "standup-notes" })).rejects.toThrow(/no deadline with the id standup-notes/);
  });

  it("previews a schedule, or says why it cannot work", async () => {
    const data = demoData(now);
    const ok = await data.previewDutySchedule({ schedule: "30 8 * * 1-5", timeZone: "Asia/Jerusalem" });
    expect(ok.error).toBe("");
    expect(ok.description).toBe("Every weekday by 08:30");
    expect(ok.nextDue).toHaveLength(5);
    const bad = await data.previewDutySchedule({ schedule: "*/5 * * * *", timeZone: "UTC" });
    expect(bad.error).toBe("Due times must be at least 15 minutes apart.");
    expect(bad.nextDue).toHaveLength(0);
  });
});

describe("demo connect", () => {
  const now = today(9, 4);

  it("checks a Hermes address as the daemon does (DECISIONS 109)", async () => {
    const data = demoData(now);
    const connect = (baseUrl: string) => data.connectProvider({ provider: "hermes", baseUrl, apiKey: "hk-demo-key-1" });
    await expect(connect("http://vps.example.com:8642")).rejects.toThrow(
      "Use an https address for a Hermes on another machine. Tailscale Serve or a reverse proxy gives you one.",
    );
    await expect(connect("https://me:pw@vps.example.com")).rejects.toThrow("Semper cannot use that Hermes address");
    expect((await connect("https://vps.tail1234.ts.net/")).status?.address).toBe("https://vps.tail1234.ts.net");
    expect((await connect("http://127.0.0.1:8642")).status?.address).toBe("http://127.0.0.1:8642");
  });
});

describe("demo notes and suggestions", () => {
  it("pins a note, carries it once with the next message, and removes it, like the daemon", async () => {
    const data = demoData(now, { acceptDelayMs: 0, clock: () => now });
    const { note } = await data.pinNote({ text: " Freeze deploys. ", scope: 1 });
    expect(note?.text).toBe("Freeze deploys.");
    expect((await data.getSnapshot({})).notes.map((n) => n.id)).toEqual([note!.id]);
    const text = "Note pinned in Semper on 13 Nov: Freeze deploys.\n\nHello";
    await expect(data.sendPrompt({ botKey: "claude:demo-blog", text: "Hello", clientRequestId: "c1", noteIds: [note!.id] })).rejects.toThrow(/is not in the message/);
    await data.sendPrompt({ botKey: "claude:demo-blog", text, clientRequestId: "c2", noteIds: [note!.id] });
    await expect(data.sendPrompt({ botKey: "claude:demo-blog", text, clientRequestId: "c3", noteIds: [note!.id] })).rejects.toThrow(
      "The notes changed since you looked. Look again.",
    );
    await vi.waitFor(async () => {
      const d = (await data.getSnapshot({})).notes[0]!.deliveries;
      expect(d.map((x) => [x.botKey, x.state])).toEqual([["claude:demo-blog", 2]]);
    });
    const removed = await data.removeNote({ noteId: note!.id });
    expect(removed.note?.removedWhy).toBe("removed");
    expect((await data.getSnapshot({})).notes).toEqual([]);
    await expect(data.pinNote({ text: "the key is ghp_abcdefghijklmnopqrstuvwxyz0123", scope: 1 })).rejects.toThrow(/password or key/);
  });

  it("says who a send to everyone reaches", async () => {
    const snap = await demoData(now).getSnapshot({});
    expect(snap.everyone).toHaveLength(7);
  });

  it("suggests agents by the same rules as the daemon, and sends nothing", async () => {
    const data = demoData(now);
    const send = vi.spyOn(data, "sendPrompt");
    const r = await data.suggestTargets({ text: "draft the changelog for Friday" });
    expect(r.suggestions[0]?.botKey).toBe("claude:demo-blog");
    expect(r.suggestions.length).toBeLessThanOrEqual(3);
    expect((await data.suggestTargets({ text: "what is the weather" })).note).toBe("No clear match. Pick agents yourself.");
    expect((await data.suggestTargets({ text: "tell the Launch team" })).suggestions[0]?.groupId).toBe("grp_demo-launch");
    expect(send).not.toHaveBeenCalled();
  });
});

describe("demo Ask Semper link rows", () => {
  it("name an untitled link by its host and path, as the daemon does", async () => {
    const { linkText } = await import("./ask");
    expect(linkText("", "https://github.com/o/r/pull/7")).toBe("github.com/o/r/pull/7");
    expect(linkText("", "https://www.reddit.com/r/selfhosted/")).toBe("reddit.com/r/selfhosted");
    expect(linkText("OOMKilled triage", "https://github.com/o/r/pull/7")).toBe("OOMKilled triage");
    expect(linkText("", "not a url")).toBe("not a url");
  });
});
