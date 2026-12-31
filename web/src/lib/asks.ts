// Answering asks from Semper (AnswerAsk). The record of an answer you gave while
// it waits out the Undo window, goes out and lands, and what an ask card
// shows: the options, why Semper cannot act, or how your answer stands. Pure.
import type { MessageInitShape } from "@bufbuild/protobuf";
import {
  ActionState,
  AskAction,
  Client,
  InterruptState,
  type ActionStatus,
  type Ask,
  type AskAnsweredBy,
  type AskRisk,
  type AskForm,
  type AskOption,
  type Draft,
  type DraftEditSchema,
  type Interrupt,
} from "../gen/semper/v1/semper_pb";
import { providerOf } from "./handoff";
import { pickForm, type PickForm, type StepPicks } from "./picks";
import { NOTE_HELD, isReported } from "./official";
import { toDate } from "./proto";
import { clock } from "./time";

/** An email as you edited it, as Send carries it. */
export type DraftEditInit = MessageInitShape<typeof DraftEditSchema>;

export type AnswerPhase = "holding" | "queued" | "delivered" | "confirmed" | "rejected" | "unknown";

export interface LocalAnswer {
  interruptId: string;
  /** The ask's entry, to find the answer from the message that asked. */
  entryId: string;
  botKey: string;
  action: AskAction;
  values: string[];
  /** The option's label; empty for Skip. Several picks: their labels. */
  label: string;
  /** A typed answer beside the picks (a multi-select choice). */
  text?: string;
  /** Your picks in each step of a choice in steps (DECISIONS 097). */
  steps?: StepPicks[];
  /** Send on an email you edited: the email as it stood on screen. */
  draft?: DraftEditInit;
  /** The ask's version when you answered; the daemon refuses a stale one. */
  entryHash: string;
  clientRequestId: string;
  phase: AnswerPhase;
  /** When the phase last changed. */
  at: Date;
  /** While holding: when it goes out. */
  sendAt?: Date;
  error: string;
  /** What the provider said once it took the answer: a change whose words did not go (DECISIONS 167). */
  note?: string;
  /** Answered together with a run's other asks, in one review (DECISIONS 206): their shared id. */
  together?: string;
}

export type AnswerAction =
  | { type: "start"; answer: LocalAnswer }
  | { type: "release"; interruptId: string; at: Date }
  | { type: "undo"; interruptId: string }
  | { type: "status"; status: ActionStatus; at: Date }
  /** The call failed. `definite`: the daemon refused it; otherwise nobody knows if it was recorded. */
  | { type: "failed"; interruptId: string; error: string; definite: boolean; at: Date };

export function phaseOf(state: ActionState): AnswerPhase | undefined {
  switch (state) {
    case ActionState.QUEUED:
      return "queued";
    case ActionState.DELIVERED:
      return "delivered";
    case ActionState.CONFIRMED:
      return "confirmed";
    case ActionState.REJECTED:
      return "rejected";
    case ActionState.UNKNOWN:
      return "unknown";
    default:
      return undefined;
  }
}

// Events can arrive out of order; an answer never steps back.
const ORDER: Record<AnswerPhase, number> = { holding: 0, queued: 1, delivered: 2, confirmed: 3, rejected: 3, unknown: 3 };

export function answersReducer(list: readonly LocalAnswer[], action: AnswerAction): LocalAnswer[] {
  switch (action.type) {
    case "start":
      // One answer per ask: a new one replaces a refused or settled one.
      return [...list.filter((a) => a.interruptId !== action.answer.interruptId), action.answer];
    case "release":
      return list.map((a) =>
        a.interruptId === action.interruptId && a.phase === "holding" ? { ...a, phase: "queued", sendAt: undefined, at: action.at } : a,
      );
    case "undo":
      return list.filter((a) => !(a.interruptId === action.interruptId && a.phase === "holding"));
    case "status": {
      const s = action.status;
      const next = phaseOf(s.state);
      if (!next) return [...list];
      return list.map((a) => {
        if (a.clientRequestId !== s.clientRequestId || a.phase === "holding" || a.phase === "confirmed") return a;
        if (ORDER[next] < ORDER[a.phase]) return a;
        return { ...a, phase: next, error: next === "rejected" ? s.error : "", note: s.note || a.note, at: action.at };
      });
    }
    case "failed":
      return list.map((a) =>
        a.interruptId === action.interruptId && a.phase !== "confirmed"
          ? { ...a, phase: action.definite ? "rejected" : "unknown", error: action.error, at: action.at }
          : a,
      );
  }
}

