// How long a typed message waits, with Undo, before it is sent: Off, 3, 5 or
// 10 s (DECISIONS 041). Kept per browser for now, like the theme; it moves to
// the daemon when settings sync. Every held action reads it: the thread
// composer and the launcher, one agent or several.
import { useSyncExternalStore } from "react";
import { SEND_HOLD_MS } from "./pending";

export const HOLD_CHOICES: readonly number[] = [0, 3_000, 5_000, 10_000];

const HOLD_KEY = "semper.sendHold";
const listeners = new Set<() => void>();

/** The stored choice, or 5 s. */
export function readHold(): number {
  try {
    const v = Number(window.localStorage.getItem(HOLD_KEY));
    return window.localStorage.getItem(HOLD_KEY) !== null && HOLD_CHOICES.includes(v) ? v : SEND_HOLD_MS;
  } catch {
    return SEND_HOLD_MS;
  }
}

export function setHold(ms: number): void {
  if (!HOLD_CHOICES.includes(ms)) return;
  try {
    if (ms === SEND_HOLD_MS) window.localStorage.removeItem(HOLD_KEY);
    else window.localStorage.setItem(HOLD_KEY, String(ms));
  } catch {
    // Storage is blocked: the choice holds until the page reloads.
    fallback = ms;
  }
  for (const l of [...listeners]) l();
}

// Used only when storage is blocked.
let fallback: number | undefined;

function subscribe(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

function snapshot(): number {
  return fallback ?? readHold();
}

/** The Undo window in ms; 0 is Off. */
export function useHold(): number {
  return useSyncExternalStore(subscribe, snapshot, snapshot);
}

/** "Off", "3 s". */
export function holdWords(ms: number): string {
  return ms === 0 ? "Off" : `${ms / 1000} s`;
}
