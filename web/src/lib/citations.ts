// Citations (DECISIONS 155): words you select in an agent's message and Cite,
// kept with that agent's draft and sent as Markdown quotes before your text.
// A store outside React, like drafts: they live while the tab is open and
// survive a trip to another thread. The text helpers are pure.
import { useSyncExternalStore } from "react";

/** The most citations one message carries. */
export const MAX_CITATIONS = 5;

export interface Citation {
  /** The same for the same words of the same message: `${source}@${start}-${end}`. */
  id: string;
  /** The message the words are from, as its element says (data-cite-id): "m:<entry id>" or "r:<run id>" for a run's report. */
  source: string;
  /** The run it is in, to open the thread there when the message is not on screen. */
  runId: string;
  /** The words, as selected. Untrusted text. */
  text: string;
  /** What you said about them; "" for nothing. */
  comment: string;
  /** In a group chat: the member who wrote them, by name, and its agent when the provider says. */
  author?: string;
  authorBotKey?: string;
  /** Where the words sit in the message's text (its text nodes), to mark them again. */
  start: number;
  end: number;
  /** Words handed over from another agent with "Send to…" (DECISIONS 210): where they came from. */
  from?: CitedFrom;
}

/** What handed-over words were in (DECISIONS 210). */
export type HandoffSourceKind = "message" | "run" | "output" | "ask";

/** Where handed-over words came from: the line the box and the message show, and the daemon's record. */
export interface CitedFrom {
  /** The agent they came from. */
  botKey: string;
  /** "From research in Hermes, 02:14", fixed when they were handed over. */
  line: string;
  kind: HandoffSourceKind;
  runId: string;
  entryId?: string;
  /** When the source was written, in ms. */
  at?: number;
  url?: string;
  interruptId?: string;
}

const store = new Map<string, readonly Citation[]>();
const listeners = new Set<() => void>();
const NONE: readonly Citation[] = [];

function notify(): void {
  for (const l of [...listeners]) l();
}

function subscribe(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

function put(key: string, list: readonly Citation[]): void {
  if (list.length > 0) store.set(key, list);
  else store.delete(key);
  notify();
}

/** The citations waiting in a draft, oldest first. */
export function getCitations(key: string): readonly Citation[] {
  return store.get(key) ?? NONE;
}

/** Adds one to a draft. The same words again take the new comment; a full draft takes no more. */
export function addCitation(key: string, c: Citation): "added" | "updated" | "full" {
  const list = getCitations(key);
  if (list.some((x) => x.id === c.id)) {
    put(
      key,
      list.map((x) => (x.id === c.id ? c : x)),
    );
    return "updated";
  }
  if (list.length >= MAX_CITATIONS) return "full";
  put(key, [...list, c]);
  return "added";
}

export function removeCitation(key: string, id: string): void {
  const list = getCitations(key);
  if (list.some((x) => x.id === id)) put(key, list.filter((x) => x.id !== id));
}

/** Once the message goes. */
export function clearCitations(key: string): void {
  if (store.has(key)) put(key, NONE);
}

/** Undo: the message's citations come back first, then any cited since. */
export function restoreCitations(key: string, back: readonly Citation[] | undefined): void {
  if (!back || back.length === 0) return;
  const ids = new Set(back.map((c) => c.id));
  put(key, [...back, ...getCitations(key).filter((c) => !ids.has(c.id))]);
}

/** Forgets every citation. For tests. */
export function clearAllCitations(): void {
  store.clear();
  notify();
}

export function useCitations(key: string): readonly Citation[] {
  return useSyncExternalStore(
    subscribe,
    () => getCitations(key),
    () => getCitations(key),
  );
}

/** The words as one tidy block: no stray spaces at the ends of lines, at most one blank line in a row. */
function tidy(text: string): string {
  return text
    .replace(/\r\n?/g, "\n")
    .split("\n")
    .map((l) => l.trimEnd())
    .join("\n")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
}

/** "> " before each line; a blank line inside is a bare ">". */
function quoted(text: string): string {
  return tidy(text)
    .split("\n")
    .map((l) => (l === "" ? ">" : `> ${l}`))
    .join("\n");
}

/**
 * The text that goes to the agent: each citation as a Markdown quote, its
 * comment under it, then your message. A group chat member's words say who
 * wrote them, so every member reads whose words they are; words handed over
 * from another agent say where they came from.
 */
export function withCitations(citations: readonly Citation[], message: string): string {
  const blocks = citations.map((c) => {
    // Handed over from another agent: the line says where from (DECISIONS 210).
    const who = c.from ? `${c.from.line}:\n` : c.author?.trim() ? `${c.author.trim()} wrote:\n` : "";
    const comment = c.comment.trim();
    return `${who}${quoted(c.text)}${comment ? `\n\n${comment}` : ""}`;
  });
  const body = message.trim();
  if (body) blocks.push(body);
  return blocks.join("\n\n");
}

/** The first words of a quote on one line, cut at a word with an ellipsis. */
export function citeWords(text: string, max = 60): string {
  const flat = text.replace(/\s+/g, " ").trim();
  if (flat.length <= max) return flat;
  const cut = flat.slice(0, max - 1);
  const at = cut.lastIndexOf(" ");
  return `${(at > max / 2 ? cut.slice(0, at) : cut).replace(/[\s.,;:]+$/, "")}…`;
}

export interface Part {
  kind: "quote" | "text";
  text: string;
}

/** A message you sent, in quotes and the rest, to show its quotes as quotes. Lines starting with ">" are quoted. */
export function splitQuotes(text: string): Part[] {
  const parts: Part[] = [];
  const push = (kind: Part["kind"], line: string) => {
    const last = parts.at(-1);
    if (last?.kind === kind) last.text += `\n${line}`;
    else parts.push({ kind, text: line });
  };
  for (const line of text.split("\n")) {
    const q = /^>\s?(.*)$/.exec(line);
    push(q ? "quote" : "text", q ? q[1]! : line);
  }
  if (!parts.some((p) => p.kind === "quote")) return [{ kind: "text", text }];
  // Between quotes, each paragraph on its own: a comment, then "triage wrote:" over the next quote.
  return parts.flatMap((p): Part[] =>
    p.kind === "quote"
      ? [p]
      : p.text
          .split(/\n{2,}/)
          .map((t) => t.replace(/^\n+|\n+$/g, ""))
          .filter((t) => t !== "")
          .map((t) => ({ kind: "text", text: t })),
  );
}
