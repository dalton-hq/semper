// One message sent to several agents from the launcher: what was sent, to
// whom, and, per agent, the run your message landed in and what the agent
// said after it. The daemon says which run each send landed in (SendStatus
// run_id, DECISIONS 034), so the page follows each answer by run id; text and
// time matching stays only for sends made before Semper knew their run.
// Pure, apart from the storage helpers at the end, which keep the last few
// batches in this browser so the view opens at once after a reload.
import { MessageRole, SendState, type Batch, type GetRunResponse, type Message, type Run, type SendStatus } from "../gen/semper/v1/semper_pb";
import { fromAgent } from "./groupchat";
import { toMs } from "./proto";

export interface SentBatch {
  id: string;
  text: string;
  /** When you sent it (ms). */
  at: number;
  /** The agents, in the order you picked them. */
  botKeys: string[];
  /** The send keys in lib/sends.tsx, one per agent, same order. */
  keys: string[];
  /** Each agent's request id, same order: the daemon's record of the send has it. Missing on batches saved before. */
  requests?: string[];
  /** The saved group it went to, if any. */
  groupId?: string;
}

/** How one send of a past message went, in a few words. */
export function sendLine(s: SendStatus): string {
  switch (s.state) {
    case SendState.ACCEPTED:
      return "Sent";
    case SendState.HELD:
      return "Waits in Semper until it checks in.";
    case SendState.REJECTED:
      return s.error ? `Not sent: ${s.error.replace(/\.$/, "")}.` : "Not sent.";
    case SendState.UNKNOWN:
      return "Semper did not hear back. Look in its thread before sending again.";
    default:
      return "Sending";
  }
}

/** One card per agent, in the original order. Retrying a refusal adds another send to the same batch. */
export function latestSends(b: Batch): SendStatus[] {
  return [...new Map(b.sends.map((s) => [s.botKey, s])).values()];
}

/** A batch as the daemon recorded it (ListBatches), for a page this browser does not remember. */
export function fromServer(b: Batch): SentBatch {
  const sends = latestSends(b);
  return {
    id: b.id,
    text: b.text,
    at: toMs(b.at) ?? 0,
    botKeys: sends.map((s) => s.botKey),
    keys: [],
    requests: sends.map((s) => s.clientRequestId),
    groupId: b.groupId || undefined,
  };
}

/**
 * What the agent said after your message, in the run your message landed
 * in. The run is known, so the text only says where in it your message is:
 * the last message from you with the same text, else the last message from you.
 * One that still waits in Semper has no answer: what the agent says meanwhile
 * is about something else (DECISIONS 306).
 */
export function replyInRun(r: GetRunResponse, text: string): { run: Run | undefined; replies: Message[]; held?: boolean } {
  const want = text.trim();
  const mine = r.messages.map((m, i) => ({ m, i })).filter(({ m }) => m.role === MessageRole.USER && !fromAgent(m));
  const at = mine.filter(({ m }) => m.text.trim() === want).at(-1) ?? mine.at(-1);
  if (at?.m.held) return { run: r.run, replies: [], held: true };
  const from = at ? at.i + 1 : 0;
  return { run: r.run, replies: r.messages.slice(from).filter((m) => m.role === MessageRole.BOT && m.text.trim() !== "") };
}

// Messages can carry a time from the provider that is a little behind ours (as in lib/pending.ts).
const SKEW_MS = 2 * 60_000;

/**
 * Your message in an agent's runs (newest first, with their messages), and
 * what the agent said after it. Messages carry no request id, so the text
 * and the time tie them together, as for the thread's own copy.
 */
export function findReply(runs: readonly GetRunResponse[], text: string, at: Date): { run: Run; replies: Message[] } | undefined {
  const want = text.trim();
  const from = at.getTime() - SKEW_MS;
  for (const r of runs) {
    if (!r.run) continue;
    const i = r.messages.findIndex((m) => m.role === MessageRole.USER && !fromAgent(m) && m.text.trim() === want && (toMs(m.at) ?? from) >= from);
    if (i === -1) continue;
    return { run: r.run, replies: r.messages.slice(i + 1).filter((m) => m.role === MessageRole.BOT && m.text.trim() !== "") };
  }
  return undefined;
}

const KEY = "semper.batches";
/** How many batches this browser keeps. */
export const MAX_BATCHES = 20;
const WEEK_MS = 7 * 24 * 3_600_000;

function isBatch(x: unknown): x is SentBatch {
  if (typeof x !== "object" || x === null) return false;
  const b = x as Record<string, unknown>;
  return (
    typeof b.id === "string" &&
    typeof b.text === "string" &&
    typeof b.at === "number" &&
    Array.isArray(b.botKeys) &&
    Array.isArray(b.keys) &&
    b.botKeys.every((k) => typeof k === "string") &&
    b.keys.every((k) => typeof k === "string") &&
    (b.requests === undefined || (Array.isArray(b.requests) && b.requests.every((k) => typeof k === "string"))) &&
    (b.groupId === undefined || typeof b.groupId === "string")
  );
}

/** The batches sent from this browser in the last week, newest first. */
export function readBatches(now: Date = new Date()): SentBatch[] {
  try {
    const raw = JSON.parse(window.localStorage.getItem(KEY) ?? "[]") as unknown;
    if (!Array.isArray(raw)) return [];
    return raw.filter(isBatch).filter((b) => now.getTime() - b.at < WEEK_MS);
  } catch {
    return [];
  }
}

/** Keeps a batch, newest first, at most MAX_BATCHES. */
export function saveBatch(b: SentBatch): void {
  try {
    const rest = readBatches(new Date(b.at)).filter((x) => x.id !== b.id);
    // Send now can release a later message while an older one still waits.
    const newest = [b, ...rest].sort((a, b) => b.at - a.at).slice(0, MAX_BATCHES);
    window.localStorage.setItem(KEY, JSON.stringify(newest));
  } catch {
    // Storage is blocked: the view works until the page reloads.
  }
}
