import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { AskAction, AskSchema, ConnectionRequestSchema, ConnectorAddressChangeSchema, DetailSchema, type Interrupt } from "../gen/semper/v1/semper_pb";
import {
  NOTIFY_EVERY_MS,
  NOTIFY_GATHER_MS,
  REMIND_MS,
  REMIND_URGENT_MS,
  fromMemory,
  initialNotifyState,
  notifiable,
  notifyStep,
  onScreenIds,
  toMemory,
  type Note,
  type NotifyInput,
  type NotifyState,
} from "./notify";
import { InterruptKind, InterruptState, interrupt, today } from "../test/build";

const t0 = today(9, 0).getTime();
const S = 1_000;

const names = new Map([
  ["hermes:social", "Social"],
  ["hermes:muninn", "Muninn"],
]);

interface AskOpts {
  title?: string;
  runId?: string;
  state?: InterruptState;
  kind?: InterruptKind;
  created?: Date;
  /** The agent said it is urgent. */
  urgent?: boolean;
  /** When it ends by itself. */
  ends?: Date;
}

function ask(bot: string, id: string, o: AskOpts = {}): Interrupt {
  const it = interrupt(bot, {
    id,
    kind: o.kind ?? InterruptKind.APPROVAL,
    title: o.title ?? `Ask ${id}`,
    runId: o.runId,
    state: o.state,
    created: o.created ?? today(8),
    deadline: o.ends,
    hard: o.ends !== undefined,
  });
  if (o.urgent) it.details.push(create(DetailSchema, { key: "urgency", value: "high" }));
  return it;
}

/** Steps the notifier through a timeline: each step is the snapshot at that time. */
class Timeline {
  state: NotifyState = initialNotifyState();
  notes: { at: number; note: Note }[] = [];
  nextAt: number | undefined;
  constructor(
    private base: Partial<NotifyInput> = {},
    state?: NotifyState,
  ) {
    if (state) this.state = state;
  }
  at(ms: number, interrupts: Interrupt[], more: Partial<NotifyInput> = {}): this {
    const out = notifyStep(this.state, {
      now: t0 + ms,
      interrupts,
      onScreen: new Set(),
      enabled: true,
      authExpired: false,
      names,
      provider: "Grok Bot",
      ...this.base,
      ...more,
    });
    this.state = out.state;
    this.nextAt = out.nextAt;
    for (const note of out.notes) this.notes.push({ at: ms, note });
    return this;
  }
}

