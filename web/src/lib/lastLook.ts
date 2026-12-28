// When this browser last looked, for Ask Semper's "overnight" and "since I
// left" (AskSemperRequest.last_visit): the start of your last time away from
// the page (another tab, the window minimized, the app closed) that lasted at
// least 5 minutes, so a glance away does not erase the night. Kept per
// browser. Unknown or older than a week: nothing is sent, and the daemon
// takes 12 h. The snapshot's look-back (main.tsx, a week, for the sidebar's
// previews) is not when you last looked.

export const LAST_LOOK_KEY = "semper.lastLook";
const AWAY_KEY = "semper.awayAt";
/** Shorter than this away is a glance, not a visit. */
export const MIN_AWAY_MS = 5 * 60_000;
const MAX_AWAY_MS = 7 * 24 * 3_600_000;

function read(key: string): number | undefined {
  try {
    const v = Number(window.localStorage.getItem(key));
    return Number.isFinite(v) && v > 0 ? v : undefined;
  } catch {
    return undefined;
  }
}

function write(key: string, v: number | undefined): void {
  try {
    if (v === undefined) window.localStorage.removeItem(key);
    else window.localStorage.setItem(key, String(v));
  } catch {
    // Storage is blocked: Ask Semper falls back to the daemon's 12 h.
  }
}

/** The page was put away. */
export function markAway(at: Date = new Date()): void {
  write(AWAY_KEY, at.getTime());
}

/** The page is back: an absence of 5 minutes or more becomes when you last looked. */
export function markBack(at: Date = new Date()): void {
  const away = read(AWAY_KEY);
  if (away !== undefined && at.getTime() - away >= MIN_AWAY_MS) write(LAST_LOOK_KEY, away);
  write(AWAY_KEY, undefined);
}

/** When you last looked, as Ask Semper should read "overnight", or undefined for the daemon's default. */
export function lastLook(now: Date): Date | undefined {
  const at = read(LAST_LOOK_KEY);
  if (at === undefined) return undefined;
  const away = now.getTime() - at;
  return away > 0 && away <= MAX_AWAY_MS ? new Date(at) : undefined;
}

/** Follows the page being put away and coming back. Called once at start. */
export function watchAway(): void {
  markBack();
  document.addEventListener("visibilitychange", () => (document.visibilityState === "hidden" ? markAway() : markBack()));
  window.addEventListener("pagehide", () => markAway());
}
