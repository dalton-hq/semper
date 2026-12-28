// A notification the page asks the main process to show (web/src/lib/notifications.tsx,
// through the preload bridge). The page decides what and when; the main process
// only checks the shape, shows plain text, and opens a page of Semper on a click.

export interface Note {
  /** A newer note in the same group replaces the older one. */
  group: string;
  title: string;
  body: string;
  /** The page a click opens. */
  path: string;
}

const MAX_TITLE = 100;
const MAX_BODY = 300;
const MAX_GROUP = 200;

// The Inbox, an agent's thread, or a run: one path segment, no query, no spaces.
const PAGE = /^\/(?:(?:agent|run)\/[^/?#\s\\]+)?$/;

/** The page to open: one of Semper's own, or the Inbox. */
export function safePath(path: string): string {
  return PAGE.test(path) && !path.includes("..") ? path : "/";
}

function text(v: unknown, max: number): string {
  if (typeof v !== "string") return "";
  // Plain text only: no control characters.
  const clean = Array.from(v)
    .filter((ch) => {
      const c = ch.codePointAt(0) ?? 0;
      return c >= 0x20 && c !== 0x7f;
    })
    .join("")
    .trim();
  return clean.length > max ? `${clean.slice(0, max - 1)}…` : clean;
}

/** The note, or undefined when what came over the bridge is not one. */
export function parseNote(v: unknown): Note | undefined {
  if (typeof v !== "object" || v === null || Array.isArray(v)) return undefined;
  const o = v as Record<string, unknown>;
  if (typeof o.path !== "string") return undefined;
  const title = text(o.title, MAX_TITLE);
  const body = text(o.body, MAX_BODY);
  if (!title || !body) return undefined;
  return { group: text(o.group, MAX_GROUP), title, body, path: safePath(o.path) };
}

/** What the system did with a note, sent back to the page (Settings' test says it). */
export interface NoteResult {
  group: string;
  shown: boolean;
  error?: string;
}

/** The result for the page: shown, or not with the system's own words as plain text. */
export function noteResult(group: string, outcome: { shown: true } | { error: unknown }): NoteResult {
  if ("shown" in outcome) return { group, shown: true };
  const raw = outcome.error instanceof Error ? outcome.error.message : outcome.error;
  return { group, shown: false, error: text(raw, MAX_BODY) || "no reason given" };
}
