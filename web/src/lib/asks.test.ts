import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  ActionState,
  ActionStatusSchema,
  AskAction,
  AskAnsweredBySchema,
  AskFormSchema,
  AskRiskSchema,
  AskSchema,
  Client,
  InterruptKind,
  InterruptState,
  type Ask,
  type Interrupt,
} from "../gen/semper/v1/semper_pb";
import { answersReducer, approveLabel, askView, fromClient, handedOver, interruptFor, mineLine, riskLine, type LocalAnswer } from "./asks";
import { NOTE_HELD } from "./official";
import { interrupt, today } from "../test/build";

const ALL = [AskAction.CHOOSE, AskAction.SKIP, AskAction.REPLY, AskAction.HAND_OFF];

function choice(extra: Partial<Omit<Ask, "$typeName">> = {}): Ask {
  return create(AskSchema, {
    kind: "choice",
    entryId: "e1",
    entryHash: "h1",
    prompt: "Merge them?",
    options: [
      { label: "Merge", value: "merge", primary: true },
      { label: "Keep both", value: "keep" },
    ],
    actions: ALL,
    ...extra,
  });
}

function openAsk(ask: Ask = choice(), extra: Partial<Interrupt> = {}): Interrupt {
  const it = interrupt("muninn", { id: "i1", kind: InterruptKind.APPROVAL, created: today(8, 0), runId: "r1" });
  it.ask = ask;
  return Object.assign(it, extra);
}

function local(over: Partial<LocalAnswer> = {}): LocalAnswer {
  return {
    interruptId: "i1",
    entryId: "e1",
    botKey: "hermes:muninn",
    action: AskAction.CHOOSE,
    values: ["merge"],
    label: "Merge",
    entryHash: "h1",
    clientRequestId: "req-1",
    phase: "queued",
    at: today(9, 0),
    error: "",
    ...over,
  };
}

const status = (state: ActionState, error = "", id = "req-1") => create(ActionStatusSchema, { clientRequestId: id, interruptId: "i1", state, error });
const view = (o: Partial<Parameters<typeof askView>[0]>) => askView({ ask: choice(), interrupt: openAsk(), local: undefined, readAt: 0, provider: "Grok Bot", ...o });

describe("answersReducer", () => {
  it("holds, then releases into queued, and Undo takes a held answer back", () => {
    const held = local({ phase: "holding", sendAt: today(9, 0, 5) });
    const list = answersReducer([], { type: "start", answer: held });
    expect(answersReducer(list, { type: "release", interruptId: "i1", at: today(9, 0, 5) })[0]?.phase).toBe("queued");
    expect(answersReducer(list, { type: "undo", interruptId: "i1" })).toEqual([]);
    // Undo does nothing once it has gone out.
    expect(answersReducer([local()], { type: "undo", interruptId: "i1" })).toHaveLength(1);
  });

  it("follows the daemon's states by request id, and never steps back", () => {
    let list = [local()];
    list = answersReducer(list, { type: "status", status: status(ActionState.DELIVERED), at: today(9, 1) });
    expect(list[0]?.phase).toBe("delivered");
    list = answersReducer(list, { type: "status", status: status(ActionState.QUEUED), at: today(9, 2) });
    expect(list[0]?.phase).toBe("delivered");
    list = answersReducer(list, { type: "status", status: status(ActionState.CONFIRMED), at: today(9, 3) });
    expect(list[0]?.phase).toBe("confirmed");
    list = answersReducer(list, { type: "status", status: status(ActionState.REJECTED, "late"), at: today(9, 4) });
    expect(list[0]?.phase).toBe("confirmed");
    expect(answersReducer([local()], { type: "status", status: status(ActionState.CONFIRMED, "", "other"), at: today(9, 1) })[0]?.phase).toBe("queued");
  });

  it("keeps the reason of a refusal, and one answer per ask", () => {
    const [r] = answersReducer([local()], { type: "status", status: status(ActionState.REJECTED, "The choice changed"), at: today(9, 1) });
    expect(r?.phase).toBe("rejected");
    expect(r?.error).toBe("The choice changed");
    const again = answersReducer([r!], { type: "start", answer: local({ clientRequestId: "req-2", label: "Keep both" }) });
    expect(again.map((a) => a.clientRequestId)).toEqual(["req-2"]);
  });

  it("calls a failed call refused when the daemon said no, and unknown when nobody can tell", () => {
    expect(answersReducer([local()], { type: "failed", interruptId: "i1", error: "bad hash", definite: true, at: today(9, 1) })[0]?.phase).toBe("rejected");
    expect(answersReducer([local()], { type: "failed", interruptId: "i1", error: "reset", definite: false, at: today(9, 1) })[0]?.phase).toBe("unknown");
  });
});

