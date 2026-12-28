import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { AskAction, AskSchema, DetailSchema, HookItemSchema, InterruptSchema } from "../gen/semper/v1/semper_pb";
import { asideActions } from "./aside";
import { dueText, inboxWords, mayHaveExpired, orderInterrupts, rowLight, waiting, waitingApart } from "./interrupts";
import { BotHealth, InterruptKind, InterruptState, bot, interrupt, snapshot, today, yesterday } from "../test/build";

const now = today(9, 4);

describe("orderInterrupts", () => {
  it("puts the soonest deadline first and items with no deadline last", () => {
    const late = interrupt("a", { id: "late", kind: InterruptKind.APPROVAL, created: today(8), deadline: today(10) });
    const none = interrupt("b", { id: "none", kind: InterruptKind.APPROVAL, created: today(7) });
    const soon = interrupt("c", { id: "soon", kind: InterruptKind.QUESTION, created: today(8, 30), deadline: today(9, 10) });
    expect(orderInterrupts([late, none, soon]).map((i) => i.id)).toEqual(["soon", "late", "none"]);
  });

  it("breaks ties by kind: approval, missed deadline, question, failed run, provider down", () => {
    const kinds = [
      InterruptKind.PROVIDER_DOWN,
      InterruptKind.FAILED_RUN,
      InterruptKind.QUESTION,
      InterruptKind.MISSED_DUTY,
      InterruptKind.APPROVAL,
    ];
    const list = kinds.map((kind, i) => interrupt("a", { id: `k${kind}`, kind, created: today(8, i) }));
    expect(orderInterrupts(list).map((i) => i.kind)).toEqual([...kinds].reverse());
  });

  it("then puts the oldest first", () => {
    const newer = interrupt("a", { id: "newer", kind: InterruptKind.QUESTION, created: today(8, 30) });
    const older = interrupt("b", { id: "older", kind: InterruptKind.QUESTION, created: yesterday(23) });
    expect(orderInterrupts([newer, older]).map((i) => i.id)).toEqual(["older", "newer"]);
  });

  it("does not change the list it was given", () => {
    const a = interrupt("a", { id: "a", kind: InterruptKind.QUESTION, created: today(8, 30) });
    const b = interrupt("b", { id: "b", kind: InterruptKind.APPROVAL, created: today(8, 30) });
    const list = [a, b];
    orderInterrupts(list);
    expect(list.map((i) => i.id)).toEqual(["a", "b"]);
  });
});

describe("waiting", () => {
  it("keeps open and resolving items, in order, and hides snoozed and closed ones", () => {
    const snap = snapshot({
      interrupts: [
        interrupt("a", { id: "q", kind: InterruptKind.QUESTION, created: today(8) }),
        interrupt("a", { id: "snoozed", kind: InterruptKind.APPROVAL, created: today(8), state: InterruptState.SNOOZED }),
        interrupt("a", { id: "resolving", kind: InterruptKind.APPROVAL, created: today(8), state: InterruptState.RESOLVING }),
        interrupt("a", { id: "done", kind: InterruptKind.APPROVAL, created: today(8), state: InterruptState.RESOLVED }),
        interrupt("a", { id: "dismissed", kind: InterruptKind.APPROVAL, created: today(8), state: InterruptState.DISMISSED }),
      ],
    });
    expect(waiting(snap).map((i) => i.id)).toEqual(["resolving", "q"]);
  });
});

