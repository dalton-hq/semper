// Notifications for what needs you (DESIGN 10, PLAN T2.5): which items, when,
// and the words. Pure: the hook in lib/notifications.tsx feeds it each
// snapshot and the clock, and shows what it returns.
//
// Rules:
// - Only what is new, and a snoozed item when its snooze ends: Not now means
//   "remind me later" (DECISIONS 057). New is what the memory a browser keeps
//   does not have (toMemory), so what came while Semper was closed counts too.
//   With no memory the first snapshot is the baseline.
// - Only open asks, missed deadlines, questions and failed runs, and a sign-in
//   that expired. Never one that is snoozed, resolving, or gone.
// - Never one seen on screen: the window showed it while it had focus. For a
//   snooze that ends, what counts is whether it is on screen when it comes back.
// - Per agent: the first new item starts a minute of gathering, so a burst is
//   one notification ("3 things need you"), and at most one every 2 minutes.
// - What the agent calls urgent does not wait for that minute.
// - Runs that failed a while before Semper heard of them, such as scripts at
//   night with Semper closed, are one notification for all agents, and it says
//   that they are from earlier (DECISIONS 385).
// - An ask you did not see on screen reminds you once more (DECISIONS 360):
//   after 2 hours, an urgent one after 15 minutes, and one that ends by itself
//   10 minutes before it does. What you saw is yours to leave.
// - A question Keep going marked as waiting long (its reminded_at set,
//   DECISIONS 290) reminds you once, unless it is on screen then.
// - A platform asking to connect (DECISIONS 283) notifies at once, each new
//   request on its own: its page waits for the person, and a newer request has
//   its own match word.
// - A platform's address changed (DECISIONS 287) notifies at once, once per
//   change: until the person gives it the new address, its agents cannot reach
//   Semper.
import { AskAction, InterruptKind, InterruptState, type ConnectionRequest, type ConnectorAddressChange, type Interrupt } from "../gen/semper/v1/semper_pb";
import { addressChangeText } from "./addressChanges";
import { requestText } from "./connectionRequests";
import { namesInWords } from "./ask";
import { inboxWords, isUrgent } from "./interrupts";
import { toDate, toMs } from "./proto";
import { dayClock } from "./time";

/** How long the first new item from an agent waits for others before it shows. */
export const NOTIFY_GATHER_MS = 60_000;
/** At most one notification per agent in this time. */
export const NOTIFY_EVERY_MS = 120_000;
/** How long after its notification an ask you did not see reminds you, once. */
export const REMIND_MS = 2 * 3_600_000;
/** The same for one the agent calls urgent. */
export const REMIND_URGENT_MS = 15 * 60_000;
/** An ask that ends by itself reminds you this long before, when that is sooner. */
export const REMIND_BEFORE_END_MS = 10 * 60_000;
/** A run that failed this long before Semper showed it is from earlier. */
export const EARLIER_MS = 10 * 60_000;
/** With no memory: what waits longer than this is not news. */
const OLD_MS = 24 * 3_600_000;

export interface Note {
  /** The agent's key, or "provider". A newer note with the same group replaces the older. */
  group: string;
  title: string;
  body: string;
  /** Where a click opens. */
  path: string;
  ids: string[];
}

interface Group {
  pending: string[];
  /** Those of them that are reminders. */
  still?: string[];
  /** Something urgent is among them: they do not wait for others. */
  urgent?: boolean;
  firstAt: number;
  lastShownAt?: number;
}

export interface NotifyState {
  started: boolean;
  /** Every item any snapshot showed: only the others are new. */
  known: ReadonlySet<string>;
  /** Items the window showed while it had focus. */
  seen: ReadonlySet<string>;
  /** Items last seen snoozed: they remind you when they come back. */
  asleep: ReadonlySet<string>;
  /** Items that had their one reminder. */
  reminded: ReadonlySet<string>;
  /** When each item was last in a notification. */
  shown: ReadonlyMap<string, number>;
  groups: ReadonlyMap<string, Group>;
}

export interface NotifyInput {
  now: number;
  /** The snapshot's items: open, snoozed and resolving. */
  interrupts: readonly Interrupt[];
  /** Items on screen right now (see onScreenIds). */
  onScreen: ReadonlySet<string>;
  /** The switch in Settings. */
  enabled: boolean;
  /** A provider's sign-in expired: its item notifies too. */
  authExpired: boolean;
  /** Agent names by key. */
  names: ReadonlyMap<string, string>;
  /** "Hermes": the title of a provider's note. */
  provider: string;
  /** Platforms asking to connect, still waiting. */
  requests?: readonly ConnectionRequest[];
  /** Platforms whose address changed, still showing. */
  addressChanges?: readonly ConnectorAddressChange[];
}

