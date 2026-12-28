// Whether Semper answers this page (DECISIONS 325). Semper can stop under an
// open page: what it shows then is from before, and it says so.
import { useQuery, type QueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { desktopBridge } from "./desktop";
import type { Alive } from "./liveShare";
import { dayClock } from "./time";

export interface AliveState {
  alive: Alive;
  /** When that began: for "down", the last moment Semper answered, near enough. */
  since: Date;
}

const KEY = ["alive"] as const;
const UP: AliveState = { alive: "up", since: new Date(0) };

/** A stop shorter than this is not worth a word: a restart after an update, a computer waking up. */
export const SAY_AFTER_MS = 2_500;

export function noteAlive(client: QueryClient, alive: Alive, now = new Date()): void {
  client.setQueryData<AliveState>(KEY, { alive, since: now });
}

export function useAlive(): AliveState {
  // Nothing to fetch: the feed sets it (lib/live.ts).
  return useQuery({ queryKey: KEY, queryFn: () => UP, enabled: false, initialData: UP, staleTime: Infinity }).data;
}

/** Tells the desktop app that Semper does not answer, so it starts it again; once per stop, again each 30 s it lasts. */
export function useAskForRestart(down: boolean): void {
  useEffect(() => {
    const ask = desktopBridge()?.semperDown;
    if (!down || !ask) return;
    ask();
    const t = setInterval(ask, 30_000);
    return () => clearInterval(t);
  }, [down]);
}

/** Asks the desktop app to sign its window in again, once each time the sign-in ends. */
export function useAskToSignIn(out: boolean): void {
  useEffect(() => {
    if (out) desktopBridge()?.signIn?.();
  }, [out]);
}

export type Where = "app" | "browser" | "phone";

/** What the page says: what happened, what the page shows meanwhile, and what to do. */
export function aliveWords(s: AliveState, where: Where, now: Date): { title: string; line: string } | undefined {
  if (s.alive === "up") return undefined;
  if (s.alive === "signed_out") {
    return {
      title: "Your sign-in to Semper ended.",
      line: where === "app" ? "The app is signing in again. If this stays, quit Semper and open it again." : where === "phone" ? "Pair this phone again from Settings on your computer." : "Run semper open in a terminal, or open the Semper app.",
    };
  }
  const from = `What you see is from ${dayClock(s.since, now)}.`;
  switch (where) {
    case "app":
      return { title: "Semper stopped.", line: `${from} The app is starting it again.` };
    case "phone":
      return { title: "Semper does not answer.", line: `${from} Check that your computer is awake and online.` };
    case "browser":
      return { title: "Semper does not answer.", line: `${from} If it does not come back, open the Semper app or run semper serve.` };
  }
}