describe("notifyStep", () => {
  it("never notifies what was already there when the page opened", () => {
    const old = [ask("social", "a1")];
    const tl = new Timeline().at(0, old).at(10 * 60 * S, old);
    expect(tl.notes).toEqual([]);
  });

  it("merges 3 new items from one agent in a minute into 1 notification", () => {
    const a = ask("social", "a1", { title: "Publish the post?" });
    const b = ask("social", "a2");
    const c = ask("social", "a3");
    const tl = new Timeline().at(0, []).at(1 * S, [a]).at(30 * S, [a, b]).at(59 * S, [a, b, c]);
    expect(tl.notes).toEqual([]);
    expect(tl.nextAt).toBe(t0 + 1 * S + NOTIFY_GATHER_MS);
    tl.at(61 * S, [a, b, c]);
    expect(tl.notes).toHaveLength(1);
    expect(tl.notes[0]?.note).toEqual({ group: "hermes:social", title: "Social", body: "3 things need you.", path: "/agent/hermes:social", ids: ["a1", "a2", "a3"] });
  });

  // "Send the invoice to Acme." alone reads as if it did, or as your own job.
  it("says that an approval asks for one, and leaves a question as it is", () => {
    const a = ask("social", "a1", { title: "Send the invoice to Acme" });
    a.ask = create(AskSchema, { kind: "permission", entryId: "apr_1", prompt: a.title, actions: [AskAction.APPROVE, AskAction.DENY, AskAction.CHANGE] });
    const tl = new Timeline().at(0, []).at(1 * S, [a]).at(1 * S + NOTIFY_GATHER_MS, [a]);
    expect(tl.notes.map((n) => n.note.body)).toEqual(["Asks for your approval: Send the invoice to Acme."]);

    const q = ask("muninn", "q1", { title: "Which first?" });
    q.ask = create(AskSchema, { kind: "choice", entryId: "ask_1", prompt: q.title, actions: [AskAction.CHOOSE] });
    const c = ask("social", "c1", { title: "Allow Gmail" });
    c.ask = create(AskSchema, { kind: "connect", entryId: "con_1", prompt: c.title, actions: [AskAction.APPROVE, AskAction.SKIP] });
    const others = new Timeline().at(0, []).at(1 * S, [q, c]).at(1 * S + NOTIFY_GATHER_MS, [q, c]);
    expect(others.notes.map((n) => n.note.body).sort()).toEqual(["Allow Gmail.", "Which first?"]);
  });

  it("says what one item needs and opens its run", () => {
    const a = ask("social", "a1", { title: "Publish the post?", runId: "run-9" });
    const tl = new Timeline().at(0, []).at(1 * S, [a]).at(1 * S + NOTIFY_GATHER_MS, [a]);
    expect(tl.notes.map((n) => n.note)).toEqual([{ group: "hermes:social", title: "Social", body: "Publish the post?", path: "/run/run-9", ids: ["a1"] }]);
  });

  it("gives each agent its own notification", () => {
    const a = ask("social", "a1");
    const m = ask("muninn", "m1", { kind: InterruptKind.QUESTION, title: "Merge them?" });
    const tl = new Timeline().at(0, []).at(1 * S, [a, m]).at(61 * S, [a, m]);
    expect(tl.notes.map((n) => n.note.title).sort()).toEqual(["Muninn", "Social"]);
  });

  it("shows at most one per agent every 2 minutes", () => {
    const a = ask("social", "a1");
    const b = ask("social", "a2");
    const tl = new Timeline().at(0, []).at(0, [a]).at(NOTIFY_GATHER_MS, [a]);
    expect(tl.notes).toHaveLength(1);
    tl.at(NOTIFY_GATHER_MS + 10 * S, [a, b]);
    // The gather would end 60 s later, but the last one was shown less than 2 minutes before.
    expect(tl.nextAt).toBe(t0 + NOTIFY_GATHER_MS + NOTIFY_EVERY_MS);
    tl.at(NOTIFY_GATHER_MS + 70 * S, [a, b]);
    expect(tl.notes).toHaveLength(1);
    tl.at(NOTIFY_GATHER_MS + NOTIFY_EVERY_MS, [a, b]);
    expect(tl.notes).toHaveLength(2);
  });

  it("drops items answered, snoozed or dismissed before it fires", () => {
    const a = ask("social", "a1");
    const b = ask("social", "a2");
    const c = ask("social", "a3");
    const snoozed = ask("social", "a2", { state: InterruptState.SNOOZED });
    // a1 resolved (gone from the snapshot), a2 snoozed, a3 still open.
    const tl = new Timeline().at(0, []).at(1 * S, [a, b, c]).at(61 * S, [snoozed, c]);
    expect(tl.notes.map((n) => n.note.ids)).toEqual([["a3"]]);

    const none = new Timeline().at(0, []).at(1 * S, [a]).at(61 * S, []);
    expect(none.notes).toEqual([]);
  });

  it("never notifies an item that arrives snoozed or while an answer is on its way", () => {
    const tl = new Timeline()
      .at(0, [])
      .at(1 * S, [ask("social", "a1", { state: InterruptState.SNOOZED }), ask("social", "a2", { state: InterruptState.RESOLVING })])
      .at(61 * S, []);
    expect(tl.notes).toEqual([]);
  });

  it("never notifies an item seen on screen, before or after it arrived", () => {
    const a = ask("social", "a1");
    const b = ask("social", "a2");
    const tl = new Timeline().at(0, []).at(1 * S, [a], { onScreen: new Set(["a1"]) });
    tl.at(5 * S, [a, b]).at(20 * S, [a, b], { onScreen: new Set(["a2"]) }).at(61 * S, [a, b]);
    expect(tl.notes).toEqual([]);
  });

  it("reminds you once when a snooze ends, even about an item you saw before", () => {
    const a = ask("social", "a1", { title: "Publish the post?" });
    const snoozed = ask("social", "a1", { state: InterruptState.SNOOZED });
    const tl = new Timeline().at(0, []).at(1 * S, [a], { onScreen: new Set(["a1"]) });
    tl.at(2 * S, [snoozed]).at(3_600 * S, [a]);
    expect(tl.notes).toEqual([]);
    tl.at(3_600 * S + NOTIFY_GATHER_MS, [a]).at(5_000 * S, [a]);
    expect(tl.notes.map((n) => n.note)).toEqual([{ group: "hermes:social", title: "Social", body: "Publish the post?", path: "/agent/hermes:social", ids: ["a1"] }]);
  });

  it("does not remind when the item comes back on screen, or is answered first", () => {
    const a = ask("social", "a1");
    const snoozed = ask("social", "a1", { state: InterruptState.SNOOZED });
    const onScreen = new Timeline().at(0, [a]).at(1 * S, [snoozed]).at(3_600 * S, [a], { onScreen: new Set(["a1"]) }).at(3_700 * S, [a]);
    expect(onScreen.notes).toEqual([]);
    const answered = new Timeline().at(0, [a]).at(1 * S, [snoozed]).at(3_600 * S, [a]).at(3_610 * S, []).at(3_700 * S, []);
    expect(answered.notes).toEqual([]);
  });

  it("reminds about an item that was already snoozed when the page opened", () => {
    const a = ask("social", "a1");
    const tl = new Timeline().at(0, [ask("social", "a1", { state: InterruptState.SNOOZED })]).at(10 * S, [a]).at(10 * S + NOTIFY_GATHER_MS, [a]);
    expect(tl.notes.map((n) => n.note.ids)).toEqual([["a1"]]);
  });

  // Keep going (DECISIONS 290): a question that waited 2 hours reminds you once.
  it("reminds you once when Keep going marks a question as waiting long", () => {
    const q = ask("social", "q1", { kind: InterruptKind.QUESTION, title: "Which slot?" });
    const reminded = { ...q, remindedAt: timestampFromDate(today(11)) };
    const tl = new Timeline().at(0, [q]).at(1 * S, [q], { onScreen: new Set(["q1"]) }).at(7_200 * S, [reminded]);
    expect(tl.notes).toEqual([]);
    tl.at(7_200 * S + NOTIFY_GATHER_MS, [reminded]).at(9_000 * S, [reminded]);
    expect(tl.notes.map((n) => [n.note.ids, n.note.body])).toEqual([[["q1"], "Still waiting: Which slot?"]]);
  });

  it("does not remind about a reminder that was there when the page opened, or is on screen", () => {
    const reminded = { ...ask("social", "q1", { kind: InterruptKind.QUESTION }), remindedAt: timestampFromDate(today(11)) };
    const opened = new Timeline().at(0, [reminded]).at(10 * S, [reminded]).at(10 * S + NOTIFY_GATHER_MS, [reminded]);
    expect(opened.notes).toEqual([]);
    const q = ask("social", "q1", { kind: InterruptKind.QUESTION });
    const onScreen = new Timeline().at(0, [q]).at(10 * S, [reminded], { onScreen: new Set(["q1"]) }).at(10 * S + NOTIFY_GATHER_MS, [reminded]);
    expect(onScreen.notes).toEqual([]);
  });

  it("does not remind while switched off", () => {
    const a = ask("social", "a1");
    const snoozed = ask("social", "a1", { state: InterruptState.SNOOZED });
    const tl = new Timeline({ enabled: false }).at(0, [snoozed]).at(10 * S, [a]).at(10 * S + NOTIFY_GATHER_MS, [a]);
    expect(tl.notes).toEqual([]);
  });

  it("stays quiet while switched off, and switching on does not notify old items", () => {
    const a = ask("social", "a1");
    const b = ask("social", "a2");
    const tl = new Timeline().at(0, [], { enabled: false }).at(1 * S, [a], { enabled: false }).at(61 * S, [a], { enabled: false });
    expect(tl.notes).toEqual([]);
    tl.at(70 * S, [a]).at(200 * S, [a]);
    expect(tl.notes).toEqual([]);
    tl.at(201 * S, [a, b]).at(261 * S, [a, b]);
    expect(tl.notes.map((n) => n.note.ids)).toEqual([["a2"]]);
  });

  it("drops what waits when switched off before it fires", () => {
    const a = ask("social", "a1");
    const tl = new Timeline().at(0, []).at(1 * S, [a]).at(30 * S, [a], { enabled: false }).at(61 * S, [a]);
    expect(tl.notes).toEqual([]);
  });

  it("notifies a sign-in that expired, under the provider's name", () => {
    const down = interrupt("x", { id: "down", kind: InterruptKind.PROVIDER_DOWN, title: "Grok Bot sign-in expired. Open the Grok Bot app and Semper tries again by itself.", created: today(9) });
    down.botKey = "";
    const tl = new Timeline().at(0, []).at(1 * S, [down], { authExpired: true }).at(61 * S, [down], { authExpired: true });
    expect(tl.notes.map((n) => n.note)).toEqual([
      { group: "provider", title: "Grok Bot", body: "Grok Bot sign-in expired. Open the Grok Bot app and Semper tries again by itself.", path: "/", ids: ["down"] },
    ]);
  });
});

