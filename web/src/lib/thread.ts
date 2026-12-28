// An agent's thread: runs oldest first, each a group of messages, with missed
// deadlines placed where they fell. Pure: the screen passes what it loaded.
import {
  DutyWindowState,
  MessageRole,
  RunSource,
  RunState,
  RunTrigger,
  type Duty,
  type Message,
  type Run,
} from "../gen/semper/v1/semper_pb";
import { toDate, toMs } from "./proto";
import { plainLine } from "./plain";
import { askedFor } from "./runs";

export interface RunItem {
  kind: "run";
  key: string;
  run: Run;
  /** Undefined while the run's messages load. */
  messages: Message[] | undefined;
  /** The entry that asks for you, in a run that waits for you. */
  askEntryId: string | undefined;
}

export interface MissedItem {
  kind: "missed";
  key: string;
  duty: Duty;
  dueAt: Date;
}

export type ThreadItem = RunItem | MissedItem;

interface Options {
  /** True when there are no older runs to load: every missed window then has its place. */
  complete: boolean;
}

function at(item: ThreadItem): number {
  return item.kind === "run" ? (toMs(item.run.openedAt) ?? 0) : item.dueAt.getTime();
}

/**
 * The thread, oldest first. Runs come from ListRuns (newest first, any number
 * of pages). Missed deadline windows of this agent's duties sit between runs
 * by their due time; while older runs are not loaded yet, only the windows due
 * after the oldest loaded run are placed, so none lands in the wrong spot.
 */
export function buildThread(
  runsNewestFirst: readonly Run[],
  messages: ReadonlyMap<string, Message[]>,
  duties: readonly Duty[],
  { complete }: Options,
): ThreadItem[] {
  const seen = new Set<string>();
  const items: ThreadItem[] = [];
  for (const run of runsNewestFirst) {
    if (seen.has(run.id)) continue;
    seen.add(run.id);
    const msgs = messages.get(run.id);
    items.push({ kind: "run", key: `run:${run.id}`, run, messages: msgs, askEntryId: msgs ? askedFor(run, msgs) : undefined });
  }
  const oldest = items.reduce((min, it) => Math.min(min, at(it)), Number.POSITIVE_INFINITY);
  for (const duty of duties) {
    for (const w of duty.recentWindows) {
      const due = toDate(w.dueAt);
      if (w.state !== DutyWindowState.MISSED || !due) continue;
      if (!complete && due.getTime() < oldest) continue;
      items.push({ kind: "missed", key: `missed:${duty.id}:${due.getTime()}`, duty, dueAt: due });
    }
  }
  return items.sort((a, b) => at(a) - at(b) || (a.key < b.key ? -1 : a.key > b.key ? 1 : 0));
}

/**
 * Who or what started a run, in a word or two (DECISIONS 031). `reported`: the
 * agent reports to Semper, so a run with no known start is one it checked in for.
 * `script`: the person's own command, which does not check in: it ran.
 */
export function triggerWords(trigger: RunTrigger, reported = false, script = false): string {
  switch (trigger) {
    case RunTrigger.SCHEDULE:
      return "Scheduled";
    case RunTrigger.EVENT:
      return "Event";
    case RunTrigger.USER:
    case RunTrigger.SEMPER:
      return "You";
    case RunTrigger.BOT:
      return "Another agent";
    default:
      return script ? "Ran" : reported ? "Checked in" : "Routine or event";
  }
}

/** The run's state in words, for the right end of its divider. */
export function runStateWords(run: Run): string {
  switch (run.state) {
    case RunState.SENDING:
      return "waits for its check-in";
    case RunState.RUNNING:
      return "working";
    case RunState.WAITING_HUMAN:
      return "needs you";
    case RunState.SUCCEEDED:
      return run.partial ? "partly done" : "reported back";
    case RunState.FAILED:
      return "failed";
    case RunState.SETTLED:
      return "ended without a report";
    default:
      return "";
  }
}

/** True when Semper guessed the run's summary because the agent sent no report. */
export function isInferred(run: Run): boolean {
  return run.source !== RunSource.RECEIPT;
}

