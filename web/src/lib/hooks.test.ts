import { describe, expect, it } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { HookEventSchema, HookInclude, HookKind, HookSchema, HookState, MailboxSchema } from "../gen/semper/v1/semper_pb";
import { consentWords, eventLight, eventWords, firedWords, hookLight, hookStateWords, includeWords, listOf, mailboxLight, mailboxStateWords, ruleWords, triggerOf } from "./hooks";

const now = new Date("2026-12-13T09:00:00Z");
/** A hook as the daemon sends it, with some fields changed. */
const hook = (over: MessageInitShape<typeof HookSchema> = {}) => {
  const base = create(HookSchema, {
    id: "hk_1",
    name: "Receipts",
    kind: HookKind.EMAIL,
    botKey: "claude:demo-blog",
    state: HookState.ON,
    mailboxAddress: "you@example.org",
    rule: { from: ["acme.com"], words: ["receipt", "invoice"] },
    limits: { perHour: 10, perDay: 50, perSenderHour: 3 },
    include: HookInclude.FIRST_LINES,
  });
  const o = create(HookSchema, over);
  return create(HookSchema, { ...base, ...Object.fromEntries(Object.keys(over).map((k) => [k, o[k as keyof typeof o]])) });
};

describe("hook words", () => {
  it("draws a hook as a light: on, off or paused by you, paused by itself, waiting for you", () => {
    expect(hookLight(hook())).toBe("ran");
    expect(hookLight(hook({ state: HookState.OFF }))).toBe("quiet");
    expect(hookLight(hook({ state: HookState.PAUSED, pausedReason: "person" }))).toBe("quiet");
    expect(hookLight(hook({ state: HookState.PAUSED, pausedReason: "burst" }))).toBe("failed");
    expect(hookLight(hook({ state: HookState.PAUSED, pausedReason: "failures" }))).toBe("failed");
    expect(hookLight(hook({ waiting: 2 }))).toBe("needs");
  });

  it("says why a hook is paused", () => {
    expect(hookStateWords(hook())).toBe("On");
    expect(hookStateWords(hook({ state: HookState.OFF }))).toBe("Off");
    expect(hookStateWords(hook({ state: HookState.PAUSED, pausedReason: "person" }))).toBe("Paused");
    expect(hookStateWords(hook({ state: HookState.PAUSED, pausedReason: "all" }))).toBe("Paused with every hook");
    expect(hookStateWords(hook({ state: HookState.PAUSED, pausedReason: "burst" }))).toBe("Paused itself: too many at once");
    expect(hookStateWords(hook({ state: HookState.PAUSED, pausedReason: "failures" }))).toBe("Paused itself: sends kept failing");
  });

  it("says the rule in words", () => {
    expect(ruleWords(hook())).toBe("Email to you@example.org from acme.com, with receipt or invoice");
    expect(ruleWords(hook({ rule: { words: ["deploy"], except: ["boss@acme.com"], folder: "Alerts", anyThread: true } }))).toBe(
      "Email to you@example.org from anyone but boss@acme.com, in Alerts, with deploy, replies too",
    );
    expect(ruleWords(hook({ kind: HookKind.WEBHOOK, rule: {} }))).toBe("Every signed delivery to its address");
    expect(ruleWords(hook({ kind: HookKind.WEBHOOK, rule: { words: ["failed"] } }))).toBe("Signed deliveries with failed");
  });

  it("says when it last fired and how often today", () => {
    expect(firedWords(hook(), now)).toBe("Never fired");
    const at = timestampFromDate(new Date(now.getTime() - 20 * 60_000));
    expect(firedWords(hook({ lastFiredAt: at, firedToday: 2 }), now)).toBe("Last fired 20 min ago, 2 today");
    expect(firedWords(hook({ lastFiredAt: at, firedToday: 0 }), now)).toBe("Last fired 20 min ago");
  });

  it("says what turning a hook on agrees to, and that it never answers or approves (DECISIONS 218)", () => {
    const w = consentWords(hook({ confirmationsLeft: 3 }), "blog");
    expect(w).toContain("Receipts sends to blog without asking each time");
    expect(w).toContain("only what its rule matches, at most 50 a day");
    expect(w).toContain("It never answers an ask and never approves anything.");
    expect(w).toContain("The next 3 matches still wait for your click.");
    expect(consentWords(hook({ confirmationsLeft: 0 }), "blog")).not.toContain("wait for your click");
  });

  it("names what a hook sends", () => {
    expect(includeWords(HookInclude.FIRST_LINES)).toBe("The first lines");
    expect(includeWords(HookInclude.WHOLE)).toBe("The whole message");
    expect(includeWords(HookInclude.WHO_AND_WHAT)).toBe("Who it is from and the subject");
  });

  it("splits a typed list on commas and new lines, without blanks or repeats", () => {
    expect(listOf(" acme.com, billing@shop.example\n\nacme.com ,")).toEqual(["acme.com", "billing@shop.example"]);
    expect(listOf("")).toEqual([]);
  });

  it("says what happened to each event in a hook's log, with a light", () => {
    const e = (over: MessageInitShape<typeof HookEventSchema>) => create(HookEventSchema, { id: "e", hookId: "hk_1", ...over });
    expect([eventLight(e({ decision: "fire", firedBy: "hook", firedAt: timestampFromDate(now) })), eventWords(e({ decision: "fire", firedBy: "hook", firedAt: timestampFromDate(now) }))]).toEqual(["ran", "Sent by the hook"]);
    expect(eventWords(e({ decision: "confirm", firedBy: "person", firedAt: timestampFromDate(now) }))).toBe("Sent by you");
    expect([eventLight(e({ decision: "confirm" })), eventWords(e({ decision: "confirm" }))]).toEqual(["needs", "Waits for your click"]);
    expect([eventLight(e({ decision: "held", reason: "sender not verified" })), eventWords(e({ decision: "held", reason: "sender not verified" }))]).toEqual([
      "needs",
      "Held: sender not verified",
    ]);
    expect([eventLight(e({ decision: "skipped", reason: "a newsletter or a list" })), eventWords(e({ decision: "skipped", reason: "a newsletter or a list" }))]).toEqual([
      "quiet",
      "Skipped: a newsletter or a list",
    ]);
    expect([eventLight(e({ decision: "held", dropped: true })), eventWords(e({ decision: "held", dropped: true }))]).toEqual(["quiet", "Dropped"]);
    expect([eventLight(e({ decision: "fire", failed: "The agent is gone." })), eventWords(e({ decision: "fire", failed: "The agent is gone." }))]).toEqual([
      "failed",
      "Could not send: The agent is gone.",
    ]);
    expect(eventWords(e({ decision: "fire" }))).toBe("Sending");
  });

  it("names the hook that started a run on its divider, or says a hook did when it is gone", () => {
    const names = new Map([["hk_1", "Receipts"]]);
    expect(triggerOf("hk_1", names)).toBe("Hook: Receipts");
    expect(triggerOf("hk_gone", names)).toBe("Hook");
    expect(triggerOf("", names)).toBeUndefined();
  });

  it("draws a mailbox as a light, with what Semper does with it in words", () => {
    const m = (state: string, mode = "") => create(MailboxSchema, { id: "mbx_1", address: "you@example.org", state, mode });
    expect([mailboxLight(m("watching", "idle")), mailboxStateWords(m("watching", "idle"))]).toEqual(["ran", "Watching: new mail shows at once"]);
    expect(mailboxStateWords(m("watching", "poll"))).toBe("Watching: checks every 30 s");
    expect([mailboxLight(m("signed_out")), mailboxStateWords(m("signed_out"))]).toEqual(["needs", "Signed out: make a new app password and connect again"]);
    expect([mailboxLight(m("offline")), mailboxStateWords(m("offline"))]).toEqual(["failed", "Can't reach the mail server. Trying again"]);
    expect([mailboxLight(m("no_hooks")), mailboxStateWords(m("no_hooks"))]).toEqual(["quiet", "No hook is on, so Semper is not signed in"]);
    expect(mailboxLight(m("connecting"))).toBe("working");
  });
});
