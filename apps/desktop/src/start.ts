// What the app says when the daemon does not start. No Electron, so the tests
// run in plain Node (test/start.test.ts).
//
// And what it says while it waits: a daemon that rebuilds the history after an
// update answers nothing until it is done, a minute or more on a long history
// (DECISIONS 323).
//
// The app is often the only Semper someone installed: `semper` is not on their
// PATH, so the dialog never says "run semper doctor". It says what the daemon
// said as it stopped, else the full path of the daemon to run doctor with, and
// where the log is.
import fs from "node:fs";

/** How far the daemon is with rebuilding the history. */
export interface Rebuild {
  done: number;
  of: number;
}

/** The last thing the daemon said about the rebuild (rebuildLines in internal/cli/serve.go), or null. */
export function rebuildSaid(text: string): Rebuild | null {
  let found: Rebuild | null = null;
  for (const m of text.matchAll(/^Updating your history: (\d+) of (\d+)\./gm)) found = { done: Number(m[1]), of: Number(m[2]) };
  return found;
}

/** How often the app asks whether the daemon answers. */
export const ASK_EVERY_MS = 250;
/** After this long the app shows a window that says what it waits for. A usual start is quicker. */
export const SAY_AFTER_MS = 1200;
/** A daemon that runs but neither answers nor gets further is given this long. */
const GIVE_UP_AFTER_MS = 90_000;

/**
 * How long the app has waited since the daemon last got further. It adds up
 * the waits themselves, not the clock: a computer that sleeps through the
 * start did not wait.
 */
export class Patience {
  private quiet = 0;
  private total = 0;
  private done = -1;

  /** Counts one wait, with what the daemon last said. */
  waited(ms: number, r: Rebuild | null): void {
    this.total += ms;
    this.quiet += ms;
    if (r && r.done !== this.done) {
      this.done = r.done;
      this.quiet = 0;
    }
  }

  get isOver(): boolean {
    return this.quiet >= GIVE_UP_AFTER_MS;
  }

  get shouldSay(): boolean {
    return this.total >= SAY_AFTER_MS;
  }
}

const RESTART_WAITS_MS = [500, 2_000, 5_000, 15_000, 30_000];
const RESTART_WINDOW_MS = 10 * 60_000;

/**
 * When to start a daemon that stopped under the open app (DECISIONS 325):
 * soon at first, then later, and after five stops in ten minutes not by
 * itself any more: something is wrong that starting again does not fix.
 */
export class Restarts {
  private at: number[] = [];

  /** How long to wait before starting it again, or null: ask the person. */
  next(now: number): number | null {
    this.at = this.at.filter((t) => now - t < RESTART_WINDOW_MS);
    const wait = RESTART_WAITS_MS[this.at.length];
    if (wait === undefined) return null;
    this.at.push(now);
    return wait;
  }

  /** The person said to try again. */
  clear(): void {
    this.at = [];
  }
}

export interface StartWords {
  title: string;
  note: string;
  /** From 0 to 1, or null when the app cannot tell. */
  part: number | null;
}

/** What the small window says while the daemon starts. */
export function startWords(r: Rebuild | null): StartWords {
  if (!r || r.of === 0) return { title: "Starting Semper", note: "", part: null };
  const n = (x: number) => x.toLocaleString("en-US");
  return {
    title: "Updating your history",
    note: `${n(r.done)} of ${n(r.of)}. This happens once after an update. If you quit now, it starts over next time.`,
    part: r.done / r.of,
  };
}

/** What closeStart needs of the small window (Electron's BrowserWindow). */
interface StartWindow {
  isDestroyed(): boolean;
  setProgressBar(part: number): void;
  destroy(): void;
}

/**
 * Closes the small window, and takes its bar off first: macOS draws it on the
 * app's Dock icon, where it would stay for as long as the app is open.
 */
export function closeStart(w: StartWindow | null): void {
  if (!w || w.isDestroyed()) return;
  w.setProgressBar(-1);
  w.destroy();
}

/**
 * The small window's page. It loads nothing and runs no script of its own; the
 * app puts the words in (startScript). The colors are tokens.css's grays.
 */