// An app asked something urgent at 18:30. One
// notification passed by, Semper was updated at 18:36, and nothing said a
// word about it again (DECISIONS 360).
describe("notifyStep: a question you did not see", () => {
  const M = 60 * S;
  const at = (ms: number) => new Date(t0 + ms);

  it("reminds you once when it still waits after 2 hours, and never again", () => {
    const q = ask("social", "q1", { title: "Publish the post?", created: at(0) });
    const tl = new Timeline().at(0, []).at(0, [q]).at(NOTIFY_GATHER_MS, [q]);
    expect(tl.notes).toHaveLength(1);
    const due = NOTIFY_GATHER_MS + REMIND_MS;
    expect(tl.nextAt).toBe(t0 + due);
    tl.at(due - S, [q]);
    expect(tl.notes).toHaveLength(1);
    tl.at(due, [q]).at(due + NOTIFY_GATHER_MS, [q]).at(due + 10 * REMIND_MS, [q]).at(due + 20 * REMIND_MS, [q]);
    expect(tl.notes.map((n) => n.note.body)).toEqual(["Publish the post?", "Still waiting: Publish the post?"]);
    expect(tl.nextAt).toBeUndefined();
  });

  it("leaves you alone when you saw it: you know", () => {
    const q = ask("social", "q1", { created: at(0) });
    const tl = new Timeline().at(0, []).at(0, [q]).at(NOTIFY_GATHER_MS, [q]).at(2 * M, [q], { onScreen: new Set(["q1"]) }).at(3 * REMIND_MS, [q]).at(4 * REMIND_MS, [q]);
    expect(tl.notes).toHaveLength(1);
    expect(tl.nextAt).toBeUndefined();
  });

  it("counts several that still wait as one", () => {
    const a = ask("social", "a1", { created: at(0) });
    const b = ask("social", "a2", { created: at(0) });
    const tl = new Timeline().at(0, []).at(0, [a, b]).at(NOTIFY_GATHER_MS, [a, b]);
    const due = NOTIFY_GATHER_MS + REMIND_MS;
    tl.at(due, [a, b]).at(due + NOTIFY_GATHER_MS, [a, b]);
    expect(tl.notes.map((n) => n.note.body)).toEqual(["2 things need you.", "2 things still need you."]);
  });

  it("says something urgent at once, and reminds you after 15 minutes", () => {
    const q = ask("social", "q1", { title: "Send it at 19:00?", urgent: true, created: at(0) });
    const tl = new Timeline().at(0, []).at(0, [q]);
    expect(tl.notes.map((n) => n.note.body)).toEqual(["Send it at 19:00?"]);
    tl.at(REMIND_URGENT_MS - S, [q]);
    expect(tl.notes).toHaveLength(1);
    tl.at(REMIND_URGENT_MS, [q]).at(REMIND_URGENT_MS + 10 * REMIND_MS, [q]);
    expect(tl.notes.map((n) => n.note.body)).toEqual(["Send it at 19:00?", "Still waiting: Send it at 19:00?"]);
  });

  it("still says at most one thing per agent every 2 minutes, urgent or not", () => {
    const a = ask("social", "a1", { urgent: true, created: at(0) });
    const b = ask("social", "a2", { urgent: true, created: at(1 * S) });
    const tl = new Timeline().at(0, []).at(0, [a]).at(1 * S, [a, b]);
    expect(tl.notes).toHaveLength(1);
    expect(tl.nextAt).toBe(t0 + NOTIFY_EVERY_MS);
    tl.at(NOTIFY_EVERY_MS, [a, b]);
    expect(tl.notes.map((n) => n.note.ids)).toEqual([["a1"], ["a2"]]);
  });

  it("reminds you 10 minutes before a question ends", () => {
    const q = ask("social", "q1", { title: "Send it?", created: at(0), ends: at(60 * M) });
    const tl = new Timeline().at(0, []).at(0, [q]).at(NOTIFY_GATHER_MS, [q]).at(50 * M, [q]).at(50 * M + NOTIFY_GATHER_MS, [q]);
    expect(tl.notes.map((n) => n.note.body)).toEqual(["Send it?", "Still waiting: Send it?"]);
    // One that ends sooner than that says it once.
    const soon = ask("social", "q2", { created: at(0), ends: at(5 * M) });
    const once = new Timeline().at(0, []).at(0, [soon]).at(NOTIFY_GATHER_MS, [soon]).at(4 * M, [soon]).at(5 * M, []);
    expect(once.notes).toHaveLength(1);
  });

  it("still calls it a reminder when a restart comes just before it", () => {
    const q = ask("social", "q1", { title: "Publish the post?", created: at(0) });
    const due = NOTIFY_GATHER_MS + REMIND_MS;
    const before = new Timeline().at(0, []).at(0, [q]).at(NOTIFY_GATHER_MS, [q]).at(due, [q]);
    expect(before.notes).toHaveLength(1); // it waits a minute for others
    const after = new Timeline({}, fromMemory(toMemory(before.state, [q]))).at(due + S, [q]).at(due + S + NOTIFY_GATHER_MS, [q]).at(due + REMIND_MS, [q]).at(due + 3 * REMIND_MS, [q]);
    expect(after.notes.map((n) => n.note.body)).toEqual(["Still waiting: Publish the post?"]);
  });

  it("remembers across a restart what it told you, and tells you what came meanwhile", () => {
    const q = ask("social", "q1", { title: "Send it at 19:00?", urgent: true, created: at(0) });
    const seen = ask("social", "s1", { created: at(0) });
    const before = new Timeline().at(0, []).at(0, [q, seen]).at(1 * M, [q, seen], { onScreen: new Set(["s1"]) });
    expect(before.notes).toHaveLength(1);
    const memory = toMemory(before.state, [q, seen]);

    const later = ask("muninn", "m1", { title: "Merge them?", created: at(4 * M) });
    const after = new Timeline({}, fromMemory(memory)).at(6 * M, [q, seen, later]).at(7 * M, [q, seen, later]);
    expect(after.notes.map((n) => n.note.body)).toEqual(["Merge them?"]);
    after.at(REMIND_URGENT_MS, [q, seen, later]);
    expect(after.notes.map((n) => n.note.body)).toEqual(["Merge them?", "Still waiting: Send it at 19:00?"]);
  });

  it("tells you after a restart what it had no time to say before", () => {
    const q = ask("social", "q1", { title: "Publish the post?", created: at(0) });
    const before = new Timeline().at(0, []).at(1 * S, [q]);
    expect(before.notes).toEqual([]);
    const after = new Timeline({}, fromMemory(toMemory(before.state, [q]))).at(5 * M, [q]).at(6 * M, [q]);
    expect(after.notes.map((n) => n.note.body)).toEqual(["Publish the post?"]);
  });

  // What scripts did while Semper was closed comes in at once (DECISIONS 385).
  describe("failures from earlier", () => {
    const M = 60 * S;
    const fail = (bot: string, id: string, created: Date) => ask(bot, id, { kind: InterruptKind.FAILED_RUN, title: `disk full (exit code ${id})`, runId: `run-${id}`, created });
    const opened = () => new Timeline({}, fromMemory(toMemory(new Timeline().at(0, []).state, []))!);

    it("is one calm notification for all of them", () => {
      const names = new Map(Array.from({ length: 12 }, (_, i) => [`local:job${i}`, `Job ${i}`]));
      const all = Array.from({ length: 12 }, (_, i) => fail("x", String(i), today(3, i))).map((it, i) => Object.assign(it, { botKey: `local:job${i}` }));
      const tl = opened().at(1 * S, all, { names }).at(2 * M, all, { names }).at(9 * M, all, { names });
      expect(tl.notes.map((n) => n.note)).toEqual([
        { group: "earlier", title: "Semper", body: "12 failures from earlier: Job 11, Job 10, Job 9 and 9 more.", path: "/", ids: Array.from({ length: 12 }, (_, i) => String(11 - i)) },
      ]);
    });

    it("says when a single one failed, and opens it", () => {
      const it1 = fail("social", "2", today(3, 12));
      const tl = opened().at(1 * S, [it1]).at(2 * M, [it1]);
      expect(tl.notes.map((n) => n.note)).toEqual([{ group: "earlier", title: "Social", body: "Failed 03:12: Disk full (exit code 2).", path: "/run/run-2", ids: ["2"] }]);
    });

    it("opens the agent when they are all its own", () => {
      const both = [fail("social", "1", today(3, 12)), fail("social", "2", today(4, 12))];
      const tl = opened().at(1 * S, both).at(2 * M, both);
      expect(tl.notes.map((n) => n.note)).toEqual([{ group: "earlier", title: "Social", body: "2 failures from earlier.", path: "/agent/hermes:social", ids: ["2", "1"] }]);
    });

    it("leaves what fails now, and what waits for an answer, as they were", () => {
      const now = fail("social", "1", new Date(t0));
      const waits = ask("muninn", "2", { created: today(3) });
      const tl = opened().at(1 * S, [now, waits]).at(2 * M, [now, waits]);
      expect(tl.notes.map((n) => [n.note.group, n.note.body])).toEqual([
        ["hermes:social", "Failed: Disk full (exit code 1)."],
        ["hermes:muninn", "Ask 2."],
      ]);
    });
  });

  it("wakes a snoozed item whose time came while Semper was closed", () => {
    const asleep = ask("social", "q1", { state: InterruptState.SNOOZED });
    const before = new Timeline().at(0, [asleep]);
    const after = new Timeline({}, fromMemory(toMemory(before.state, [asleep]))).at(90 * M, [ask("social", "q1")]).at(91 * M, [ask("social", "q1")]);
    expect(after.notes.map((n) => n.note.ids)).toEqual([["q1"]]);
  });

  it("knows nothing the first time: what waits since yesterday stays quiet, what came today reminds you", () => {
    const old = ask("social", "old", { created: new Date(t0 - 30 * 3_600 * S) });
    const fresh = ask("muninn", "new", { title: "Merge them?", created: new Date(t0 - 5 * 3_600 * S) });
    const tl = new Timeline().at(0, [old, fresh]).at(1 * M, [old, fresh]).at(2 * M, [old, fresh]).at(60 * M, [old, fresh]);
    expect(tl.notes.map((n) => n.note.body)).toEqual(["Still waiting: Merge them?"]);
  });

  it("keeps only what is still there, and reads nothing it did not write", () => {
    const q = ask("social", "q1");
    const tl = new Timeline().at(0, [q, ask("social", "gone")]).at(1 * S, [q]);
    expect(toMemory(tl.state, [q])).toContain("q1");
    expect(toMemory(tl.state, [q])).not.toContain("gone");
    for (const bad of [null, "", "{", "[]", "{}", '{"v":2}', '{"v":1,"known":3}', '{"v":1,"known":[1],"seen":[],"asleep":[],"reminded":[],"shown":{}}']) {
      expect(fromMemory(bad)).toBeUndefined();
    }
  });
});