export type AskView =
  /**
   * Semper can answer: the options, approve or deny (Allow this time on a
   * connect request), send or discard a draft, Skip when allowed. `reply`:
   * words go to the agent as a reply to the ask; `change`: a no that carries
   * them (DECISIONS 167). `askKind` is the ask's kind; `draft` the draft it
   * would send.
   */
  | {
      kind: "choose";
      askKind: string;
      options: AskOption[];
      skip: boolean;
      reply: boolean;
      change: boolean;
      approve: boolean;
      deny: boolean;
      send: boolean;
      discard: boolean;
      draft?: Draft;
      note: string;
      /** A choice with several picks or in steps: its steps as toggles, and one Send answer (DECISIONS 097). */
      form?: PickForm;
      /** A sign-in form, or a secret to give: its fields, filled in here and sent straight on. */
      signIn: boolean;
      giveSecret: boolean;
      fill?: AskForm;
    }
  /** Semper cannot answer here: why, in one line; the draft or the form, when it is one; Skip when it can still say no; words when the agent takes them (DECISIONS 167). */
  | { kind: "cannot"; why: string; reply: boolean; change: boolean; skip?: boolean; draft?: Draft; fill?: AskForm }
  /** Your answer waits out the Undo window; the options stay, yours selected (the steps too, with `form`; the form you filled, with `fill`; the draft, locked, with `draft`). */
  | { kind: "holding"; answer: LocalAnswer; options: AskOption[]; form?: PickForm; fill?: AskForm; draft?: Draft }
  /** An answer is on its way: the chosen option (its value) among the options; with `form`, your picks as one line. */
  | { kind: "pending"; label: string; value: string; options: AskOption[]; form?: PickForm }
  /** Answered, here or in the provider's app; when, if Semper knows. */
  | { kind: "done"; line: string; mine: boolean; at?: Date }
  /** Semper could not tell whether the answer went through. */
  | { kind: "unknown"; line: string }
  /** It no longer waits, and Semper does not know the answer. */
  | { kind: "closed" };

const OPEN = new Set([InterruptState.OPEN, InterruptState.RESOLVING, InterruptState.SNOOZED]);

function clean(text: string): string {
  return text.trim().replace(/\.$/, "");
}

/** The label of Approve: once, or this time only on a connect request (DECISIONS 076). */
export function approveLabel(askKind: string): string {
  return askKind === "connect" ? "Allow this time" : "Approve once";
}

/** One line for an answer you gave, once it landed or while Semper waits to see it. */
export function mineLine(a: Pick<LocalAnswer, "action" | "label"> & { draft?: unknown }): string {
  switch (a.action) {
    case AskAction.SKIP:
      return "You skipped it";
    case AskAction.SEND_DRAFT:
      return a.draft ? "You sent your edited draft" : "You sent the draft";
    case AskAction.DISCARD:
      return "You discarded the draft";
    case AskAction.APPROVE:
      return a.label === approveLabel("connect") ? "You allowed it this time" : "You approved it once";
    case AskAction.DENY:
      return "You denied it";
    case AskAction.CHANGE:
      return "You asked for changes";
    case AskAction.SIGN_IN:
      return a.label === "Sending the form" ? "You sent the form" : "You signed in";
    case AskAction.GIVE_SECRET:
      return "You sent the secret";
    default:
      return a.label ? `You answered ${a.label}` : "You answered";
  }
}

/** Semper fills in this ask's form here: a sign-in or a secret it can send. */
function fillable(ask: Ask | undefined): boolean {
  return (ask?.actions ?? []).some((x) => x === AskAction.SIGN_IN || x === AskAction.GIVE_SECRET);
}

/** Your answer once the agent has it: it no longer waits in Semper, and the message under it says when it went. */
export function handedOver(a: LocalAnswer | undefined): LocalAnswer | undefined {
  return a?.note === NOTE_HELD ? { ...a, note: "" } : a;
}

