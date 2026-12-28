// What waits for you: order (ARCHITECTURE 8.5) and the words on each row.
import { AskAction, InterruptKind, InterruptState, type GetSnapshotResponse, type Interrupt } from "../gen/semper/v1/semper_pb";
import { isAway } from "./agents";
import type { LightState } from "./lights";
import { providerName, toDate, toMs } from "./proto";
import { inAppLine } from "./connector";
import { providerOf } from "./handoff";
import { ago, dayClock, inFuture } from "./time";

const KIND_PRIORITY: Partial<Record<InterruptKind, number>> = {
  [InterruptKind.APPROVAL]: 0,
  [InterruptKind.MISSED_DUTY]: 1,
  [InterruptKind.QUESTION]: 2,
  [InterruptKind.FAILED_RUN]: 3,
  [InterruptKind.PROVIDER_DOWN]: 4,
  [InterruptKind.HOOK]: 5,
};

function priority(kind: InterruptKind): number {
  return KIND_PRIORITY[kind] ?? 5;
}

/** Whether the agent said that its question is urgent. Its own word, so it only moves the item up and tells the person sooner. */
export function isUrgent(it: Interrupt): boolean {
  return detail(it, "urgency") === "high";
}

/** Deadline ascending with no deadline last, then what the agent calls urgent, then kind, then oldest first. Returns a new list. */
export function orderInterrupts(list: readonly Interrupt[]): Interrupt[] {
  return [...list].sort((a, b) => {
    const da = toMs(a.deadlineAt) ?? Number.POSITIVE_INFINITY;
    const db = toMs(b.deadlineAt) ?? Number.POSITIVE_INFINITY;
    if (da !== db) return da < db ? -1 : 1;
    const ua = isUrgent(a);
    if (ua !== isUrgent(b)) return ua ? -1 : 1;
    const ka = priority(a.kind);
    const kb = priority(b.kind);
    if (ka !== kb) return ka - kb;
    const ca = toMs(a.createdAt) ?? 0;
    const cb = toMs(b.createdAt) ?? 0;
    if (ca !== cb) return ca - cb;
    return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
  });
}

function isWaitingState(i: Interrupt): boolean {
  return i.state === InterruptState.OPEN || i.state === InterruptState.RESOLVING;
}

/**
 * The rows of "Waiting for you": open and resolving items, soonest first.
 * Snoozed ones stay hidden. What an agent on a platform that is not connected
 * asked before is apart (waitingApart): nobody can answer it from here.
 */
export function waiting(snap: GetSnapshotResponse): Interrupt[] {
  return orderInterrupts(inReach(snap).filter(isWaitingState));
}

/** Every item but those of agents on a platform that is not connected. */
export function inReach(snap: Pick<GetSnapshotResponse, "bots" | "interrupts">): Interrupt[] {
  const away = new Set(snap.bots.filter(isAway).map((b) => b.botKey));
  return snap.interrupts.filter((i) => !away.has(i.botKey));
}

/** What agents on one platform asked before Semper stopped reading it. */
export interface ApartItems {
  provider: string;
  /** Newest first. */
  items: Interrupt[];
  /** When the newest came. */
  last: Date | undefined;
}

/** What waits on platforms that are not connected, by platform (DECISIONS 321). It may be answered already. */
export function waitingApart(snap: GetSnapshotResponse): ApartItems[] {
  const away = new Map(snap.bots.filter(isAway).map((b) => [b.botKey, b.provider]));
  const by = new Map<string, Interrupt[]>();
  for (const i of snap.interrupts) {
    const provider = away.get(i.botKey);
    if (provider === undefined || !isWaitingState(i)) continue;
    by.set(provider, [...(by.get(provider) ?? []), i]);
  }
  return [...by].map(([provider, list]) => {
    const items = [...list].sort((a, b) => (toMs(b.createdAt) ?? 0) - (toMs(a.createdAt) ?? 0));
    return { provider, items, last: toDate(items[0]?.createdAt) };
  });
}

export function rowLight(it: Interrupt): LightState {
  switch (it.kind) {
    case InterruptKind.MISSED_DUTY:
      return "missed";
    case InterruptKind.FAILED_RUN:
      return "failed";
    case InterruptKind.PROVIDER_DOWN:
      return "quiet";
    case InterruptKind.HOOK:
      // A hook's send that failed is broken; one that waits, paused itself, or a signed-out mailbox needs you.
      return it.hook?.face === "failed" ? "failed" : "needs";
    default:
      return "needs";
  }
}

/** One of an item's details by its key, or "". */
function detail(it: Interrupt, key: string): string {
  return it.details.find((d) => d.key === key)?.value.trim() ?? "";
}

function sentence(text: string): string {
  const t = text.trim();
  if (!t) return t;
  const cap = t.charAt(0).toUpperCase() + t.slice(1);
  return /[.?!:]$/.test(cap) ? cap : `${cap}.`;
}

export interface InboxWords {
  /** What it needs, as a sentence. */
  what: string;
  /** What to do about it. */
  how: string;
}

/**
 * The words on an Inbox item. The daemon's title is the payload (what the
 * agent asked, the duty name, what failed); the frame comes from the kind.
 */