export function initialNotifyState(): NotifyState {
  return { started: false, known: new Set(), seen: new Set(), asleep: new Set(), reminded: new Set(), shown: new Map(), groups: new Map() };
}

const MEMORY_VERSION = 1;

/**
 * What to keep for the next time the page opens, of the items that are still
 * there. One still waiting to be shown is left out, so it is new then, and one
 * that waits to remind has its reminder still to come.
 */
export function toMemory(state: NotifyState, there: readonly { id: string }[]): string {
  const groups = [...state.groups.values()];
  const reminds = new Set(groups.flatMap((g) => g.pending.filter((id) => g.still?.includes(id))));
  const waits = new Set(groups.flatMap((g) => g.pending).filter((id) => !reminds.has(id)));
  const ids = new Set(there.map((i) => i.id).filter((id) => !waits.has(id)));
  const keep = (set: ReadonlySet<string>) => [...set].filter((id) => ids.has(id)).sort();
  return JSON.stringify({
    v: MEMORY_VERSION,
    known: keep(state.known),
    seen: keep(state.seen),
    asleep: keep(state.asleep),
    reminded: keep(state.reminded).filter((id) => !reminds.has(id)),
    shown: Object.fromEntries([...state.shown].filter(([id]) => ids.has(id)).sort()),
  });
}

/** The state a memory was made of, or undefined for anything else. */
export function fromMemory(text: string | null | undefined): NotifyState | undefined {
  let m: unknown;
  try {
    m = JSON.parse(text ?? "");
  } catch {
    return undefined;
  }
  if (typeof m !== "object" || m === null) return undefined;
  const { v, known, seen, asleep, reminded, shown } = m as Record<string, unknown>;
  const ids = (x: unknown): x is string[] => Array.isArray(x) && x.every((id) => typeof id === "string");
  if (v !== MEMORY_VERSION || !ids(known) || !ids(seen) || !ids(asleep) || !ids(reminded)) return undefined;
  if (typeof shown !== "object" || shown === null || !Object.values(shown).every((t) => typeof t === "number")) return undefined;
  return {
    started: true,
    known: new Set(known),
    seen: new Set(seen),
    asleep: new Set(asleep),
    reminded: new Set(reminded),
    shown: new Map(Object.entries(shown as Record<string, number>)),
    groups: new Map(),
  };
}

const KINDS = new Set([InterruptKind.APPROVAL, InterruptKind.MISSED_DUTY, InterruptKind.QUESTION, InterruptKind.FAILED_RUN]);

/** Whether an item may notify at all, as it is now. */
export function notifiable(it: Interrupt, authExpired: boolean): boolean {
  if (it.state !== InterruptState.OPEN) return false;
  if (it.kind === InterruptKind.PROVIDER_DOWN) return authExpired;
  return KINDS.has(it.kind);
}

const PROVIDER_GROUP = "provider";
/** The one group of failures from earlier, whichever agent they are from. */
const EARLIER_GROUP = "earlier";
/** How many agents its notification names. */
const EARLIER_NAMES = 3;

function isEarlier(it: Interrupt, now: number): boolean {
  return it.kind === InterruptKind.FAILED_RUN && it.botKey !== "" && now - (toMs(it.createdAt) ?? now) > EARLIER_MS;
}

function groupOf(it: Interrupt): string {
  return it.botKey || PROVIDER_GROUP;
}

function dueAt(g: Group): number {
  return Math.max(g.firstAt + (g.urgent ? 0 : NOTIFY_GATHER_MS), g.lastShownAt === undefined ? 0 : g.lastShownAt + NOTIFY_EVERY_MS);
}

/** Whether an item is one the person answers, so it can wait too long. */
function waitsForAnswer(it: Interrupt): boolean {
  return it.state === InterruptState.OPEN && (it.kind === InterruptKind.APPROVAL || it.kind === InterruptKind.QUESTION);
}

/** When an ask that nobody saw reminds the person: `since` is when they were last told. */
function remindAt(it: Interrupt, since: number): number {
  const due = since + (isUrgent(it) ? REMIND_URGENT_MS : REMIND_MS);
  const end = it.deadlineHard ? toMs(it.deadlineAt) : undefined;
  if (end === undefined) return due;
  const last = end - REMIND_BEFORE_END_MS;
  return last - since >= REMIND_BEFORE_END_MS ? Math.min(due, last) : due;
}

