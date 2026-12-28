// Hooks in words and lights (DECISIONS 218): a hook's state, its rule, what
// turning it on agrees to, and what happened to each event in its log. Pure.
import { HookInclude, HookKind, HookState, type Hook, type HookEvent, type Mailbox } from "../gen/semper/v1/semper_pb";
import type { LightState } from "./lights";
import { toDate } from "./proto";
import { ago } from "./time";

/** Paused by itself: Semper saw too many at once, or its sends kept failing. It needs you. */
function pausedItself(h: Hook): boolean {
  return h.state === HookState.PAUSED && (h.pausedReason === "burst" || h.pausedReason === "failures");
}

/** On is a streak; off or paused by you is hollow; paused by itself is broken; anything waiting needs you. */
export function hookLight(h: Hook): LightState {
  if (h.waiting > 0) return "needs";
  if (pausedItself(h)) return "failed";
  return h.state === HookState.ON ? "ran" : "quiet";
}

const PAUSED_WORDS: Record<string, string> = {
  all: "Paused with every hook",
  burst: "Paused itself: too many at once",
  failures: "Paused itself: sends kept failing",
};

export function hookStateWords(h: Hook): string {
  switch (h.state) {
    case HookState.ON:
      return "On";
    case HookState.PAUSED:
      return PAUSED_WORDS[h.pausedReason] ?? "Paused";
    default:
      return "Off";
  }
}

function anyOf(list: readonly string[]): string {
  if (list.length <= 1) return list[0] ?? "";
  return `${list.slice(0, -1).join(", ")} or ${list[list.length - 1]}`;
}

/** The rule in one line: "Email to you@example.org from acme.com, with receipt or invoice". */
export function ruleWords(h: Hook): string {
  const r = h.rule;
  const words = r?.words ?? [];
  if (h.kind === HookKind.WEBHOOK) {
    return words.length > 0 ? `Signed deliveries with ${anyOf(words)}` : "Every signed delivery to its address";
  }
  const from = r?.from ?? [];
  const except = r?.except ?? [];
  const parts = [`Email to ${h.mailboxAddress || "its mailbox"} from ${from.length > 0 ? anyOf(from) : "anyone"}${except.length > 0 ? ` but ${anyOf(except)}` : ""}`];
  if (r?.folder) parts.push(`in ${r.folder}`);
  if (words.length > 0) parts.push(`with ${anyOf(words)}`);
  if (r?.anyThread) parts.push("replies too");
  return parts.join(", ");
}

/** "Last fired 20 min ago, 2 today", or "Never fired". */
export function firedWords(h: Hook, now: Date): string {
  const at = toDate(h.lastFiredAt);
  if (!at) return "Never fired";
  return h.firedToday > 0 ? `Last fired ${ago(at, now)}, ${h.firedToday} today` : `Last fired ${ago(at, now)}`;
}

/**
 * What turning a hook on agrees to (DECISIONS 218, which amends DESIGN
 * principle 5): it sends without asking, but only what its rule matches, to
 * the one agent it names, within its cap; it never answers or approves.
 */
export function consentWords(h: Hook, agent: string): string {
  const cap = h.limits?.perDay ?? 0;
  const first = h.confirmationsLeft > 0 ? ` The next ${h.confirmationsLeft} matches still wait for your click.` : "";
  return (
    `${h.name} sends to ${agent} without asking each time: only what its rule matches, at most ${cap} a day. ` +
    `Each send shows in the thread as started by this hook. It never answers an ask and never approves anything.${first}`
  );
}

export function includeWords(i: HookInclude): string {
  switch (i) {
    case HookInclude.WHOLE:
      return "The whole message";
    case HookInclude.WHO_AND_WHAT:
      return "Who it is from and the subject";
    default:
      return "The first lines";
  }
}

/** A list as typed: split on commas and new lines, trimmed, without blanks or repeats. */
export function listOf(text: string): string[] {
  const out: string[] = [];
  for (const part of text.split(/[,\n]/)) {
    const t = part.trim();
    if (t && !out.includes(t)) out.push(t);
  }
  return out;
}

function waits(e: HookEvent): boolean {
  return (e.decision === "confirm" || e.decision === "held") && !e.firedAt && !e.dropped && !e.failed;
}

/** An event as a light: sent, failed, waiting for you, or quiet (skipped or dropped). */
export function eventLight(e: HookEvent): LightState {
  if (e.failed) return "failed";
  if (e.dropped || e.decision === "skipped") return "quiet";
  if (waits(e)) return "needs";
  return e.firedAt ? "ran" : "working";
}

/** What happened to one event, in a few words. */
export function eventWords(e: HookEvent): string {
  if (e.failed) return `Could not send: ${e.failed}`;
  if (e.dropped) return "Dropped";
  if (e.decision === "skipped") return e.reason ? `Skipped: ${e.reason}` : "Skipped";
  if (e.firedAt) return e.firedBy === "person" ? "Sent by you" : "Sent by the hook";
  if (e.decision === "held") return e.reason ? `Held: ${e.reason}` : "Held";
  if (e.decision === "confirm") return "Waits for your click";
  return "Sending";
}

/** Whether an event still waits for a click: Send or Drop. */
export function eventWaits(e: HookEvent): boolean {
  return waits(e);
}

/** The run divider's words for a run a hook started: "Hook: Receipts", or "Hook" once it is gone. */
export function triggerOf(hookId: string, names: ReadonlyMap<string, string>): string | undefined {
  if (!hookId) return undefined;
  const name = names.get(hookId);
  return name ? `Hook: ${name}` : "Hook";
}

/** A mailbox as a light: watching is a streak, connecting still going, signed out needs you, out of reach broken. */
export function mailboxLight(m: Mailbox): LightState {
  switch (m.state) {
    case "watching":
      return "ran";
    case "connecting":
      return "working";
    case "signed_out":
      return "needs";
    case "offline":
      return "failed";
    default:
      return "quiet";
  }
}

/** What Semper is doing with a mailbox, in a few words. */
export function mailboxStateWords(m: Mailbox): string {
  switch (m.state) {
    case "watching":
      return m.mode === "poll" ? "Watching: checks every 30 s" : "Watching: new mail shows at once";
    case "connecting":
      return "Connecting";
    case "signed_out":
      return "Signed out: make a new app password and connect again";
    case "offline":
      return "Can't reach the mail server. Trying again";
    case "no_hooks":
      return "No hook is on, so Semper is not signed in";
    default:
      return "Not watched";
  }
}
