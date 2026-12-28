import { describe, expect, it } from "vitest";
import { asideActions, asideDoneLine, asideForKey, asideHoldLine, asideHoldSpoken, asideReducer, hiddenBySetAside, type LocalAside } from "./aside";
import { InterruptKind, InterruptState, interrupt, today } from "../test/build";

const now = today(9, 4);

function aside(o: Partial<LocalAside> = {}): LocalAside {
  return { interruptId: "i1", botKey: "hermes:a", kind: "snooze", isAsk: true, phase: "holding", at: now, sendAt: new Date(now.getTime() + 5_000), error: "", ...o };
}

describe("asideActions", () => {
  it("offers Not now and Dismiss on asks, questions and failed runs", () => {
    for (const kind of [InterruptKind.APPROVAL, InterruptKind.QUESTION, InterruptKind.FAILED_RUN]) {
      expect(asideActions(interrupt("a", { kind, created: now }))).toEqual(["snooze", "dismiss"]);
    }
  });

  it("adds Mark as done on a missed deadline", () => {
    expect(asideActions(interrupt("a", { kind: InterruptKind.MISSED_DUTY, created: now }))).toEqual(["snooze", "done", "dismiss"]);
  });

  it("offers nothing when the provider is down: it clears by itself", () => {
    expect(asideActions(interrupt("a", { kind: InterruptKind.PROVIDER_DOWN, created: now }))).toEqual([]);
  });

  it("offers nothing while an answer is on its way", () => {
    expect(asideActions(interrupt("a", { kind: InterruptKind.APPROVAL, state: InterruptState.RESOLVING, created: now }))).toEqual([]);
  });
});

describe("asideForKey", () => {
  const ask = interrupt("a", { kind: InterruptKind.APPROVAL, created: now });
  const missed = interrupt("a", { kind: InterruptKind.MISSED_DUTY, created: now });

  it("maps S to Not now and X to Dismiss, in either case", () => {
    expect([asideForKey("s", ask), asideForKey("S", ask), asideForKey("x", ask), asideForKey("X", ask)]).toEqual(["snooze", "snooze", "dismiss", "dismiss"]);
  });

  it("maps M to Mark as done only on a missed deadline", () => {
    expect(asideForKey("m", missed)).toBe("done");
    expect(asideForKey("m", ask)).toBeUndefined();
  });

  it("ignores other keys and items without the action", () => {
    expect(asideForKey("a", ask)).toBeUndefined();
    expect(asideForKey("s", interrupt("a", { kind: InterruptKind.PROVIDER_DOWN, created: now }))).toBeUndefined();
  });
});

describe("asideReducer", () => {
  it("holds, then sends, then records when it went", () => {
    let list = asideReducer([], { type: "start", aside: aside() });
    expect(list[0]?.phase).toBe("holding");
    list = asideReducer(list, { type: "release", interruptId: "i1", at: today(9, 5) });
    expect(list[0]).toMatchObject({ phase: "sending", sendAt: undefined });
    const until = today(10, 5);
    list = asideReducer(list, { type: "sent", interruptId: "i1", at: today(9, 5, 1), until });
    expect(list[0]).toMatchObject({ phase: "sent", until });
  });

  it("forgets a held one on Undo, and keeps one already sent", () => {
    const held = asideReducer([], { type: "start", aside: aside() });
    expect(asideReducer(held, { type: "undo", interruptId: "i1" })).toEqual([]);
    const sending = asideReducer(held, { type: "release", interruptId: "i1", at: now });
    expect(asideReducer(sending, { type: "undo", interruptId: "i1" })).toHaveLength(1);
  });

  it("keeps one record per item: a new action replaces the old", () => {
    const first = asideReducer([], { type: "start", aside: aside({ phase: "failed", error: "x" }) });
    const second = asideReducer(first, { type: "start", aside: aside({ kind: "dismiss" }) });
    expect(second).toHaveLength(1);
    expect(second[0]?.kind).toBe("dismiss");
  });

  it("records why it failed", () => {
    const sending = asideReducer([aside({ phase: "sending" })], { type: "failed", interruptId: "i1", at: now, error: "This no longer waits for you." });
    expect(sending[0]).toMatchObject({ phase: "failed", error: "This no longer waits for you." });
  });
});

describe("the words", () => {
  it("counts down while it holds, and tells a screen reader once", () => {
    expect(asideHoldSpoken(aside())).toBe("Not now in 5 seconds. Undo takes it back.");
    expect(asideHoldLine(aside(), today(9, 4, 1))).toBe("Not now in 4 s");
    expect(asideHoldLine(aside({ kind: "dismiss" }), now)).toBe("Dismissing in 5 s");
    expect(asideHoldLine(aside({ kind: "done" }), now)).toBe("Marking as done in 5 s");
  });

  it("says when a snoozed item comes back", () => {
    expect(asideDoneLine(aside({ phase: "sent", until: today(10, 4) }), now, "Grok Bot")).toBe("Not now. It comes back at 10:04.");
  });

  it("says Grok Bot still shows a dismissed ask", () => {
    expect(asideDoneLine(aside({ phase: "sent", kind: "dismiss" }), now, "Grok Bot")).toBe("Dismissed in Semper. Grok Bot still shows it.");
    expect(asideDoneLine(aside({ phase: "sent", kind: "dismiss", isAsk: false }), now, "Grok Bot")).toBe("Dismissed.");
    expect(asideDoneLine(aside({ phase: "sent", kind: "done", isAsk: false }), now, "Grok Bot")).toBe("Marked as done.");
  });

  it("says why it did not go", () => {
    expect(asideDoneLine(aside({ phase: "failed", error: "This no longer waits for you." }), now, "Grok Bot")).toBe("Not set aside: This no longer waits for you.");
    expect(asideDoneLine(aside({ phase: "failed", kind: "dismiss", error: "" }), now, "Grok Bot")).toBe("Not dismissed: Semper did not answer.");
    expect(asideDoneLine(aside({ phase: "failed", kind: "done", error: "This no longer waits for you" }), now, "Grok Bot")).toBe(
      "Not marked as done: This no longer waits for you.",
    );
  });
});

describe("hiddenBySetAside", () => {
  it("hides an item set aside after the last read, until a read shows the daemon's state", () => {
    const sent = aside({ phase: "sent", at: today(9, 5) });
    expect(hiddenBySetAside([sent], today(9, 4).getTime()).has("i1")).toBe(true);
    expect(hiddenBySetAside([sent], today(9, 6).getTime()).has("i1")).toBe(false);
  });

  it("never hides one still holding, sending or failed", () => {
    const list = [aside({ interruptId: "h" }), aside({ interruptId: "s", phase: "sending" }), aside({ interruptId: "f", phase: "failed" })];
    expect(hiddenBySetAside(list, 0).size).toBe(0);
  });
});