describe("inboxWords", () => {
  it("says what each item needs and what to do about it", () => {
    const ask = interrupt("social", { kind: InterruptKind.APPROVAL, created: today(9), title: "Publish the weekly changelog post?" });
    // An older ask without actions: answered in Hermes.
    expect(inboxWords(ask, now)).toEqual({ what: "Publish the weekly changelog post?", how: "Answer it in Hermes." });
    const choice = interrupt("social", { kind: InterruptKind.APPROVAL, created: today(9), title: "Publish the weekly changelog post?" });
    choice.ask = create(AskSchema, { kind: "choice", actions: [AskAction.CHOOSE, AskAction.SKIP], options: [{ label: "Approve", value: "Approve" }] });
    expect(inboxWords(choice, now).how).toBe("Answer it here or in the thread.");
    const computer = interrupt("standup", { kind: InterruptKind.APPROVAL, created: today(9), title: "Take over its computer" });
    computer.ask = create(AskSchema, { kind: "computer", actions: [AskAction.HAND_OFF], whyNot: "Taking over its computer happens in Hermes" });
    expect(inboxWords(computer, now).how).toBe("Taking over its computer happens in Hermes.");
    const q = interrupt("muninn", { kind: InterruptKind.QUESTION, created: today(9), title: "Merge them?" });
    expect(inboxWords(q, now)).toEqual({ what: "Merge them?", how: "Reply in the thread." });
    const blocked = interrupt("muninn", { kind: InterruptKind.QUESTION, created: today(9) });
    expect(inboxWords(blocked, now).what).toBe("It is blocked and did not say why.");
    const missed = interrupt("standup", { kind: InterruptKind.MISSED_DUTY, created: today(9), dutyDue: today(8, 30) });
    expect(inboxWords(missed, now, "Team notes in Slack")).toEqual({
      what: "Missed a deadline: Team notes in Slack.",
      how: "No run reported back in time. It was due 08:30.",
    });
    const failed = interrupt("triage", { kind: InterruptKind.FAILED_RUN, created: today(9), title: "could not read alerts" });
    expect(inboxWords(failed, now).what).toBe("Failed: Could not read alerts.");
  });
});

describe("what an agent calls urgent", () => {
  const urgent = (o: Parameters<typeof interrupt>[1]) => {
    const it = interrupt("poster", o);
    it.details.push(create(DetailSchema, { key: "urgency", value: "high" }));
    return it;
  };

  it("comes before what can wait, and after what ends by itself", () => {
    const calm = interrupt("a", { id: "calm", kind: InterruptKind.APPROVAL, created: today(8) });
    const now = urgent({ id: "urgent", kind: InterruptKind.QUESTION, created: today(9) });
    const ends = interrupt("b", { id: "ends", kind: InterruptKind.APPROVAL, created: today(9), deadline: today(9, 30), hard: true });
    expect(orderInterrupts([calm, now, ends]).map((i) => i.id)).toEqual(["ends", "urgent", "calm"]);
  });

  it("says so beside how long it has waited", () => {
    expect(dueText(urgent({ kind: InterruptKind.APPROVAL, created: today(8) }), today(10))).toBe("urgent, waiting since 08:00");
    expect(dueText(urgent({ kind: InterruptKind.APPROVAL, created: today(9, 50) }), today(10))).toBe("urgent, waiting 10 min");
    expect(dueText(urgent({ kind: InterruptKind.APPROVAL, created: today(9), deadline: today(10, 7), hard: true }), today(10))).toBe("urgent, expires in 7 min");
  });
});

describe("dueText", () => {
  it("says when a run failed, not that it waits", () => {
    const now = today(10, 0);
    const failed = (created: Date) => dueText(interrupt("backup", { kind: InterruptKind.FAILED_RUN, created }), now);
    expect(failed(today(9, 56))).toBe("failed 4 min ago");
    expect(failed(today(3, 12))).toBe("failed 03:12");
  });

  it("shows the deadline, or how long it has waited", () => {
    const soon = interrupt("a", { kind: InterruptKind.APPROVAL, created: today(9), deadline: today(9, 11), hard: true });
    expect(dueText(soon, now)).toBe("expires in 7 min");
    const later = interrupt("a", { kind: InterruptKind.APPROVAL, created: today(9), deadline: today(11, 0), hard: true });
    expect(dueText(later, now)).toBe("expires 11:00");
    const gone = interrupt("a", { kind: InterruptKind.APPROVAL, created: today(8, 55), deadline: today(9, 0), hard: true });
    expect(dueText(gone, now)).toBe("expired 09:00");
    const ask = interrupt("a", { kind: InterruptKind.APPROVAL, created: today(9, 0) });
    expect(dueText(ask, now)).toBe("waiting 4 min");
    const old = interrupt("a", { kind: InterruptKind.QUESTION, created: today(7, 50) });
    expect(dueText(old, now)).toBe("waiting since 07:50");
    const missed = interrupt("a", { kind: InterruptKind.MISSED_DUTY, created: today(8, 45), dutyDue: today(8, 30) });
    expect(dueText(missed, now)).toBe("missed 08:30");
  });
});