function mine(a: LocalAnswer): AskView {
  return { kind: "done", line: a.note ? `${mineLine(a)}. ${a.note}` : mineLine(a), mine: true, at: a.at };
}

function actionsView(ask: Ask | undefined, provider: string, note: string): AskView {
  const actions = ask?.actions ?? [];
  const form = actions.includes(AskAction.CHOOSE) ? pickForm(ask) : undefined;
  const choose = actions.includes(AskAction.CHOOSE) && !form && (ask?.options.length ?? 0) > 0;
  const approve = actions.includes(AskAction.APPROVE);
  const send = actions.includes(AskAction.SEND_DRAFT);
  const discard = actions.includes(AskAction.DISCARD);
  const reply = actions.includes(AskAction.REPLY);
  const change = actions.includes(AskAction.CHANGE);
  const signIn = actions.includes(AskAction.SIGN_IN) && ask?.form !== undefined;
  const giveSecret = actions.includes(AskAction.GIVE_SECRET) && ask?.form !== undefined;
  if (choose || form || approve || send || discard || signIn || giveSecret) {
    return {
      kind: "choose",
      askKind: ask?.kind ?? "",
      options: choose ? (ask?.options ?? []) : [],
      skip: actions.includes(AskAction.SKIP),
      reply,
      change,
      approve,
      deny: actions.includes(AskAction.DENY),
      send,
      discard,
      draft: ask?.draft,
      note,
      form,
      signIn,
      giveSecret,
      fill: signIn || giveSecret ? ask?.form : undefined,
    };
  }
  const skip = actions.includes(AskAction.SKIP);
  return { kind: "cannot", why: ask?.whyNot.trim() || `Answer it in ${provider}.`, reply, change, ...(skip ? { skip } : {}), draft: ask?.draft, fill: ask?.form };
}

interface ViewInput {
  /** The ask as the message or the Inbox item carries it. */
  ask: Ask | undefined;
  /** The ask's interrupt while it is in the snapshot (open, snoozed or resolving). */
  interrupt: Interrupt | undefined;
  /** Your answer from this tab, if any. */
  local: LocalAnswer | undefined;
  /** When Semper last read the asks (ms): a later read settles an unknown answer. */
  readAt: number;
  /** "Hermes". */
  provider: string;
}

/** What an ask card shows. */
export function askView({ ask, interrupt, local, readAt, provider }: ViewInput): AskView {
  const open = interrupt !== undefined && OPEN.has(interrupt.state);
  const live = interrupt?.ask ?? ask;
  const options = live?.options ?? [];
  const form = pickForm(live);
  const answered = live?.answeredValue.trim() ?? "";
  const skipped = live?.skipped ?? false;

  if (local) {
    switch (local.phase) {
      case "holding":
        // The form stays in view only where Semper fills it in; a form it hands off is not drawn as boxes.
        return { kind: "holding", answer: local, options, form, fill: fillable(live) ? live?.form : undefined, draft: live?.draft };
      case "queued":
      case "delivered":
        // A read that shows it answered, or no longer waiting, is as good as a confirmation.
        if (answered || skipped || !open) return mine(local);
        return { kind: "pending", label: local.label, value: local.values[0] ?? "", options, form };
      case "confirmed":
        return mine(local);
      case "unknown": {
        // Never offer the options again until a read after this shows the ask still open.
        // The refresh after the answer starts once it is recorded (lib/answers.tsx) and replaces
        // any read already on its way, so a read that ends in the same millisecond still counts.
        const checked = readAt >= local.at.getTime() && open && !interrupt.pending && !answered && !skipped;
        if (!checked) return { kind: "unknown", line: `Semper could not confirm. Check in ${provider} before answering again.` };
        return actionsView(live, provider, unclearNote(interrupt));
      }
      case "rejected":
        if (open && !answered && !skipped) return actionsView(live, provider, `Not answered: ${clean(local.error) || `${provider} refused it`}.`);
        break;
    }
  }

  // An answer in flight from elsewhere: another tab, or this one before a reload.
  const pending = open && !local ? interrupt.pending : undefined;
  const pendingPhase = pending ? phaseOf(pending.state) : undefined;
  if (pendingPhase === "queued" || pendingPhase === "delivered") return { kind: "pending", label: "", value: "", options, form };
  if (pendingPhase === "unknown") return { kind: "unknown", line: `Semper could not confirm. Check in ${provider} before answering again.` };

  // An answer Semper sent for you, once it is no longer waiting: yours, when and from where (DECISIONS 207).
  const by = live?.answeredBy;
  if (by && (!open || answered || skipped) && by.state !== ActionState.REJECTED && by.state !== ActionState.UNKNOWN) {
    return { kind: "done", line: answeredByLine(by, live?.kind ?? "", answered), mine: true };
  }
  if (answered) return { kind: "done", line: `Answered ${answered} in ${provider}`, mine: false };
  // The program that asked ended it itself (DECISIONS 359).
  if (skipped && live?.status === "taken_back") return { kind: "done", line: "Taken back: it needs no answer any more", mine: false };
  if (skipped) return { kind: "done", line: `Skipped in ${provider}`, mine: false };
  // Your answer reached the provider, which no longer had the ask: it says so, never that it was answered (DECISIONS 286).
  if (!open && by?.gone) return { kind: "done", line: by.gone, mine: false };
  if (!open) return { kind: "closed" };
  if (pendingPhase === "rejected" && pending) return actionsView(live, provider, `Not answered: ${clean(pending.error) || `${provider} refused it`}.`);
  // The answer was from another window, or from this one before a reload.
  return actionsView(live, provider, by?.state === ActionState.UNKNOWN ? unclearNote(interrupt) : "");
}