export function inboxWords(it: Interrupt, now: Date, dutyName?: string): InboxWords {
  const title = it.title.trim();
  switch (it.kind) {
    case InterruptKind.APPROVAL: {
      const ask = it.ask;
      const prompt = title || ask?.prompt.trim() || "";
      const provider = providerOf(it.botKey);
      const app = providerName(provider) || "its app";
      // An approval that waits in the agent's own app is given there (DECISIONS 202).
      const inApp = inAppLine(provider, ask?.details);
      const can = !inApp && (ask?.actions.some((a) => a === AskAction.CHOOSE || a === AskAction.APPROVE || a === AskAction.CUSTOM) ?? false);
      // What Semper can do comes from the ask; one without actions is answered in the agent's app.
      // Past a deadline that is only Semper's guess, the answer may come too late (DECISIONS 273).
      const late = `It may have expired: ${app} may refuse the answer.`;
      const how = can ? (mayHaveExpired(it, now) ? late : "Answer it here or in the thread.") : (inApp ?? (ask?.whyNot.trim() ? sentence(ask.whyNot) : `Answer it in ${app}.`));
      return { what: prompt ? sentence(prompt) : `Needs you in ${app}.`, how };
    }
    case InterruptKind.MISSED_DUTY: {
      const name = dutyName || title;
      const due = toDate(it.dutyDueAt);
      return {
        what: name ? `Missed a deadline: ${sentence(name)}` : "Missed a deadline.",
        how: due ? `No run reported back in time. It was due ${dayClock(due, now)}.` : "No run reported back in time.",
      };
    }
    case InterruptKind.QUESTION:
      return title
        ? { what: sentence(title), how: "Reply in the thread." }
        : { what: "It is blocked and did not say why.", how: "Ask it in the thread." };
    case InterruptKind.FAILED_RUN:
      return {
        what: title ? `Failed: ${sentence(title)}` : "A run failed and did not say why.",
        // Runs the platform itself could not do (DECISIONS 322): the agent has nothing to add, and the item goes when they work.
        how: it.details[0]?.key === "Why" ? `This clears by itself when ${it.details.length > 2 ? "they work" : "it works"} again.` : "Ask what happened in the thread.",
      };
    case InterruptKind.HOOK:
      // A hook (DECISIONS 218): the daemon's title says what happened, its details what to do.
      return {
        what: title ? sentence(title) : "A hook needs you.",
        how: detail(it, "What to do") || detail(it, "Why it waits") || "Open the agent's Details, Hooks.",
      };
    case InterruptKind.PROVIDER_DOWN:
      // Only a lost sign-in comes here (DECISIONS 132): the title says what to do, and it goes away by itself.
      return { what: title ? sentence(title) : "Semper cannot sign in right now.", how: "This goes away by itself once Semper can sign in again." };
    default:
      return { what: title ? sentence(title) : "Needs you.", how: "Open the thread." };
  }
}

/**
 * Whether an item is past a deadline that is only Semper's guess: the
 * platform did not say when it gives up. Semper does not know it ended:
 * the provider may still take the answer, or refuse it (DECISIONS 273).
 */
export function mayHaveExpired(it: Interrupt, now: Date): boolean {
  const deadline = toDate(it.deadlineAt);
  return !it.deadlineHard && deadline !== undefined && deadline.getTime() <= now.getTime();
}

/** The right side of a row: the deadline, the missed due time, when it failed, or how long it has waited, and that the agent calls it urgent. */
export function dueText(it: Interrupt, now: Date): string {
  const when = whenText(it, now);
  return isUrgent(it) ? ["urgent", when].filter(Boolean).join(", ") : when;
}

function whenText(it: Interrupt, now: Date): string {
  if (it.kind === InterruptKind.MISSED_DUTY) {
    const due = toDate(it.dutyDueAt);
    if (due) return `missed ${dayClock(due, now)}`;
  }
  const deadline = toDate(it.deadlineAt);
  if (deadline && it.deadlineHard) {
    // The provider's own: it gives up then, and Semper ends the item at it.
    return deadline.getTime() <= now.getTime() ? `expired ${dayClock(deadline, now)}` : `expires ${inFuture(deadline, now)}`;
  }
  if (deadline && deadline.getTime() > now.getTime()) return `may expire ${inFuture(deadline, now)}`;
  const created = toDate(it.createdAt);
  if (!created) return "";
  // Nothing waits in a run that failed: what counts is when it did.
  if (it.kind === InterruptKind.FAILED_RUN) return `failed ${ago(created, now)}`;
  const ms = now.getTime() - created.getTime();
  if (ms < 60_000) return "just now";
  if (ms < 3_600_000) return `waiting ${Math.floor(ms / 60_000)} min`;
  return `waiting since ${dayClock(created, now)}`;
}

/** A line that starts with a capital, and ends as it came. */
export function capital(text: string): string {
  const t = text.trim();
  return t ? t.charAt(0).toUpperCase() + t.slice(1) : t;
}

/** What one open item asks, in a few words, for a preview line. */
export function askPreview(it: Interrupt, dutyName?: string): string {
  const title = it.title.trim();
  switch (it.kind) {
    case InterruptKind.MISSED_DUTY:
      return `Missed: ${dutyName || title || "a deadline"}`;
    case InterruptKind.FAILED_RUN:
      return title ? `Failed: ${title}` : "Failed";
    case InterruptKind.QUESTION:
      return title ? capital(title) : "Blocked, and did not say why";
    case InterruptKind.PROVIDER_DOWN:
      return title ? capital(title) : "Cannot be read right now";
    default:
      return title ? capital(title) : "Needs you";
  }
}
