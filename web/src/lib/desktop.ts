// The bridge the desktop app's preload gives the page (apps/desktop/src/preload.ts).
// In a plain browser it is not there.
import { Client } from "../gen/semper/v1/semper_pb";

/** A notification for the desktop app's main process to show. */
export interface DesktopNote {
  /** A newer note in the same group replaces the older one. */
  group: string;
  title: string;
  body: string;
  /** The page a click opens: "/", "/agent/<key>" or "/run/<id>". */
  path: string;
}

/** What the system did with a note: shown, or refused with its own words. */
export interface DesktopNoteResult {
  group: string;
  shown: boolean;
  error?: string;
}

/**
 * Whether Semper opens when the person logs in (DECISIONS 327). needs_ok: the
 * system waits for their OK. move_first: the app is not in Applications.
 * refused: the system did not take the change.
 */
export interface LoginState {
  on: boolean;
  note?: "needs_ok" | "move_first" | "refused";
}

/**
 * Where an update of the desktop app stands (DECISIONS 406; apps/desktop/src/update.ts).
 * current: the app is the newest already, and an older Semper answers the page.
 */
export type AppUpdate =
  | { step: "idle" }
  | { step: "current"; version: string }
  | { step: "downloading"; version: string; /** From 0 to 1, or null before the first word. */ part: number | null }
  | { step: "ready"; version: string }
  | { step: "restarting"; version: string }
  | { step: "failed"; version: string; reason: string };

/** Each call answers where the update stands, or null where this app does not update itself. */
export interface UpdateBridge {
  get(): Promise<AppUpdate | null>;
  /** The daemon heard of this newer version: the app downloads it. */
  look(version: string): Promise<AppUpdate | null>;
  retry(): Promise<AppUpdate | null>;
  /** Closes Semper and opens the new one. */
  restart(): Promise<AppUpdate | null>;
  onChange(listener: (state: AppUpdate) => void): () => void;
}

export interface SemperDesktop {
  notify(note: DesktopNote): void;
  /** A click on a notification: the page to open. Returns a function that stops listening. */
  onOpen(listener: (path: string) => void): () => void;
  /** Semper does not answer the page: the app starts it again when it is not running. Absent in desktop apps built before it. */
  semperDown?(): void;
  /** The page is not signed in: the app signs its window in again. Absent in desktop apps built before it (DECISIONS 373). */
  signIn?(): void;
  /** Null where the app cannot do it: Linux, a development build. Absent in desktop apps built before it. */
  openAtLogin?: { get(): Promise<LoginState | null>; set(on: boolean): Promise<LoginState | null> };
  /** Updating the app from inside it. Absent in desktop apps built before it. */
  update?: UpdateBridge;
  /** What the system did with each note. Absent in desktop apps built before it. */
  onNotifyResult?(listener: (result: DesktopNoteResult) => void): () => void;
}

declare global {
  interface Window {
    semperDesktop?: SemperDesktop;
  }
}

/** The desktop app's bridge, when the page runs inside it. */
export function desktopBridge(): SemperDesktop | undefined {
  return typeof window === "undefined" ? undefined : window.semperDesktop;
}

/**
 * Where a command comes from, for the history (DECISIONS 207): the desktop
 * app, or a browser tab. Both reach the same port, so the page says which.
 */
export function thisClient(): Client {
  return desktopBridge() ? Client.DESKTOP : Client.BROWSER;
}