/** A message that is not a conversation turn: shown as a quiet line that expands. */
export function isQuiet(m: Message): boolean {
  return (m.role === MessageRole.SYSTEM || m.role === MessageRole.OTHER) && m.approval === undefined;
}

const PICKED_UP = /^Picked up (\d+) messages? from Semper\.$/;

/**
 * A pickup note that the page already says under your messages ("Handed over
 * to scout at 09:42."): every message it counts is here with that time. One
 * whose messages are not all here stays.
 */
export function saidByHandedLines(m: Message, all: Iterable<Message>): boolean {
  const n = m.role === MessageRole.SYSTEM ? PICKED_UP.exec(m.text)?.[1] : undefined;
  if (!n || !m.at) return false;
  let here = 0;
  for (const x of all) if (x.handedAt && x.handedAt.seconds === m.at.seconds && x.handedAt.nanos === m.at.nanos) here++;
  return here >= Number(n);
}

/**
 * True when a run of an agent that reports to Semper reads as a conversation
 * (DECISIONS 335): somebody said something to it, here or in the agent's own
 * app, and its report comes after. The report then shows in full
 * where it was said, and the run's head does not say it first.
 */
export function readsAsChat(run: Run, messages: readonly Message[] | undefined, reported: boolean): boolean {
  if (!reported || !messages) return false;
  const asked = messages.findIndex((m) => m.asked.trim() !== "" || m.role === MessageRole.USER);
  return asked >= 0 && messages.some((m, i) => i >= asked && saysReport(m, run));
}

/** The run's summary as this message says it, marks and all: alone, or with the fuller account under it. */
function lineSaid(m: Message, run: Run): string | undefined {
  const said = run.summary.trim();
  const line = m.text.trim().split("\n\n", 1)[0]!;
  return said !== "" && (line === said || plainLine(line) === said) ? line : undefined;
}

/** True for the message that carries the run's summary. */
function saysReport(m: Message, run: Run): boolean {
  return m.role === MessageRole.BOT && lineSaid(m, run) !== undefined;
}

/**
 * What a report's message still has to say under the run's head, which shows
 * an agent's own report (DECISIONS 331): nothing for the same words, or the
 * fuller account below them (335). Undefined for every other message, and an
 * earlier report of the run, with other words: those show as they are.
 * `script`: the summary of a command is the last line it printed.
 */
export function underHead(m: Message, run: Run, reported: boolean, script = false): string | undefined {
  if (!reported || m.role !== MessageRole.BOT) return undefined;
  const first = lineSaid(m, run);
  const rest = m.text.trim().slice(first?.length ?? 0).trim();
  const said = run.summary.trim();
  if (script && said !== "" && rest.split("\n").at(-1)!.trim() === said) return rest.slice(0, Math.max(0, rest.lastIndexOf("\n"))).trimEnd();
  return first === undefined ? undefined : rest;
}

/**
 * What an agent called the run at its check-in, shown quietly: it is a name,
 * not something it said to you. Empty when it named nothing, since the run's
 * divider says it checked in, and when the name is only what you wrote to it
 * (`yours`). Undefined for every other message.
 */
export function checkinWords(m: Message, reported: boolean, yours: readonly string[] = []): string | undefined {
  if (!reported || m.role !== MessageRole.BOT) return undefined;
  if (m.text === "Checked in." || m.text === "Started.") return "";
  if (!m.text.startsWith("Checked in: ")) return undefined;
  const name = oneLine(m.text.slice("Checked in: ".length)).replace(/…$/, "").trim();
  return yours.some((t) => oneLine(t).startsWith(name)) ? "" : m.text;
}

function oneLine(text: string): string {
  return text.trim().replace(/\s+/g, " ");
}

/** The first line of a text, for a collapsed row. */
export function firstLine(text: string, max = 120): string {
  const line = text.trim().split("\n", 1)[0] ?? "";
  return line.length > max ? `${line.slice(0, max - 1).trimEnd()}…` : line;
}