function pathOf(it: Interrupt): string {
  if (!it.botKey) return "/";
  return it.runId ? `/run/${it.runId}` : `/agent/${it.botKey}`;
}

/** One notification for what failed before Semper heard of it, newest first. */
function earlierNote(items: Interrupt[], input: NotifyInput): Note {
  const list = [...items].sort((a, b) => (toMs(b.createdAt) ?? 0) - (toMs(a.createdAt) ?? 0));
  const ids = list.map((i) => i.id);
  const bots = [...new Set(list.map((i) => i.botKey))];
  const name = (bot: string) => input.names.get(bot) ?? bot;
  const [first] = list;
  const at = toDate(first?.createdAt);
  if (list.length === 1 && first && at) {
    const now = new Date(input.now);
    const what = inboxWords(first, now).what.replace(/^Failed: /, "");
    return { group: EARLIER_GROUP, title: name(first.botKey), body: `Failed ${dayClock(at, now)}: ${what}`, path: pathOf(first), ids };
  }
  const many = `${list.length} failures from earlier`;
  if (bots.length === 1) return { group: EARLIER_GROUP, title: name(bots[0]!), body: `${many}.`, path: `/agent/${bots[0]}`, ids };
  const more = bots.length - EARLIER_NAMES;
  const names = bots.slice(0, EARLIER_NAMES).map(name);
  return { group: EARLIER_GROUP, title: "Semper", body: `${many}: ${namesInWords(more > 0 ? [...names, `${more} more`] : names)}.`, path: "/", ids };
}

/** An approval to give or not. Its words are the thing itself, "Send the invoice.", which alone would read as done. */
function asksForAYes(it: Interrupt): boolean {
  return it.ask?.kind !== "connect" && (it.ask?.actions.includes(AskAction.APPROVE) ?? false);
}

/** `still`: every one of them is a reminder. */
function noteFor(group: string, items: Interrupt[], input: NotifyInput, still: boolean): Note {
  if (group === EARLIER_GROUP) return earlierNote(items, input);
  const ids = items.map((i) => i.id);
  if (group === PROVIDER_GROUP) {
    return { group, title: input.provider, body: items[0]?.title.trim() || `${input.provider} needs you.`, path: "/", ids };
  }
  const title = input.names.get(group) ?? group;
  const first = items[0];
  if (items.length === 1 && first) {
    const what = `${asksForAYes(first) ? "Asks for your approval: " : ""}${inboxWords(first, new Date(input.now)).what}`;
    return { group, title, body: still ? `Still waiting: ${what}` : what, path: pathOf(first), ids };
  }
  return { group, title, body: `${items.length} things ${still ? "still " : ""}need you.`, path: `/agent/${group}`, ids };
}

