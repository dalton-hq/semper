// What a run did and used, folded into one line under its divider
// (DECISIONS 215, 217), what started it (DECISIONS 216), and the agent's next
// scheduled run. Only what the provider shares: a run with no tool steps
// and no counts has no line. Pure: the thread passes what it loaded.
import { MessageRole, RoutineState, type Message, type Routine, type Run, type RunUsage } from "../gen/semper/v1/semper_pb";
import { triggerOf } from "./hooks";
import { toDate } from "./proto";
import { clock, dayOffset, duration, shortDate, weekday } from "./time";

/** One row in a run's fold: a tool call, with its result when Semper saw it. */
export interface WorkStep {
  /** The message that made the call: the row's anchor, for search. */
  entryId: string;
  tool: string;
  /** What it touched: a command, a path, a query. Empty when the provider said nothing. */
  target: string;
  at: Date | undefined;
  failed: boolean;
  /** The notes the row stands for (the call's and its result's), shown when it opens. */
  notes: Message[];
}

export interface RunWork {
  steps: WorkStep[];
  /** Messages the fold holds: quiet notes that carry a step. Never an ask, never words to you. */
  folded: ReadonlySet<string>;
  /** "Worked 4 min, 12 steps", "3 steps so far"; empty with no steps. */
  words: string;
  /** "About 12,400 tokens"; empty when the provider reported none. */
  tokens: string;
  /** "8,200 in, 830 out, 12,288 read from cache": the counts the provider reported. */
  tokenDetail: string;
}

/** A note Semper can fold: a quiet row (system or other) that is not an ask. */
function foldable(m: Message): boolean {
  return (m.role === MessageRole.SYSTEM || m.role === MessageRole.OTHER) && m.approval === undefined && m.ask === undefined;
}

/** "1 step", "12 steps". */
function steps(n: number): string {
  return n === 1 ? "1 step" : `${n.toLocaleString("en-US")} steps`;
}

/** Every token the run's model requests counted, cached ones included. */
export function totalTokens(u: RunUsage | undefined): number {
  if (!u) return 0;
  return Number(u.inputTokens + u.outputTokens + u.cacheReadTokens + u.cacheWriteTokens);
}

/** A count to three significant figures, written out: 12,437 is "12,400"; under 1,000 as it is. */
export function roughCount(n: number): string {
  if (n < 1000) return n.toLocaleString("en-US");
  const step = 10 ** (Math.floor(Math.log10(n)) - 2);
  return (Math.round(n / step) * step).toLocaleString("en-US");
}

/** "About 12,400 tokens", or empty when nothing was reported. */
export function tokenWords(u: RunUsage | undefined): string {
  const n = totalTokens(u);
  if (n === 0) return "";
  return n === 1 ? "About 1 token" : `About ${roughCount(n)} tokens`;
}

/** The counts as reported: "8,200 in, 830 out, 12,288 read from cache, 512 written to cache". */
export function tokenDetail(u: RunUsage | undefined): string {
  if (!u || totalTokens(u) === 0) return "";
  const f = (n: bigint) => Number(n).toLocaleString("en-US");
  const parts = [`${f(u.inputTokens)} in`, `${f(u.outputTokens)} out`];
  if (u.cacheReadTokens > 0n) parts.push(`${f(u.cacheReadTokens)} read from cache`);
  if (u.cacheWriteTokens > 0n) parts.push(`${f(u.cacheWriteTokens)} written to cache`);
  return parts.join(", ");
}

/**
 * A run's work: one row per tool call, its result paired by the call's id;
 * a result whose call Semper never saw is a row of its own. Undefined when
 * the provider shared no step and no count: the run shows no line.
 */
