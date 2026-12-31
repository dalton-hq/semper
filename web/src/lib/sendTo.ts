// "Send to…" (DECISIONS 210): hand words from one agent to another. A
// message, a run, an output or an Inbox item becomes a citation (DECISIONS
// 155) in the other agent's box, with one line that says where it came from;
// the person adds words and presses Send. The daemon keeps where it came from
// with the send, so the target shows its origin and the source shows "Sent to
// triage". Pure.
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { HandoffKind, HandoffSchema, MessageRole, SendState, type HandedOff, type Handoff, type Interrupt, type Message, type Output, type Run, type Suggestion } from "../gen/semper/v1/semper_pb";
import { detailWords } from "./askBatch";
import type { Citation, CitedFrom, HandoffSourceKind } from "./citations";
import { providerOf } from "./handoff";
import type { ReplyTo } from "./replies";
import { providerName, toDate } from "./proto";
import { runCards } from "./runs";
import { startText } from "./suggest";
import { runStateWords, triggerWords } from "./thread";
import { dayClock } from "./time";

export type { CitedFrom, HandoffSourceKind } from "./citations";

/** What "Send to…" hands over: the words, and where they are. */
export interface SendSource {
  kind: HandoffSourceKind;
  /** The agent the words are from. */
  botKey: string;
  botName: string;
  /** Its provider id ("grokbot"). */
  provider: string;
  runId: string;
  /** The message, for a message or an ask. */
  entryId?: string;
  /** When it was written. */
  at?: Date;
  /** An output's link. */
  url?: string;
  /** The Inbox item an ask is. */
  interruptId?: string;
  /** In a group chat: the member who wrote it. */
  author?: string;
  /** The words that go. Untrusted text. */
  text: string;
}

/** "From research in Hermes, 02:14": where handed-over words came from. */
export function fromLine(name: string, provider: string, at: Date | undefined, now: Date): string {
  const where = `From ${name.trim()} in ${providerName(provider)}`;
  return at ? `${where}, ${dayClock(at, now)}` : where;
}

/** The element a source's words are marked in, as the thread names it (lib/citeDom). */
function markSource(src: SendSource): string {
  if ((src.kind === "message" || src.kind === "ask") && src.entryId) return `m:${src.entryId}`;
  if (src.kind === "run") return `r:${src.runId}`;
  return `h:${src.kind}:${src.runId}:${src.url ?? src.interruptId ?? ""}`;
}

/** The whole source as a citation for another agent's box, with where it came from. */
export function sourceCitation(src: SendSource, now: Date): Citation {
  const from: CitedFrom = {
    botKey: src.botKey,
    line: fromLine(src.author?.trim() || src.botName, src.provider, src.at, now),
    kind: src.kind,
    runId: src.runId,
    ...(src.entryId ? { entryId: src.entryId } : {}),
    ...(src.at ? { at: src.at.getTime() } : {}),
    ...(src.url ? { url: src.url } : {}),
    ...(src.interruptId ? { interruptId: src.interruptId } : {}),
  };
  const place = src.entryId ?? src.url ?? src.interruptId ?? "";
  return { id: `h:${src.kind}:${src.botKey}:${src.runId}:${place}`, source: markSource(src), runId: src.runId, text: src.text.trim(), comment: "", start: 0, end: 0, from };
}

const KINDS: Record<HandoffSourceKind, HandoffKind> = {
  message: HandoffKind.MESSAGE,
  run: HandoffKind.RUN,
  output: HandoffKind.OUTPUT,
  ask: HandoffKind.ASK,
};

/** Where each handed-over quote came from, for the daemon's record (SendPromptRequest.handoffs). */
export function handoffsOf(citations: readonly Citation[]): Handoff[] {
  return citations.flatMap((c) => {
    const f = c.from;
    if (!f) return [];
    return [
      create(HandoffSchema, {
        botKey: f.botKey,
        runId: f.runId,
        entryId: f.entryId ?? "",
        kind: KINDS[f.kind],
        at: f.at !== undefined ? timestampFromDate(new Date(f.at)) : undefined,
        url: f.url ?? "",
        interruptId: f.interruptId ?? "",
      }),
    ];
  });
}

/** One place in a run that words were handed from: a message or an ask by its entry, the run, an output by its link. */
export function sourceKey(kind: HandoffSourceKind, place = ""): string {
  return kind === "run" ? "run" : `${kind}:${place}`;
}

function keyOf(h: HandedOff): string | undefined {
  const f = h.from;
  switch (f?.kind) {
    case HandoffKind.MESSAGE:
      return sourceKey("message", f.entryId);
    case HandoffKind.ASK:
      return sourceKey("ask", f.entryId);
    case HandoffKind.RUN:
      return sourceKey("run");
    case HandoffKind.OUTPUT:
      return sourceKey("output", f.url);
  }
  return undefined;
}

/** What a run handed over, by the place it came from: each agent once, sends refused left out, oldest first. */
export function handedOffBy(list: readonly HandedOff[]): Map<string, HandedOff[]> {
  const out = new Map<string, HandedOff[]>();
  for (const h of list) {
    const key = keyOf(h);
    if (!key || h.state === SendState.REJECTED) continue;
    const there = out.get(key) ?? [];
    if (!there.some((x) => x.toBotKey === h.toBotKey)) there.push(h);
    out.set(key, there);
  }
  return out;
}

