// Your edits to an email draft, one per ask, kept while the
// tab is open: the dock, the Inbox and the launcher show the same edits. A
// store outside React, so an answer can read them when it is given.
import { useCallback, useSyncExternalStore } from "react";
import type { DraftEdits, EmailField } from "./email";

const edits = new Map<string, DraftEdits>();
const listeners = new Set<() => void>();

function notify(): void {
  for (const l of [...listeners]) l();
}

function subscribe(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

export function getDraftEdits(interruptId: string): DraftEdits | undefined {
  return edits.get(interruptId);
}

/** Changes one field. hash is the draft's version you are editing; the first edit keeps it. */
export function editDraft(interruptId: string, hash: string, field: EmailField, value: string): void {
  const old = edits.get(interruptId);
  if (old?.fields[field] === value) return;
  edits.set(interruptId, { hash: old?.hash ?? hash, fields: { ...old?.fields, [field]: value } });
  notify();
}

/** Undo edits: the draft as the provider wrote it. */
export function clearDraftEdits(interruptId: string): void {
  if (edits.delete(interruptId)) notify();
}

/** Forgets every edit. For tests. */
export function clearAllDraftEdits(): void {
  edits.clear();
  notify();
}

export function useDraftEdits(interruptId: string | undefined): DraftEdits | undefined {
  const get = useCallback(() => (interruptId ? edits.get(interruptId) : undefined), [interruptId]);
  return useSyncExternalStore(subscribe, get, get);
}