/** One step: take in the snapshot and the screen, and say what to show now and when to look again. */
export function notifyStep(state: NotifyState, input: NotifyInput): { state: NotifyState; notes: Note[]; nextAt: number | undefined } {
  const known = new Set(state.known);
  const seen = new Set(state.seen);
  const asleep = new Set(state.asleep);
  const reminded = new Set(state.reminded);
  const shown = new Map(state.shown);
  const groups = new Map<string, Group>();
  for (const [k, g] of state.groups) groups.set(k, { ...g, pending: [...g.pending] });
  for (const id of input.onScreen) seen.add(id);

  if (!state.started) {
    for (const it of input.interrupts) {
      known.add(it.id);
      if (it.state === InterruptState.SNOOZED) asleep.add(it.id);
      if (it.remindedAt || input.now - (toMs(it.createdAt) ?? 0) > OLD_MS) reminded.add(it.id);
    }
    for (const r of input.requests ?? []) known.add(r.id);
    for (const a of input.addressChanges ?? []) known.add(a.id);
  }

  const arrive = (it: Interrupt, reminder = false, key = groupOf(it)) => {
    if (!input.enabled || seen.has(it.id) || !notifiable(it, input.authExpired)) return;
    const g = groups.get(key) ?? { pending: [], firstAt: input.now };
    if (g.pending.length === 0) {
      g.firstAt = input.now;
      g.urgent = false;
      g.still = [];
    }
    if (reminder) g.still = [...(g.still ?? []), it.id];
    if (isUrgent(it)) g.urgent = true;
    if (!g.pending.includes(it.id)) g.pending.push(it.id);
    groups.set(key, g);
  };
  let nextAt: number | undefined;
  const wake = (at: number) => {
    nextAt = nextAt === undefined ? at : Math.min(nextAt, at);
  };
  for (const it of input.interrupts) {
    if (it.state === InterruptState.SNOOZED) {
      known.add(it.id);
      asleep.add(it.id);
      continue;
    }
    if (asleep.has(it.id) && it.state === InterruptState.OPEN) {
      // The snooze ended: a reminder, unless it is on screen as it comes back.
      asleep.delete(it.id);
      if (!input.onScreen.has(it.id)) seen.delete(it.id);
      reminded.add(it.id); // this is its reminder
      arrive(it);
      continue;
    }
    if (it.remindedAt && !reminded.has(it.id)) {
      // Waited long with no answer: one reminder, unless it is on screen now.
      reminded.add(it.id);
      if (known.has(it.id)) {
        if (!input.onScreen.has(it.id)) seen.delete(it.id);
        arrive(it, true);
        continue;
      }
    }
    if (known.has(it.id)) {
      if (!waitsForAnswer(it) || seen.has(it.id) || reminded.has(it.id) || groups.get(groupOf(it))?.pending.includes(it.id)) continue;
      const due = remindAt(it, shown.get(it.id) ?? toMs(it.createdAt) ?? input.now);
      if (input.now < due) {
        wake(due);
        continue;
      }
      reminded.add(it.id);
      arrive(it, true);
      continue;
    }
    known.add(it.id);
    arrive(it, false, isEarlier(it, input.now) ? EARLIER_GROUP : undefined);
  }

  const byId = new Map(input.interrupts.map((i) => [i.id, i]));
  const notes: Note[] = [];
  for (const r of input.requests ?? []) {
    if (known.has(r.id)) continue;
    known.add(r.id);
    if (!input.enabled || seen.has(r.id)) continue;
    notes.push({ group: `connection:${r.provider}`, title: r.name || "Semper", body: requestText(r), path: "/", ids: [r.id] });
  }
  for (const a of input.addressChanges ?? []) {
    if (known.has(a.id)) continue;
    known.add(a.id);
    if (!input.enabled || seen.has(a.id)) continue;
    notes.push({ group: `address:${a.provider}`, title: a.name || "Semper", body: addressChangeText(a), path: "/", ids: [a.id] });
  }
  for (const [key, g] of groups) {
    if (!input.enabled) g.pending = [];
    if (g.pending.length === 0) continue;
    const due = dueAt(g);
    if (input.now < due) {
      wake(due);
      continue;
    }
    const live = g.pending.map((id) => byId.get(id)).filter((i): i is Interrupt => i !== undefined && !seen.has(i.id) && notifiable(i, input.authExpired));
    g.pending = [];
    if (live.length === 0) continue;
    notes.push(noteFor(key, live, input, live.every((i) => g.still?.includes(i.id))));
    g.lastShownAt = input.now;
    for (const i of live) {
      shown.set(i.id, input.now);
      if (waitsForAnswer(i) && !reminded.has(i.id)) wake(remindAt(i, input.now));
    }
  }
  return { state: { started: true, known, seen, asleep, reminded, shown, groups }, notes, nextAt };
}

interface ScreenInput {
  /** The route's path. */
  path: string;
  /** The window shows the page and has focus. */
  visible: boolean;
  interrupts: readonly Interrupt[];
  /** Each known run's agent, to place a run page. */
  runBots: ReadonlyMap<string, string>;
  /** Platforms asking to connect: the Inbox shows them. */
  requests?: readonly ConnectionRequest[];
  /** Platforms whose address changed: the Inbox shows them. */
  addressChanges?: readonly ConnectorAddressChange[];
}

/** The items the person can see now: the Inbox shows them all; a thread, its agent's. Snoozed ones are not shown. */
export function onScreenIds({ path, visible, interrupts: all, runBots, requests = [], addressChanges = [] }: ScreenInput): Set<string> {
  if (!visible) return new Set();
  const interrupts = all.filter((i) => i.state !== InterruptState.SNOOZED);
  if (path === "/") return new Set([...interrupts.map((i) => i.id), ...requests.map((r) => r.id), ...addressChanges.map((a) => a.id)]);
  let botKey: string | undefined;
  const agent = /^\/agent\/([^/]+)$/.exec(path);
  const run = /^\/run\/([^/]+)$/.exec(path);
  if (agent?.[1]) botKey = decodeURIComponent(agent[1]);
  else if (run?.[1]) botKey = runBots.get(decodeURIComponent(run[1]));
  if (!botKey) return new Set();
  return new Set(interrupts.filter((i) => i.botKey === botKey).map((i) => i.id));
}