export const START_PAGE = `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Semper</title>
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
<style>
:root { color-scheme: dark light; --bg: #111113; --text: #edeef0; --dim: #b0b4ba; --line: #2e3135; }
@media (prefers-color-scheme: light) { :root { --bg: #f9f9fb; --text: #1c2024; --dim: #60646c; --line: #e0e1e6; } }
body { margin: 0; height: 100vh; box-sizing: border-box; padding: 24px 28px 0; background: var(--bg); color: var(--text);
  font: 14px/1.45 -apple-system, BlinkMacSystemFont, "SF Pro Text", system-ui, "Segoe UI", Roboto, sans-serif;
  display: flex; flex-direction: column; justify-content: center; -webkit-app-region: drag; user-select: none; cursor: default; }
h1 { margin: 0; font-size: 15px; font-weight: 600; }
p { margin: 6px 0 0; color: var(--dim); font-size: 13px; min-height: 38px; font-variant-numeric: tabular-nums; }
#bar { height: 3px; margin-top: 14px; border-radius: 2px; background: var(--line); overflow: hidden; }
#part { height: 100%; width: 0; background: var(--dim); transition: width .4s; }
#bar[hidden] { display: block; visibility: hidden; }
@media (prefers-reduced-motion: reduce) { #part { transition: none; } }
svg { height: 26px; align-self: flex-start; margin-bottom: 12px; }
</style></head><body><svg viewBox="0 0 83.57 100" aria-hidden="true"><path d="M61.72 31.26C60.28 29.04 59.16 27.94 57.25 26.42C55.35 24.91 53.01 23.51 50.26 22.47C47.4 21.38 44.06 20.72 40.61 20.77C37.29 20.83 33.89 21.54 31 22.76C28.11 23.98 25.8 25.76 24.5 27.43C23.19 29.11 22.93 30.53 23.06 31.2C23.19 31.88 23.46 31.94 24 32.33C24.57 32.74 25.61 33.45 27.93 34.2C30.16 34.92 33.57 35.58 37.55 36.23C41.53 36.88 45.82 37.52 50.27 38.31C54.73 39.11 59.71 40.09 64.9 42.29C70.09 44.5 75.32 48.1 78.85 53.08C82.38 58.06 84.08 64.42 83.42 70.4C82.73 76.62 79.72 82.19 75.65 86.55C71.74 90.74 66.82 93.95 61.48 96.2C56.14 98.46 50.36 99.67 44.67 100A10.36 10.36 0 0 1 43.75 79.29C47.07 79.16 50.46 78.43 53.3 77.17C56.14 75.9 58.38 74.1 59.61 72.44C60.89 70.72 61.04 69.33 60.86 68.72C60.68 68.14 60.43 68.08 59.82 67.65C59.2 67.21 58.07 66.51 55.75 65.79C53.44 65.07 49.95 64.42 45.93 63.76C41.91 63.11 37.63 62.48 33.15 61.66C28.48 60.82 23.2 59.73 17.81 57.23C12.63 54.82 7.55 50.95 4.29 45.77C1.04 40.6 -0.26 34.15 0.74 28.25C1.74 22.34 4.79 17.14 8.78 13.03C12.78 8.92 17.74 5.79 23.12 3.61C28.5 1.43 34.29 0.27 39.97 0.04C45.87 -0.19 51.63 0.54 56.89 2.1C61.94 3.61 66.54 5.87 70.51 8.76C74.47 11.66 78.13 15.72 80.35 19.12A11.12 11.12 0 0 1 61.72 31.26Z" fill="currentColor"/><circle cx="12.93" cy="74.88" r="12.93" fill="currentColor"/></svg><h1 id="title" role="status">Starting Semper</h1><p id="note"></p>
<div id="bar" role="progressbar" aria-labelledby="title" aria-valuemin="0" aria-valuemax="100" hidden><div id="part"></div></div>
</body></html>`;

/** The script that puts w in the small window. */
export function startScript(w: StartWords): string {
  const percent = w.part === null ? 0 : Math.round(Math.min(1, Math.max(0, w.part)) * 100);
  return `(() => {
  const at = (id) => document.getElementById(id);
  const say = (id, s) => { if (at(id).textContent !== s) at(id).textContent = s; };
  say("title", ${JSON.stringify(w.title)});
  say("note", ${JSON.stringify(w.note)});
  at("bar").hidden = ${w.part === null};
  at("bar").setAttribute("aria-valuenow", "${percent}");
  at("part").style.width = "${percent}%";
})()`;
}

const LOG_TAIL = 64 * 1024;

/** What the log got after offset (where this daemon started writing), at most its last 64 KiB. Empty when it cannot be read. */
export function logSince(file: string, offset: number): string {
  try {
    const size = fs.statSync(file).size;
    const from = Math.max(offset, size - LOG_TAIL);
    if (size <= from) return "";
    const buf = Buffer.alloc(size - from);
    const fd = fs.openSync(file, "r");
    try {
      fs.readSync(fd, buf, 0, buf.length, from);
    } finally {
      fs.closeSync(fd);
    }
    return buf.toString("utf8");
  } catch {
    return "";
  }
}

/** The daemon's last error: a line `semper: <error>`, as cmd/semper prints it. Else null. */
export function daemonError(text: string): string | null {
  let found: string | null = null;
  for (const line of text.split(/\r?\n/)) {
    if (!line.startsWith("semper: ")) continue;
    const error = line.slice("semper: ".length).trim();
    if (error) found = error;
  }
  return found;
}

// store.ErrSchemaTooNew: the data was saved by a newer Semper (internal/store/migrate.go).
const SCHEMA_TOO_NEW = "database schema is newer than this semper";

export interface StartFailure {
  /** What the daemon said as it stopped, or null when it said nothing. */
  reason: string | null;
  /** The daemon's log, as shown to the person. */
  log: string;
  /** The daemon binary inside the app. */
  daemon: string;
}

/** The dialog's words: what happened, then what to do. */
export function startFailure(f: StartFailure): string {
  const log = `The log is at ${f.log}.`;
  if (f.reason?.includes(SCHEMA_TOO_NEW)) {
    return `Your Semper data was saved by a newer Semper, and this one cannot open it. Install the newest Semper, then open it again.\n\n${log}`;
  }
  // The daemon's words (internal/daemon/ports.go): a page there could look like Semper's.
  if (f.reason?.includes("Another user of this computer")) {
    return `Another user of this computer has the port Semper needs, so Semper did not start. A page at Semper's address is not Semper's now: type nothing there. Ask them to quit that program, or restart the computer. Then open Semper again.\n\nSemper said: ${f.reason}\n\n${log}`;
  }
  if (f.reason && /address already in use|Only one usage of each socket address/.test(f.reason)) {
    return `Another program on this computer uses the port Semper needs. Quit it, then open Semper again. If you do not know which one it is, restart the computer.\n\nSemper said: ${f.reason}\n\n${log}`;
  }
  if (f.reason) return `Semper stopped while starting. It said: ${f.reason}\n\n${log}`;
  const daemon = f.daemon.includes(" ") ? `"${f.daemon}"` : f.daemon;
  return `Semper did not answer.\n\nTo see why, run this in a terminal:\n${daemon} doctor\n\n${log}`;
}