describe("A deadline that is only Semper's guess (DECISIONS 273)", () => {
  // A deadline the platform did not say: it may still take the answer after it.
  const card = (created: Date, deadline: Date) =>
    create(InterruptSchema, {
      ...interrupt("triage", { kind: InterruptKind.APPROVAL, created, deadline, title: "Free disk space" }),
      ask: create(AskSchema, { kind: "permission", actions: [AskAction.APPROVE, AskAction.DENY] }),
    });

  it("says it may expire, never that it expires", () => {
    const open = card(today(9), today(9, 30));
    expect(dueText(open, now)).toBe("may expire in 26 min");
    expect(mayHaveExpired(open, now)).toBe(false);
    expect(inboxWords(open, now).how).toBe("Answer it here or in the thread.");
  });

  it("past it, says how long it has waited and that Hermes may refuse the answer, never expired", () => {
    const old = card(today(8, 20), today(8, 50));
    expect(dueText(old, now)).toBe("waiting 44 min");
    expect(dueText(old, now)).not.toMatch(/expired/);
    expect(mayHaveExpired(old, now)).toBe(true);
    expect(inboxWords(old, now).how).toBe("It may have expired: Hermes may refuse the answer.");
  });

  it("an ask Semper cannot answer keeps its reason", () => {
    const old = create(InterruptSchema, { ...card(today(8, 20), today(8, 50)), ask: create(AskSchema, { kind: "permission", whyNot: "Answer it in Hermes" }) });
    expect(inboxWords(old, now).how).toBe("Answer it in Hermes.");
  });
});

describe("rowLight", () => {
  it("draws approvals and questions as needs you, misses as missed, failures as failed", () => {
    expect(rowLight(interrupt("a", { kind: InterruptKind.APPROVAL, created: now }))).toBe("needs");
    expect(rowLight(interrupt("a", { kind: InterruptKind.QUESTION, created: now }))).toBe("needs");
    expect(rowLight(interrupt("a", { kind: InterruptKind.MISSED_DUTY, created: now }))).toBe("missed");
    expect(rowLight(interrupt("a", { kind: InterruptKind.FAILED_RUN, created: now }))).toBe("failed");
  });
});

describe("a lost sign-in in the Inbox (DECISIONS 132)", () => {
  it("says what to do and that it goes away by itself, not Check Settings", () => {
    const down = interrupt("a", { kind: InterruptKind.PROVIDER_DOWN, created: now });
    down.title = "Hermes sign-in expired. Open the Hermes app and Semper tries again by itself.";
    const w = inboxWords(down, now);
    expect(w.what).toBe("Hermes sign-in expired. Open the Hermes app and Semper tries again by itself.");
    expect(w.how).toBe("This goes away by itself once Semper can sign in again.");
  });
});

