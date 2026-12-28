// What the composer replies to, per agent (DECISIONS 193): set by Reply on a
// message in the thread, shown over the box, and cleared once the message
// goes. A store outside React, like drafts: it lives while the tab is open and
// survives a trip to another thread. The text helpers are pure.
import { useSyncExternalStore } from "react";
import { withCitations } from "./citations";

export interface ReplyTo {
  /** The message replied to: SendPrompt.reply_to_entry_id. */
  entryId: string;
  /** The run it is in, to show it when it is not on screen. */
  runId: string;
  /** Its words. Untrusted text. */
  text: string;
  /** Who wrote it: the agent's name, or a group chat member's. */
  author: string;
  /** That agent, when Semper lists it. */
  authorBotKey?: string;
  /** A message you sent: always quoted, never linked (DECISIONS 194). */
  mine?: boolean;
}

/** The most of a message a quoted reply carries: enough to say which one. */
export const REPLY_QUOTE_CHARS = 400;

const store = new Map<string, ReplyTo>();
const listeners = new Set<() => void>();

function notify(): void {
  for (const l of [...listeners]) l();
}

function subscribe(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

/** Aims a draft at a message, or (undefined) at none. */
export function setReplyTo(key: string, reply: ReplyTo | undefined): void {
  if (reply) store.set(key, reply);
  else if (store.has(key)) store.delete(key);
  else return;
  notify();
}

export function getReplyTo(key: string): ReplyTo | undefined {
  return store.get(key);
}

/** Undo: the message's reply comes back, unless the draft replies to another one by now. */
export function restoreReplyTo(key: string, reply: ReplyTo | undefined): void {
  if (reply && !store.has(key)) setReplyTo(key, reply);
}

/** Forgets every reply. For tests. */
export function clearReplies(): void {
  store.clear();
  notify();
}

export function useReplyTo(key: string): ReplyTo | undefined {
  return useSyncExternalStore(
    subscribe,
    () => store.get(key),
    () => store.get(key),
  );
}

/** The start of a long message, cut at a word, with an ellipsis. */
export function replyExcerpt(text: string, max = REPLY_QUOTE_CHARS): string {
  const t = text.trim();
  if (t.length <= max) return t;
  const cut = t.slice(0, max - 1);
  const at = Math.max(cut.lastIndexOf(" "), cut.lastIndexOf("\n"));
  return `${(at > max / 2 ? cut.slice(0, at) : cut).replace(/[\s.,;:]+$/, "")}…`;
}

/**
 * The words that go where the provider cannot link a reply to a message: the
 * message quoted, who wrote it over the quote, then the rest. Its start only,
 * when it is long: enough for the agent to know which message.
 */
export function quoteReply(reply: ReplyTo, message: string): string {
  const author = reply.mine ? "You" : reply.author.trim() || undefined;
  return withCitations([{ id: "", source: "", runId: "", text: replyExcerpt(reply.text), comment: "", author, start: 0, end: 0 }], message);
}