describe("askView", () => {
  it("offers the options, Skip and Reply on an open choice Semper can answer", () => {
    const v = view({});
    expect(v.kind).toBe("choose");
    if (v.kind !== "choose") return;
    expect(v.options.map((o) => o.label)).toEqual(["Merge", "Keep both"]);
    expect([v.skip, v.reply, v.note]).toEqual([true, true, ""]);
  });

  it("says why when Semper cannot answer, with a fallback for an ask without actions", () => {
    const computer = choice({ kind: "computer", options: [], actions: [AskAction.HAND_OFF], whyNot: "Taking over its computer happens in Grok Bot." });
    expect(view({ ask: computer, interrupt: openAsk(computer) })).toEqual({ kind: "cannot", why: "Taking over its computer happens in Grok Bot.", reply: false, change: false });
    const bare = choice({ actions: [] });
    expect(view({ ask: bare, interrupt: openAsk(bare) })).toEqual({ kind: "cannot", why: "Answer it in Grok Bot.", reply: false, change: false });
    const noAsk = openAsk();
    noAsk.ask = undefined;
    expect(view({ ask: undefined, interrupt: noAsk })).toEqual({ kind: "cannot", why: "Answer it in Grok Bot.", reply: false, change: false });
  });

  it("says which way your words go: a reply beside the ask, or a no that carries them (DECISIONS 167)", () => {
    const tool = choice({ kind: "permission", options: [], actions: [AskAction.APPROVE, AskAction.DENY, AskAction.CHANGE] });
    const v = view({ ask: tool, interrupt: openAsk(tool) });
    expect(v.kind === "choose" && [v.approve, v.deny, v.change, v.reply]).toEqual([true, true, true, false]);
    const handOff = choice({ kind: "computer", options: [], actions: [AskAction.REPLY, AskAction.HAND_OFF], whyNot: "Taking over its computer happens in Grok Bot." });
    const c = view({ ask: handOff, interrupt: openAsk(handOff) });
    expect(c.kind === "cannot" && [c.reply, c.change]).toEqual([true, false]);
    expect(mineLine({ action: AskAction.CHANGE, label: "Asking for changes" })).toBe("You asked for changes");
  });

  it("shows your answer waiting, then on its way, then answered", () => {
    const held = view({ local: local({ phase: "holding" }) });
    expect(held.kind).toBe("holding");
    if (held.kind === "holding") expect(held.options.map((o) => o.label)).toEqual(["Merge", "Keep both"]);
    // On its way: no words, just which option, among the options.
    for (const phase of ["queued", "delivered"] as const) {
      const v = view({ local: local({ phase }) });
      expect(v.kind).toBe("pending");
      if (v.kind === "pending") expect([v.label, v.value, v.options.length]).toEqual(["Merge", "merge", 2]);
    }
    expect(view({ local: local({ phase: "confirmed" }) })).toEqual({ kind: "done", line: "You answered Merge", mine: true, at: today(9, 0) });
    expect(view({ local: local({ phase: "confirmed", action: AskAction.SKIP, label: "" }) })).toMatchObject({ kind: "done", line: "You skipped it", mine: true });
  });

  it("takes a read that shows it answered, or gone, as confirmed", () => {
    const answered = choice({ answeredValue: "Merge" });
    expect(view({ ask: answered, interrupt: openAsk(answered), local: local({ phase: "delivered" }) })).toMatchObject({ kind: "done", line: "You answered Merge", mine: true });
    expect(view({ interrupt: undefined, local: local({ phase: "delivered" }) }).kind).toBe("done");
  });

  it("shows a refusal with the options again", () => {
    const v = view({ local: local({ phase: "rejected", error: "The choice changed." }) });
    expect(v.kind).toBe("choose");
    if (v.kind === "choose") expect(v.note).toBe("Not answered: The choice changed.");
  });

  it("holds back the options after an unknown answer until a later read shows the ask still open", () => {
    const unknown = local({ phase: "unknown", at: new Date(1_000) });
    expect(view({ local: unknown, readAt: 999 })).toEqual({ kind: "unknown", line: "Semper could not confirm. Check in Grok Bot before answering again." });
    const checked = view({ local: unknown, readAt: 2_000 });
    expect(checked.kind).toBe("choose");
    if (checked.kind === "choose") expect(checked.note).toBe("Semper could not confirm your last answer, and the ask is still open. You can answer again.");
    // Still in flight on the daemon: keep waiting.
    const inFlight = openAsk(choice(), { pending: status(ActionState.DELIVERED) });
    expect(view({ local: unknown, interrupt: inFlight, readAt: 2_000 }).kind).toBe("unknown");
  });

  it("says an unclear answer in every window and after a reload, not only where you gave it", () => {
    const unclear = choice({ answeredBy: create(AskAnsweredBySchema, { action: AskAction.CHOOSE, state: ActionState.UNKNOWN }) });
    const v = view({ ask: unclear, interrupt: openAsk(unclear) });
    expect(v.kind === "choose" && v.note).toBe("Semper could not confirm your last answer, and the ask is still open. You can answer again.");
  });

  it("sends you to look first when the agent only reports to Semper: that the ask is open here says nothing about there", () => {
    const words = "Semper cannot tell if your last answer arrived. Check what the agent did before you answer again.";
    const yes = choice({ kind: "permission", options: [], actions: [AskAction.APPROVE, AskAction.DENY] });
    const here = view({ ask: yes, interrupt: openAsk(yes, { botKey: "grokbot-official:blog" }), local: local({ phase: "unknown", at: new Date(1_000) }), readAt: 2_000 });
    expect(here.kind === "choose" && [here.approve, here.note]).toEqual([true, words]);
    const unclear = choice({ ...yes, answeredBy: create(AskAnsweredBySchema, { action: AskAction.APPROVE, state: ActionState.UNKNOWN }) });
    const there = view({ ask: unclear, interrupt: openAsk(unclear, { botKey: "grokbot-official:blog" }) });
    expect(there.kind === "choose" && [there.approve, there.note]).toEqual([true, words]);
  });

  it("names an answer given in the provider's app", () => {
    const answered = choice({ answeredValue: "Keep both" });
    expect(view({ ask: answered, interrupt: undefined })).toEqual({ kind: "done", line: "Answered Keep both in Grok Bot", mine: false });
    expect(view({ ask: choice({ skipped: true }), interrupt: undefined })).toEqual({ kind: "done", line: "Skipped in Grok Bot", mine: false });
    // The one that asked ended it: nobody skipped anything (DECISIONS 359).
    expect(view({ ask: choice({ skipped: true, status: "taken_back" }), interrupt: undefined })).toEqual({ kind: "done", line: "Taken back: it needs no answer any more", mine: false });
    expect(view({ interrupt: undefined })).toEqual({ kind: "closed" });
  });

  it("shows an answer in flight from another tab", () => {
    expect(view({ interrupt: openAsk(choice(), { pending: status(ActionState.QUEUED) }) })).toMatchObject({ kind: "pending", label: "", value: "" });
    expect(view({ interrupt: openAsk(choice(), { pending: status(ActionState.UNKNOWN) }) }).kind).toBe("unknown");
  });

  it("treats a snoozed or resolving ask as still waiting", () => {
    expect(view({ interrupt: openAsk(choice(), { state: InterruptState.SNOOZED }) }).kind).toBe("choose");
    expect(view({ interrupt: openAsk(choice(), { state: InterruptState.RESOLVED }) }).kind).toBe("closed");
  });
});

