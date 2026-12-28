// Whether Semper offers Pause and Resume on routines: a
// setting, off until turned on. Turning a routine off changes
// what an agent does on its own, so it starts off. Kept per browser for now,
// like the Undo window. Run now and the routines list do not depend on it, and
// every pause or resume still waits for a click and the Undo window.
import { useSyncExternalStore } from "react";

const KEY = "semper.routinePause";
const listeners = new Set<() => void>();
// Used only when storage is blocked.
let fallback: boolean | undefined;

export function readRoutinePause(): boolean {
  try {
    return window.localStorage.getItem(KEY) === "on";
  } catch {
    return fallback ?? false;
  }
}

export function setRoutinePause(on: boolean): void {
  try {
    if (on) window.localStorage.setItem(KEY, "on");
    else window.localStorage.removeItem(KEY);
  } catch {
    fallback = on;
  }
  for (const l of [...listeners]) l();
}

function subscribe(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

export function useRoutinePause(): boolean {
  return useSyncExternalStore(subscribe, readRoutinePause, () => false);
}
