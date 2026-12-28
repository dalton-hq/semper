// A thread's search and an agent's token counts on the demo source: the
// daemon's rules (internal/engine threadsearch.go) in short, over the demo's
// runs and messages, so ⌘F and Details work on plain Vite. Words match by
// their start, every word needed, the last one as typed so far; no stemming.
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  GetAgentTokensResponseSchema,
  HitPartSchema,
  MessageRole,
  RunSource,
  RunUsageSchema,
  SearchThreadResponseSchema,
  ThreadHitSchema,
  type GetAgentTokensRequest,
  type GetAgentTokensResponse,
  type HitPart,
  type Message,
  type Run,
  type RunUsage,
  type SearchThreadRequest,
  type SearchThreadResponse,
  type ThreadHit,
} from "../gen/semper/v1/semper_pb";
import { toMs } from "../lib/proto";

export interface ThreadData {
  runs: readonly Run[];
  messages: ReadonlyMap<string, readonly Message[]>;
}

/** Words around the first match, like the daemon's snippet. */
const AROUND = 12;

/** The words looked for, lowercased: letters and digits, as FTS5's tokenizer splits them. */
export function searchWords(text: string): string[] {
  return text.toLowerCase().match(/[\p{L}\p{N}]+/gu) ?? [];
}

/** The text cut to the words around its first match, the matched words marked. Undefined when a word is missing. */
export function hitParts(text: string, words: readonly string[]): HitPart[] | undefined {
  const tokens = [...text.matchAll(/[\p{L}\p{N}]+/gu)];
  const matches = (t: string, i: number) => t.startsWith(words[i]!);
  const isMatch = tokens.map((m) => words.some((_, i) => matches(m[0].toLowerCase(), i)));
  if (!words.every((_, i) => tokens.some((m) => matches(m[0].toLowerCase(), i)))) return undefined;
  const first = isMatch.indexOf(true);
  const from = Math.max(0, first - AROUND);
  const to = Math.min(tokens.length, first + AROUND);
  const start = from === 0 ? 0 : tokens[from]!.index;
  const end = to === tokens.length ? text.length : tokens[to - 1]!.index + tokens[to - 1]![0].length;
  const parts: HitPart[] = [];
  let at = start;
  const push = (t: string, match: boolean) => {
    if (!t) return;
    const last = parts.at(-1);
    if (last && last.match === match) last.text += t;
    else parts.push(create(HitPartSchema, { text: t, match }));
  };
  if (from > 0) push("…", false);
  for (let i = from; i < to; i++) {
    const m = tokens[i]!;
    push(text.slice(at, m.index), false);
    push(m[0], isMatch[i]!);
    at = m.index + m[0].length;
  }
  push(text.slice(at, end), false);
  if (to < tokens.length) push("…", false);
  return parts;
}

/** SearchThread on the demo source: one agent's messages and reports, newest first. */
export function demoSearchThread(req: SearchThreadRequest, d: ThreadData): SearchThreadResponse {
  if (!req.botKey.includes(":")) throw new ConnectError("That is not an agent Semper knows.", Code.InvalidArgument);
  if ([...req.query].length > 1000) throw new ConnectError("Search with at most 1,000 characters.", Code.InvalidArgument);
  if (req.limit < 0 || req.limit > 100) throw new ConnectError("Ask for at most 100 matches.", Code.InvalidArgument);
  const limit = req.limit || 30;
  const words = searchWords(req.query);
  if (words.length === 0) return create(SearchThreadResponseSchema, {});
  const hits: { hit: ThreadHit; at: number; report: boolean }[] = [];
  for (const run of d.runs) {
    if (run.botKey !== req.botKey) continue;
    const msgs = d.messages.get(run.id) ?? [];
    for (const m of msgs) {
      const parts = m.text ? hitParts(m.text, words) : undefined;
      if (!parts) continue;
      const hit = create(ThreadHitSchema, { runId: run.id, entryId: m.entryId, at: m.at, role: m.role, author: m.author, parts });
      hits.push({ hit, at: toMs(m.at) ?? 0, report: false });
    }
    // A report, unless its words are a message of the run already.
    if (run.source !== RunSource.RECEIPT || !run.summary || msgs.some((m) => m.text === run.summary)) continue;
    const parts = hitParts(run.summary, words);
    if (!parts) continue;
    const at = toMs(run.closedAt) ?? toMs(run.lastActivityAt) ?? 0;
    hits.push({ hit: create(ThreadHitSchema, { runId: run.id, at: timestampFromDate(new Date(at)), role: MessageRole.BOT, parts }), at, report: true });
  }
  hits.sort((a, b) => b.at - a.at || Number(b.report) - Number(a.report) || (a.hit.entryId < b.hit.entryId ? 1 : -1));
  return create(SearchThreadResponseSchema, { hits: hits.slice(0, limit).map((h) => h.hit), more: hits.length > limit });
}

function add(a: RunUsage | undefined, b: RunUsage): RunUsage {
  return create(RunUsageSchema, {
    inputTokens: (a?.inputTokens ?? 0n) + b.inputTokens,
    outputTokens: (a?.outputTokens ?? 0n) + b.outputTokens,
    cacheReadTokens: (a?.cacheReadTokens ?? 0n) + b.cacheReadTokens,
    cacheWriteTokens: (a?.cacheWriteTokens ?? 0n) + b.cacheWriteTokens,
  });
}

/** GetAgentTokens on the demo source: what its runs reported, by when each opened. */
export function demoAgentTokens(req: GetAgentTokensRequest, runs: readonly Run[], now: Date): GetAgentTokensResponse {
  if (!req.botKey.includes(":")) throw new ConnectError("That is not an agent Semper knows.", Code.InvalidArgument);
  const out = create(GetAgentTokensResponseSchema, {});
  const day = 24 * 60 * 60 * 1000;
  for (const r of runs) {
    if (r.botKey !== req.botKey || !r.usage) continue;
    const age = now.getTime() - (toMs(r.openedAt) ?? 0);
    if (age <= 30 * day) {
      out.last30Days = add(out.last30Days, r.usage);
      out.runs30Days += 1;
    }
    if (age <= 7 * day) {
      out.last7Days = add(out.last7Days, r.usage);
      out.runs7Days += 1;
    }
  }
  return out;
}