describe("interruptFor", () => {
  it("finds an ask's interrupt by its entry", () => {
    const it1 = openAsk();
    expect(interruptFor([it1], "e1")).toBe(it1);
    expect(interruptFor([it1], "e2")).toBeUndefined();
  });
});

describe("drafts, connect requests and cards", () => {
  const draft = { platform: "email", from: "me@example.com", to: ["a@example.com"], cc: [], bcc: [], subject: "Hi", body: "Hello" };

  it("a draft Semper can send offers Send and Discard, with the draft", () => {
    const ask = create(AskSchema, { kind: "email_draft", entryId: "e1", actions: [AskAction.SEND_DRAFT, AskAction.DISCARD, AskAction.HAND_OFF], draft });
    const v = askView({ ask, interrupt: openAsk(ask), local: undefined, readAt: 0, provider: "Grok Bot" });
    expect(v).toMatchObject({ kind: "choose", askKind: "email_draft", send: true, discard: true, approve: false });
    expect(v.kind === "choose" && v.draft?.subject).toBe("Hi");
  });

  it("a draft Semper cannot send still shows, with why", () => {
    const ask = create(AskSchema, { kind: "email_draft", entryId: "e1", actions: [AskAction.HAND_OFF], whyNot: "Semper cannot show this draft whole.", draft });
    const v = askView({ ask, interrupt: openAsk(ask), local: undefined, readAt: 0, provider: "Grok Bot" });
    expect(v).toMatchObject({ kind: "cannot", why: "Semper cannot show this draft whole." });
    expect(v.kind === "cannot" && v.draft?.body).toBe("Hello");
  });

  it("a connect request offers Allow this time, and your answers read as what you did", () => {
    const ask = create(AskSchema, { kind: "connect", entryId: "e1", actions: [AskAction.APPROVE, AskAction.SKIP, AskAction.HAND_OFF] });
    expect(askView({ ask, interrupt: openAsk(ask), local: undefined, readAt: 0, provider: "Grok Bot" })).toMatchObject({ kind: "choose", approve: true, skip: true });
    expect(approveLabel("connect")).toBe("Allow this time");
    expect(approveLabel("permission")).toBe("Approve once");
    expect(mineLine({ action: AskAction.APPROVE, label: "Allow this time" })).toBe("You allowed it this time");
    expect(mineLine({ action: AskAction.APPROVE, label: "Approve once" })).toBe("You approved it once");
    expect(mineLine({ action: AskAction.SEND_DRAFT, label: "Send it" })).toBe("You sent the draft");
    expect(mineLine({ action: AskAction.DISCARD, label: "Discard" })).toBe("You discarded the draft");
    expect(mineLine({ action: AskAction.DENY, label: "Deny" })).toBe("You denied it");
  });
});

