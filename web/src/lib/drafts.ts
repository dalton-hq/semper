// Composer drafts, one per agent (and one for the launcher), kept while the
// tab is open. A store outside React, so Undo on a held message can put its
// text back from anywhere.
import { useCallback, useSyncExternalStore } from "react";

const drafts = new Map<string, string>();
const listeners = new Set<() => void>();

function notify(): void {
  for (const l of [...listeners]) l();
}

function subscribe(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

export function getDraft(key: string): string {
  return drafts.get(key) ?? "";
}

export function setDraft(key: string, text: string): void {
  if (getDraft(key) === text) return;
  if (text) drafts.set(key, text);
  else drafts.delete(key);
  notify();
}

/** Forgets every draft. For tests. */
export function clearDrafts(): void {
  drafts.clear();
  notify();
}

/** Puts an undone message back: alone when the box is empty, else above what was typed since. */
export function restoreDraft(key: string, text: string): void {
  const now = getDraft(key);
  setDraft(key, now.trim() === "" ? text : `${text}\n\n${now}`);
}

/** The draft under a key and its setter. */
export function useDraft(key: string): [string, (text: string) => void] {
  const text = useSyncExternalStore(
    subscribe,
    () => getDraft(key),
    () => getDraft(key),
  );
  const set = useCallback((v: string) => setDraft(key, v), [key]);
  return [text, set];
}