/** "Sent to triage", "Sent to triage and blog". */
export function sentToWords(names: readonly string[]): string {
  if (names.length <= 1) return `Sent to ${names[0] ?? ""}`;
  return `Sent to ${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
}

/** The name an agent goes by, from the roster; the id in its key when Semper does not list it. */
export function nameOf(botKey: string, bots: readonly { botKey: string; name: string }[] | undefined): string {
  return bots?.find((b) => b.botKey === botKey)?.name.trim() || botKey.slice(providerOf(botKey).length + 1) || botKey;
}

/** An agent as a source needs it. */
export interface SourceBot {
  botKey: string;
  name: string;
  provider: string;
}

/** An agent's message, or another agent's or a group chat member's in its thread: who wrote it, by name. */
export function messageSource(bot: SourceBot, m: Message, runId: string, author?: string): SendSource {
  return {
    kind: "message",
    botKey: bot.botKey,
    botName: bot.name,
    provider: bot.provider,
    runId,
    entryId: m.entryId,
    at: toDate(m.at),
    ...(author && author !== bot.name ? { author } : {}),
    text: m.text,
  };
}

/** A run: its report or first line, its state, and what it made, one link a line. */
export function runSource(bot: SourceBot, run: Run): SendSource {
  const head = run.summary.trim() || `${triggerWords(run.trigger)} run, ${runStateWords(run)}.`;
  const made = runCards(run).cards.map((a) => `- ${a.title.trim() || a.url}: ${a.url}`);
  const needs = run.receipt?.needs.trim();
  const text = [head, needs ? `It asks: ${needs}` : "", made.length > 0 ? `What it made:\n${made.join("\n")}` : ""].filter((x) => x !== "").join("\n\n");
  return { kind: "run", botKey: bot.botKey, botName: bot.name, provider: bot.provider, runId: run.id, at: toDate(run.closedAt) ?? toDate(run.openedAt), text };
}

/** A task an agent suggests for another one (DECISIONS 307): Start's words. */
export function taskSource(bot: SourceBot, s: Suggestion): SendSource {
  return { kind: "message", botKey: bot.botKey, botName: bot.name, provider: bot.provider, runId: s.runId, entryId: s.entryId, at: toDate(s.at), text: startText(s.title, s.why) };
}

/** What one click sends (Send to travel, Send back to travel): the words, then who they are from. */
export function signedText(src: SendSource, now: Date): string {
  return `${src.text}\n\n${fromLine(src.botName, src.provider, src.at, now)}.`;
}

/**
 * The agents a run's report can go back to (DECISIONS 308): those whose words
 * you handed this run, each once, in the order they came. A message still
 * waiting in Semper is not work the run did. `answers`: the runs this agent's
 * own words went to. Words from one of those came back already, so the circle
 * is closed and they do not go around again.
 */
export function backTo(botKey: string, messages: readonly Message[] | undefined, answers: ReadonlySet<string> = new Set()): string[] {
  const from = (messages ?? [])
    .filter((m) => m.role === MessageRole.USER && !m.held)
    .flatMap((m) => m.handoffs.filter((h) => !answers.has(h.runId)).map((h) => h.botKey));
  return [...new Set(from)].filter((k) => k !== "" && k !== botKey);
}

/** Something a run made or linked: its title, its link, and the line it was linked in. */
export function outputSource(bot: SourceBot, o: Output): SendSource {
  const context = o.context.trim() && o.context.trim() !== o.title.trim() ? o.context.trim() : "";
  const text = [o.title.trim() === o.url ? "" : o.title.trim(), o.url, context].filter((x) => x !== "").join("\n");
  return { kind: "output", botKey: bot.botKey, botName: bot.name, provider: bot.provider, runId: o.runId, url: o.url, at: toDate(o.at), text };
}

/** An Inbox item: what it asks, with its details. */
export function askSource(bot: SourceBot, it: Interrupt): SendSource {
  const prompt = it.ask?.prompt.trim() ?? "";
  const title = it.title.trim();
  const details = (it.ask?.details.length ? it.ask.details : it.details).map((d) => `${detailWords(d.key)}: ${d.value}`);
  const text = [title, prompt && prompt !== title ? prompt : "", details.join("\n")].filter((x) => x !== "").join("\n\n");
  return {
    kind: "ask",
    botKey: bot.botKey,
    botName: bot.name,
    provider: bot.provider,
    runId: it.runId,
    ...(it.ask?.entryId ? { entryId: it.ask.entryId } : {}),
    interruptId: it.id,
    at: toDate(it.createdAt),
    text,
  };
}

/**
 * "@triage" in research's box (DECISIONS 211): the words cited from
 * research's thread, and the message the box replies to, go to triage as
 * words handed over from research, each saying where it came from. Words
 * already handed over keep their own origin.
 */
export function forwardCitations(cites: readonly Citation[], reply: ReplyTo | undefined, from: SourceBot, now: Date): Citation[] {
  const replied: Citation[] = reply
    ? [
        {
          id: `reply:${reply.entryId}`,
          source: `m:${reply.entryId}`,
          runId: reply.runId,
          text: reply.text.trim(),
          comment: "",
          ...(reply.mine ? {} : { author: reply.author }),
          start: 0,
          end: 0,
        },
      ]
    : [];
  return [...replied, ...cites].map((c): Citation => {
    if (c.from) return c;
    const run = c.source.startsWith("r:");
    const entryId = c.source.startsWith("m:") ? c.source.slice(2) : undefined;
    const mine = reply?.mine === true && c.id === `reply:${reply.entryId}`;
    const line = mine ? `From your message to ${from.name.trim()}` : fromLine(c.author?.trim() || from.name, from.provider, undefined, now);
    return { ...c, from: { botKey: from.botKey, line, kind: run ? "run" : "message", runId: c.runId, ...(entryId ? { entryId } : {}) } };
  });
}