export function runWork(run: Run, messages: readonly Message[]): RunWork | undefined {
  const rows: WorkStep[] = [];
  const byCall = new Map<string, WorkStep>();
  const folded = new Set<string>();
  let first: Date | undefined;
  let last: Date | undefined;
  for (const m of messages) {
    if (m.steps.length === 0) continue;
    const at = toDate(m.at);
    if (at) {
      if (!first || at < first) first = at;
      if (!last || at > last) last = at;
    }
    const fold = foldable(m) && m.entryId !== "";
    if (fold) folded.add(m.entryId);
    for (const s of m.steps) {
      const paired = s.result && s.callId ? byCall.get(s.callId) : undefined;
      if (paired) {
        paired.failed ||= s.failed;
        if (fold && !paired.notes.includes(m)) paired.notes.push(m);
        continue;
      }
      const row: WorkStep = { entryId: m.entryId, tool: s.tool, target: s.target, at, failed: s.failed, notes: fold ? [m] : [] };
      rows.push(row);
      if (!s.result && s.callId) byCall.set(s.callId, row);
    }
  }
  const tokens = tokenWords(run.usage);
  if (rows.length === 0 && !tokens) return undefined;
  let words = "";
  if (rows.length > 0) {
    if (!run.closedAt) words = `${steps(rows.length)} so far`;
    else {
      const from = toDate(run.openedAt) ?? first;
      const to = toDate(run.closedAt) ?? last;
      const took = from && to ? duration(Math.max(0, to.getTime() - from.getTime())) : "";
      words = took ? `Worked ${took}, ${steps(rows.length)}` : steps(rows.length);
    }
  }
  return { steps: rows, folded, words, tokens, tokenDetail: tokenDetail(run.usage) };
}

/** The work line in one sentence: "Worked 4 min, 12 steps. About 12,400 tokens." */
export function workLine(w: RunWork): string {
  return [w.words, w.tokens].filter(Boolean).join(". ");
}

/**
 * What started a run beside its trigger in the divider (DECISIONS 216): the
 * routine's name, or a hook's. Empty when Semper could not match it.
 */
export function starterWords(run: Run): string {
  return run.startedBy?.name.trim() ?? "";
}

/**
 * Who started a run, for its divider (DECISIONS 216, 218): "Scheduled:
 * Nightly build" after the trigger's words; a hook by the name it had when it
 * fired, else its name now, "Hook: Reader mail", or "Hook" once it is gone.
 */
export function starterLabel(run: Run, trigger: string, hookNames: ReadonlyMap<string, string>): string {
  const s = run.startedBy;
  const hookId = run.hookId || (s?.kind === "hook" ? s.id : "");
  if (hookId) {
    const fired = s?.kind === "hook" ? s.name.trim() : "";
    return fired ? `Hook: ${fired}` : (triggerOf(hookId, hookNames) ?? "Hook");
  }
  const starter = starterWords(run);
  return starter ? `${trigger}: ${starter}` : trigger;
}

/** "07:00", "02:00 tomorrow", "Mon 09:00", "2 Nov 09:00": when, as the line says it. */
function nextWhen(d: Date, now: Date): string {
  const off = dayOffset(d, now);
  if (off === 0) return `at ${clock(d)}`;
  if (off === 1) return `tomorrow at ${clock(d)}`;
  if (off > 1 && off < 7) return `${weekday(d)} at ${clock(d)}`;
  return `${shortDate(d)} at ${clock(d)}`;
}

/**
 * The agent's next scheduled run, from its routines' own next times: "Next:
 * Daily brief at 07:00". Empty when no routine that is on says when it runs.
 */
export function nextRunWords(routines: readonly Routine[], now: Date): string {
  let next: { name: string; at: Date } | undefined;
  for (const r of routines) {
    if (r.state === RoutineState.PAUSED) continue;
    const at = toDate(r.nextRunAt);
    if (!at || at.getTime() <= now.getTime()) continue;
    if (!next || at < next.at) next = { name: r.name.trim() || "A routine", at };
  }
  return next ? `Next: ${next.name} ${nextWhen(next.at, now)}` : "";
}

/** Details' token fact: "About 31,200 in 7 days, 64,000 in 30 days". Empty when nothing was reported in 30 days. */
export function agentTokenWords(t: { last7Days?: RunUsage; last30Days?: RunUsage }): string {
  const month = totalTokens(t.last30Days);
  if (month === 0) return "";
  const week = totalTokens(t.last7Days);
  return week === 0 ? `None in 7 days, about ${roughCount(month)} in 30 days` : `About ${roughCount(week)} in 7 days, ${roughCount(month)} in 30 days`;
}
