// Docked asks you folded to one line (DECISIONS 120), by interrupt id, kept
// while the tab is open like the drafts. A store outside React, so Answer
// below in the thread can open the dock again. An ask starts open.
import { useCallback, useSyncExternalStore } from "react";

const folded = new Set<string>();
const listeners = new Set<() => void>();

function notify(): void {
  for (const l of [...listeners]) l();
}

function subscribe(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

export function isFolded(interruptId: string): boolean {
  return folded.has(interruptId);
}

export function setFolded(interruptId: string, fold: boolean): void {
  if (isFolded(interruptId) === fold) return;
  if (fold) folded.add(interruptId);
  else folded.delete(interruptId);
  notify();
}

/** Forgets every fold. For tests. */
export function clearFolds(): void {
  folded.clear();
  notify();
}

/** Whether an ask is folded, and its setter. */
export function useFolded(interruptId: string): [boolean, (fold: boolean) => void] {
  const fold = useSyncExternalStore(
    subscribe,
    () => isFolded(interruptId),
    () => isFolded(interruptId),
  );
  const set = useCallback((f: boolean) => setFolded(interruptId, f), [interruptId]);
  return [fold, set];
}