describe("notifiable", () => {
  it("covers asks, missed deadlines, questions and failed runs that are open", () => {
    for (const kind of [InterruptKind.APPROVAL, InterruptKind.MISSED_DUTY, InterruptKind.QUESTION, InterruptKind.FAILED_RUN]) {
      expect(notifiable(interrupt("a", { kind, created: today(9) }), false)).toBe(true);
      expect(notifiable(interrupt("a", { kind, state: InterruptState.SNOOZED, created: today(9) }), false)).toBe(false);
    }
  });

  it("covers a provider that is down only when its sign-in expired", () => {
    const down = interrupt("a", { kind: InterruptKind.PROVIDER_DOWN, created: today(9) });
    expect(notifiable(down, false)).toBe(false);
    expect(notifiable(down, true)).toBe(true);
  });
});

describe("onScreenIds", () => {
  const a = ask("social", "a1", { runId: "run-1" });
  const m = ask("muninn", "m1", { runId: "run-2" });
  const runs = new Map([
    ["run-1", "hermes:social"],
    ["run-2", "hermes:muninn"],
    ["run-3", "hermes:social"],
  ]);

  it("is nothing while the window is hidden or not focused", () => {
    expect(onScreenIds({ path: "/", visible: false, interrupts: [a, m], runBots: runs }).size).toBe(0);
  });

  it("is every item on the Inbox", () => {
    expect([...onScreenIds({ path: "/", visible: true, interrupts: [a, m], runBots: runs })].sort()).toEqual(["a1", "m1"]);
  });

  it("leaves out snoozed items: they are not shown", () => {
    const z = ask("social", "z1", { state: InterruptState.SNOOZED });
    expect([...onScreenIds({ path: "/", visible: true, interrupts: [a, z], runBots: runs })]).toEqual(["a1"]);
    expect([...onScreenIds({ path: "/agent/hermes:social", visible: true, interrupts: [a, z], runBots: runs })]).toEqual(["a1"]);
  });

  it("is the agent's items in its thread, also opened at a run", () => {
    expect([...onScreenIds({ path: "/agent/hermes:social", visible: true, interrupts: [a, m], runBots: runs })]).toEqual(["a1"]);
    expect([...onScreenIds({ path: "/agent/hermes%3Asocial", visible: true, interrupts: [a, m], runBots: runs })]).toEqual(["a1"]);
    expect([...onScreenIds({ path: "/run/run-3", visible: true, interrupts: [a, m], runBots: runs })]).toEqual(["a1"]);
  });

  it("is nothing on other pages", () => {
    expect(onScreenIds({ path: "/new", visible: true, interrupts: [a, m], runBots: runs }).size).toBe(0);
  });
});

