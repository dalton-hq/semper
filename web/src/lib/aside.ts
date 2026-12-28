// Not now and Dismiss (DECISIONS 026): what you set aside in this tab while
// it waits out the Undo window, goes to the daemon and lands, and the words
// for each step. Both stay in Semper: Not now hides an item for 1 h and never
// sends a deny; Dismiss never answers an ask in the provider. Pure.
import { InterruptKind, InterruptState, type Interrupt } from "../gen/semper/v1/semper_pb";
import { dayClock } from "./time";

/** Not now, Dismiss, or Mark as done (a Dismiss that counts a missed deadline as met). */
export type AsideKind = "snooze" | "dismiss" | "done";

export type AsidePhase = "holding" | "sending" | "sent" | "failed";

/** How long Not now hides an item. */
export const NOT_NOW_MS = 3_600_000;

export interface LocalAside {
  interruptId: string;
  botKey: string;
  kind: AsideKind;
  /** An ask: Dismiss says the provider still shows it. */
  isAsk: boolean;
  phase: AsidePhase;
  /** When the phase last changed. */
  at: Date;
  /** While holding: when it goes to the daemon. */
  sendAt?: Date;
  /** A snooze that landed: when the item comes back. */
  until?: Date;
  error: string;
}

export type AsideAction =
  | { type: "start"; aside: LocalAside }
  | { type: "release"; interruptId: string; at: Date }
  | { type: "undo"; interruptId: string }
  | { type: "sent"; interruptId: string; at: Date; until?: Date }
  | { type: "failed"; interruptId: string; at: Date; error: string };

/**
 * The buttons. Not now says how long, so it does not read like an agent's own
 * "Not now" option, which answers the agent (DECISIONS 056).
 */
export const ASIDE_WORDS: Record<AsideKind, string> = { snooze: "Not now (1 h)", dismiss: "Dismiss", done: "Mark as done" };

/** The keys on a focused item (PLAN T2.2): S Not now, X Dismiss, M Mark as done. */
export const ASIDE_KEYS: Record<AsideKind, string> = { snooze: "S", dismiss: "X", done: "M" };

const SETTABLE = new Set([InterruptState.OPEN, InterruptState.SNOOZED]);

/** What you can set aside on an item, in the order the buttons show. */
export function asideActions(it: Interrupt): AsideKind[] {
  if (!SETTABLE.has(it.state) || it.kind === InterruptKind.PROVIDER_DOWN) return [];
  // A hook's match that waits is settled by Send or Drop; Dismiss would leave it waiting with no item (DECISIONS 218).
  if (it.kind === InterruptKind.HOOK && (it.hook?.face === "confirm" || it.hook?.face === "held")) return ["snooze"];
  return it.kind === InterruptKind.MISSED_DUTY ? ["snooze", "done", "dismiss"] : ["snooze", "dismiss"];
}

/** The action a key starts on a focused item, if it offers it. */
export function asideForKey(key: string, it: Interrupt): AsideKind | undefined {
  const k = key.toUpperCase();
  return asideActions(it).find((a) => ASIDE_KEYS[a] === k);
}

export function asideReducer(list: readonly LocalAside[], action: AsideAction): LocalAside[] {
  switch (action.type) {
    case "start":
      return [...list.filter((a) => a.interruptId !== action.aside.interruptId), action.aside];
    case "release":
      return list.map((a) => (a.interruptId === action.interruptId && a.phase === "holding" ? { ...a, phase: "sending", sendAt: undefined, at: action.at } : a));
    case "undo":
      return list.filter((a) => !(a.interruptId === action.interruptId && a.phase === "holding"));
    case "sent":
      return list.map((a) => (a.interruptId === action.interruptId && a.phase === "sending" ? { ...a, phase: "sent", at: action.at, until: action.until } : a));
    case "failed":
      return list.map((a) => (a.interruptId === action.interruptId && a.phase === "sending" ? { ...a, phase: "failed", at: action.at, error: action.error } : a));
  }
}

const HOLD_VERB: Record<AsideKind, string> = { snooze: "Not now", dismiss: "Dismissing", done: "Marking as done" };

/** "Not now in 4 s", while it holds. */
export function asideHoldLine(a: LocalAside, now: Date): string {
  const left = a.sendAt ? Math.max(1, Math.ceil((a.sendAt.getTime() - now.getTime()) / 1000)) : 0;
  return `${HOLD_VERB[a.kind]} in ${left} s`;
}

/** "Not now in 5 seconds. Undo takes it back.", for screen readers when it starts. */
export function asideHoldSpoken(a: LocalAside): string {
  const whole = a.sendAt ? Math.round((a.sendAt.getTime() - a.at.getTime()) / 1000) : 0;
  return `${HOLD_VERB[a.kind]} in ${whole} seconds. Undo takes it back.`;
}

const FAILED: Record<AsideKind, string> = { snooze: "Not set aside", dismiss: "Not dismissed", done: "Not marked as done" };

/** One line once it landed, or why it did not. */
export function asideDoneLine(a: LocalAside, now: Date, provider: string): string {
  if (a.phase === "failed") return `${FAILED[a.kind]}: ${a.error.trim().replace(/\.$/, "") || "Semper did not answer"}.`;
  switch (a.kind) {
    case "snooze":
      return a.until ? `Not now. It comes back at ${dayClock(a.until, now)}.` : "Not now. It comes back in 1 h.";
    case "dismiss":
      return a.isAsk ? `Dismissed in Semper. ${provider} still shows it.` : "Dismissed.";
    case "done":
      return "Marked as done.";
  }
}

/**
 * Items set aside after the last read: the daemon took the command, so they
 * leave the list now. The next read shows the daemon's own state, so a snooze
 * that ended brings its item back.
 */
export function hiddenBySetAside(list: readonly LocalAside[], readAt: number): Set<string> {
  return new Set(list.filter((a) => a.phase === "sent" && a.at.getTime() > readAt).map((a) => a.interruptId));
}