/**
 * Over the answers, when Semper could not tell if your last one arrived. An
 * agent that reports to Semper asks only here, so that its ask is still open
 * says nothing of what the agent got, and the same yes twice could do a thing
 * twice.
 */
function unclearNote(interrupt: Interrupt): string {
  if (isReported(providerOf(interrupt.botKey))) return "Semper cannot tell if your last answer arrived. Check what the agent did before you answer again.";
  return "Semper could not confirm your last answer, and the ask is still open. You can answer again.";
}

/** Where a command came from, in words (DECISIONS 207); empty when Semper does not know. */
export function fromClient(c: Client): string {
  switch (c) {
    case Client.DESKTOP:
      return "from the desktop app";
    case Client.BROWSER:
      return "from a browser";
    case Client.CLI:
      return "from the terminal";
    case Client.PHONE:
      return "from your phone";
    case Client.COMPUTER:
      return "from another computer";
  }
  return "";
}

const BY_WORDS: Partial<Record<AskAction, string>> = {
  [AskAction.APPROVE]: "Approved",
  [AskAction.DENY]: "Denied",
  [AskAction.SKIP]: "Skipped",
  [AskAction.SEND_DRAFT]: "Sent",
  [AskAction.DISCARD]: "Discarded",
  [AskAction.CHANGE]: "Changes asked for",
  [AskAction.SIGN_IN]: "Signed in",
  [AskAction.GIVE_SECRET]: "Secret sent",
};

/** "Approved by you at 02:14 from the desktop app": an answer Semper sent for you. */
export function answeredByLine(by: AskAnsweredBy, askKind: string, answered: string): string {
  const verb = by.action === AskAction.APPROVE && askKind === "connect" ? "Allowed this time" : (BY_WORDS[by.action] ?? "Answered");
  const at = toDate(by.at);
  const line = [`${verb} by you${at ? ` at ${clock(at)}` : ""}`, fromClient(by.client)].filter(Boolean).join(" ");
  return by.action === AskAction.CHOOSE && answered ? `${line}: ${answered}` : line;
}

/**
 * What saying yes does and to whom, whether it can be undone and the money,
 * as Semper knows them from the ask (DECISIONS 209). Empty when it knows none.
 */
export function riskLine(risk: AskRisk | undefined): string {
  return risk ? [risk.does, risk.undo, risk.money].filter(Boolean).join(" ") : "";
}

/** The interrupt that holds an ask, by its entry. */
export function interruptFor(interrupts: readonly Interrupt[], entryId: string): Interrupt | undefined {
  return interrupts.find((i) => i.ask?.entryId === entryId);
}