describe("notifyStep: a request to connect (DECISIONS 283)", () => {
  const req = (id: string) =>
    create(ConnectionRequestSchema, {
      id,
      provider: "claude-duet",
      name: "Claude Duet",
      redirectHosts: ["claude.ai"],
      words: ["badger", "otter"],
      createdAt: timestampFromDate(today(9)),
      expiresAt: timestampFromDate(today(9, 10)),
    });

  it("notifies a new request at once, in the words the Inbox uses, and opens the Inbox", () => {
    const tl = new Timeline().at(0, []).at(5 * S, [], { requests: [req("creq_1")] });
    expect(tl.notes).toEqual([
      {
        at: 5 * S,
        note: {
          group: "connection:claude-duet",
          title: "Claude Duet",
          body: "Claude Duet wants to connect. If you just added Semper in Claude, its page shows a word. Pick that word.",
          path: "/",
          ids: ["creq_1"],
        },
      },
    ]);
    // Once only, and a newer page that starts to wait notifies again.
    tl.at(10 * S, [], { requests: [req("creq_1")] }).at(15 * S, [], { requests: [req("creq_2")] });
    expect(tl.notes.map((n) => n.note.ids[0])).toEqual(["creq_1", "creq_2"]);
    // It never says which word is the page's: that is for the person to know (DECISIONS 310).
    expect(tl.notes.map((n) => n.note.body).join(" ")).not.toMatch(/badger|otter/);
  });

  it("never notifies a request that was there when the page opened, one on screen, or with notifications off", () => {
    expect(new Timeline().at(0, [], { requests: [req("creq_1")] }).at(5 * S, [], { requests: [req("creq_1")] }).notes).toEqual([]);
    expect(new Timeline().at(0, []).at(5 * S, [], { requests: [req("creq_1")], onScreen: new Set(["creq_1"]) }).notes).toEqual([]);
    expect(new Timeline().at(0, []).at(5 * S, [], { requests: [req("creq_1")], enabled: false }).notes).toEqual([]);
  });

  it("counts a waiting request on screen in the Inbox", () => {
    expect(onScreenIds({ path: "/", visible: true, interrupts: [], runBots: new Map(), requests: [req("creq_1")] })).toEqual(new Set(["creq_1"]));
    expect(onScreenIds({ path: "/agent/hermes:social", visible: true, interrupts: [], runBots: new Map(), requests: [req("creq_1")] })).toEqual(new Set());
  });
});