describe("sign-ins and secrets", () => {
  const form = create(AskFormSchema, { title: "Sign in to Example", fields: [{ id: "pass", label: "Password", type: "password", required: true, secret: true }] });
  const signIn = (actions: AskAction[], whyNot = "") => choice({ kind: "sign_in", options: [], actions, form, whyNot });

  it("offers the form to fill in only when the daemon says Semper can send it", () => {
    const v = view({ ask: signIn([AskAction.SIGN_IN, AskAction.HAND_OFF]), interrupt: openAsk(signIn([AskAction.SIGN_IN, AskAction.HAND_OFF])) });
    expect(v.kind === "choose" && v.signIn && !v.giveSecret && v.fill?.title).toBe("Sign in to Example");
    const off = signIn([AskAction.HAND_OFF], "Answering this from Semper is switched off.");
    const c = view({ ask: off, interrupt: openAsk(off) });
    expect(c.kind === "cannot" && c.why).toBe("Answering this from Semper is switched off.");
    expect(c.kind === "cannot" && c.fill?.fields.map((f) => f.label)).toEqual(["Password"]);
  });

  it("says what you did in plain words", () => {
    expect(mineLine({ action: AskAction.SIGN_IN, label: "Signing in" })).toBe("You signed in");
    expect(mineLine({ action: AskAction.GIVE_SECRET, label: "Sending the secret" })).toBe("You sent the secret");
  });
});