describe("a hook's Inbox item (DECISIONS 218)", () => {
  const hookItem = (face: string, title: string, details: { key: string; value: string }[]) =>
    create(InterruptSchema, { id: `int-${face}`, kind: InterruptKind.HOOK, state: InterruptState.OPEN, title, details, hook: create(HookItemSchema, { face, hookId: "hk_1" }) });

  it("says the daemon's title, then what to do, or why it waits", () => {
    const confirm = hookItem("confirm", "Receipts matched an email from dana@acme.com. Send it to blog?", [
      { key: "Why it waits", value: "The first 3 matches of a hook wait for your click." },
    ]);
    expect(inboxWords(confirm, now)).toEqual({
      what: "Receipts matched an email from dana@acme.com. Send it to blog?",
      how: "The first 3 matches of a hook wait for your click.",
    });
    const failed = hookItem("failed", "Receipts could not send to blog", [
      { key: "Why", value: "This agent is gone." },
      { key: "What to do", value: "Open the agent, or send it again from the hook's log." },
    ]);
    expect(inboxWords(failed, now)).toEqual({ what: "Receipts could not send to blog.", how: "Open the agent, or send it again from the hook's log." });
  });

  it("draws a failed send as broken and everything else as needs you; a waiting match is never dismissed", () => {
    expect(rowLight(hookItem("failed", "x", []))).toBe("failed");
    expect(rowLight(hookItem("confirm", "x", []))).toBe("needs");
    expect(rowLight(hookItem("mailbox", "x", []))).toBe("needs");
    expect(asideActions(hookItem("confirm", "x", []))).toEqual(["snooze"]);
    expect(asideActions(hookItem("held", "x", []))).toEqual(["snooze"]);
    expect(asideActions(hookItem("paused", "x", []))).toEqual(["snooze", "dismiss"]);
  });
});

describe("an agent whose platform is not connected (DECISIONS 321)", () => {
  const snap = snapshot({
    bots: [bot("blog", BotHealth.NOT_CONNECTED), bot("social")],
    interrupts: [
      interrupt("blog", { id: "old", kind: InterruptKind.APPROVAL, created: yesterday(9) }),
      interrupt("blog", { id: "older", kind: InterruptKind.QUESTION, created: yesterday(8) }),
      interrupt("blog", { id: "gone", kind: InterruptKind.QUESTION, created: yesterday(7), state: InterruptState.DISMISSED }),
      interrupt("social", { id: "now", kind: InterruptKind.QUESTION, created: today(9) }),
    ],
  });

  it("asks nothing of you: what it asked before is apart, by platform", () => {
    expect(waiting(snap).map((i) => i.id)).toEqual(["now"]);
    expect(waitingApart(snap).map((p) => [p.provider, p.items.map((i) => i.id), p.last?.getTime()])).toEqual([["hermes", ["old", "older"], yesterday(9).getTime()]]);
  });

  it("has nothing apart while every platform is connected", () => {
    expect(waitingApart(snapshot({ bots: [bot("social")], interrupts: [interrupt("social", { kind: InterruptKind.QUESTION, created: today(9) })] }))).toEqual([]);
  });

  it("keeps an item that is no agent's, and one of an agent the snapshot does not have", () => {
    const s = snapshot({ interrupts: [interrupt("nobody", { id: "n", kind: InterruptKind.QUESTION, created: today(9) })] });
    expect(waiting(s).map((i) => i.id)).toEqual(["n"]);
  });
});

describe("an agent whose runs fail (DECISIONS 322)", () => {
  it("says what fails and why, and that it clears by itself", () => {
    const it_ = interrupt("hermes", { kind: InterruptKind.FAILED_RUN, title: "5 jobs, 21 runs. HTTP 429: The usage limit has been reached", created: today(8) });
    it_.details = [create(DetailSchema, { key: "Why", value: "HTTP 429: The usage limit has been reached" }), create(DetailSchema, { key: "Morning Brief", value: "3 runs" }), create(DetailSchema, { key: "Dev Digest", value: "18 runs" })];
    expect(inboxWords(it_, now)).toEqual({
      what: "Failed: 5 jobs, 21 runs. HTTP 429: The usage limit has been reached.",
      how: "This clears by itself when they work again.",
    });
    it_.details = [];
    expect(inboxWords(it_, now).how).toBe("Ask what happened in the thread.");
  });
});