describe("notifyStep: a platform's address changed (DECISIONS 287)", () => {
  const change = (id: string, provider = "claude-duet", name = "Claude Duet") =>
    create(ConnectorAddressChangeSchema, {
      id,
      provider,
      name,
      url: `https://calm-heron.trycloudflare.com/mcp/${provider === "claude-duet" ? "duet" : "dots"}`,
      previous: "brave-otter.trycloudflare.com",
      changedAt: timestampFromDate(today(9)),
    });

  it("notifies a new card at once, once per change, and opens the Inbox", () => {
    const tl = new Timeline().at(0, []).at(5 * S, [], { addressChanges: [change("addr_duet_1")] });
    expect(tl.notes).toEqual([
      {
        at: 5 * S,
        note: {
          group: "address:claude-duet",
          title: "Claude Duet",
          body: "Claude Duet's address changed. Give Claude the new address.",
          path: "/",
          ids: ["addr_duet_1"],
        },
      },
    ]);
    // The same change again is not news; the next change is.
    tl.at(10 * S, [], { addressChanges: [change("addr_duet_1")] })
      .at(15 * S, [], { addressChanges: [] })
      .at(20 * S, [], { addressChanges: [change("addr_duet_1")] })
      .at(25 * S, [], { addressChanges: [change("addr_duet_2")] });
    expect(tl.notes.map((n) => n.note.ids[0])).toEqual(["addr_duet_1", "addr_duet_2"]);
    // Each platform has its own.
    tl.at(30 * S, [], { addressChanges: [change("addr_duet_2"), change("addr_dots_2", "openai-dots", "OpenAI dots")] });
    expect(tl.notes[2]?.note).toMatchObject({ group: "address:openai-dots", body: "OpenAI dots's address changed. Give ChatGPT the new address." });
  });

  it("never notifies a card that was there when the page opened, one on screen, or with notifications off", () => {
    expect(new Timeline().at(0, [], { addressChanges: [change("a1")] }).at(5 * S, [], { addressChanges: [change("a1")] }).notes).toEqual([]);
    expect(new Timeline().at(0, []).at(5 * S, [], { addressChanges: [change("a1")], onScreen: new Set(["a1"]) }).notes).toEqual([]);
    expect(new Timeline().at(0, []).at(5 * S, [], { addressChanges: [change("a1")], enabled: false }).notes).toEqual([]);
  });

  it("counts a card on screen in the Inbox only", () => {
    expect(onScreenIds({ path: "/", visible: true, interrupts: [], runBots: new Map(), addressChanges: [change("a1")] })).toEqual(new Set(["a1"]));
    expect(onScreenIds({ path: "/agent/hermes:social", visible: true, interrupts: [], runBots: new Map(), addressChanges: [change("a1")] })).toEqual(new Set());
  });
});