describe("who answered, and the risk line (DECISIONS 207, 209)", () => {
  const by = (action: AskAction, client: Client, state = ActionState.DELIVERED) =>
    create(AskAnsweredBySchema, { action, client, state, at: timestampFromDate(today(2, 14)) });

  it("says an answer Semper sent was yours, when and from where", () => {
    const approval = choice({ kind: "permission", actions: [], answeredBy: by(AskAction.APPROVE, Client.DESKTOP) });
    expect(view({ ask: approval, interrupt: undefined })).toEqual({ kind: "done", line: "Approved by you at 02:14 from the desktop app", mine: true });
    const chose = choice({ answeredValue: "Keep both", answeredBy: by(AskAction.CHOOSE, Client.CLI) });
    expect(view({ ask: chose, interrupt: undefined })).toMatchObject({ line: "Answered by you at 02:14 from the terminal: Keep both" });
    const allowed = choice({ kind: "connect", answeredBy: by(AskAction.APPROVE, Client.BROWSER) });
    expect(view({ ask: allowed, interrupt: undefined })).toMatchObject({ line: "Allowed this time by you at 02:14 from a browser" });
    // Before Semper kept where answers came from: no place, never a guess.
    const old = choice({ answeredBy: by(AskAction.DENY, Client.UNSPECIFIED) });
    expect(view({ ask: old, interrupt: undefined })).toMatchObject({ line: "Denied by you at 02:14" });
  });

  it("never claims a refused answer, nor one answered in the provider's app", () => {
    const refused = choice({ answeredValue: "Keep both", answeredBy: by(AskAction.CHOOSE, Client.DESKTOP, ActionState.REJECTED) });
    expect(view({ ask: refused, interrupt: undefined })).toEqual({ kind: "done", line: "Answered Keep both in Grok Bot", mine: false });
    expect(view({ ask: choice({ answeredValue: "Keep both" }), interrupt: undefined })).toMatchObject({ line: "Answered Keep both in Grok Bot", mine: false });
  });

  it("says so when the provider no longer had the ask, and never that it was answered (DECISIONS 286)", () => {
    const words = "Grok Bot no longer has this request: it was answered or expired there, so your answer changed nothing. Open it in Grok Bot to see how it ended.";
    const gone = choice({
      kind: "auto-review-approval",
      actions: [],
      answeredBy: create(AskAnsweredBySchema, { ...by(AskAction.APPROVE, Client.DESKTOP, ActionState.REJECTED), gone: words }),
    });
    expect(view({ ask: gone, interrupt: undefined })).toEqual({ kind: "done", line: words, mine: false });
    // The answer this tab sent, refused: the same line once the ask is closed.
    const mine = local({ phase: "rejected", error: words, action: AskAction.APPROVE });
    expect(view({ ask: gone, interrupt: undefined, local: mine })).toEqual({ kind: "done", line: words, mine: false });
    // Answered in the provider later: that wins.
    const later = choice({ kind: "auto-review-approval", actions: [], answeredBy: gone.answeredBy, answeredValue: "Approved" });
    expect(view({ ask: later, interrupt: undefined })).toMatchObject({ line: "Answered Approved in Grok Bot" });
  });

  it("names each place an answer comes from", () => {
    expect([Client.DESKTOP, Client.BROWSER, Client.CLI, Client.PHONE, Client.COMPUTER, Client.UNSPECIFIED].map(fromClient)).toEqual([
      "from the desktop app",
      "from a browser",
      "from the terminal",
      "from your phone",
      "from another computer",
      "",
    ]);
  });

  it("puts what Semper knows of the risk in one line, and nothing when it knows nothing", () => {
    expect(riskLine(create(AskRiskSchema, { does: "Sends an email to dana@example.com.", undo: "An email cannot be taken back once it is sent." }))).toBe(
      "Sends an email to dana@example.com. An email cannot be taken back once it is sent.",
    );
    expect(riskLine(create(AskRiskSchema, { money: "Amount: $12.00" }))).toBe("Amount: $12.00");
    expect(riskLine(undefined)).toBe("");
  });
});

describe("an answer the agent picks up from Semper", () => {
  const held: LocalAnswer = { interruptId: "i1", entryId: "e1", action: AskAction.CHOOSE, label: "Merge", values: ["merge"], phase: "confirmed", error: "", note: NOTE_HELD, at: today(8, 1) } as LocalAnswer;
  const line = (local: LocalAnswer | undefined) => {
    const v = askView({ ask: choice(), interrupt: undefined, local, readAt: 0, provider: "Claude Duet" });
    return v.kind === "done" ? v.line : v.kind;
  };

  it("says it waits, until the agent has it", () => {
    expect(line(held)).toBe(`You answered Merge. ${NOTE_HELD}`);
    expect(line(handedOver(held))).toBe("You answered Merge");
  });

  it("keeps any other note", () => {
    expect(handedOver({ ...held, note: "Nothing was running." })?.note).toBe("Nothing was running.");
    expect(handedOver(undefined)).toBeUndefined();
  });
});
