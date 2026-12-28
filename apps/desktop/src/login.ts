// Opening Semper when the person logs in (DECISIONS 327). Off until they turn
// it on in Settings. Opened by the login, Semper stays in the menu bar with no
// window. Pure, so it is tested without Electron.

/** What Windows passes back to the app when the login opened it. macOS says so itself. */
export const AT_LOGIN = "--at-login";

/**
 * needs_ok: asked for, and the system waits for the person to allow it.
 * move_first: the app runs from outside Applications, where macOS would later find nothing.
 * refused: the system did not take the change.
 */
export type LoginNote = "needs_ok" | "move_first" | "refused";

export interface LoginState {
  on: boolean;
  note?: LoginNote;
}

/** The part of Electron's LoginItemSettings that counts here. */
export interface SystemSays {
  openAtLogin?: boolean;
  /** macOS 13 and later. */
  status?: string;
  /** macOS. */
  wasOpenedAtLogin?: boolean;
}

/**
 * Only the installed app: a development build would register Electron itself.
 * Not on Linux: Electron has no login items there.
 */
export function offersLogin(platform: string, packaged: boolean): boolean {
  return packaged && (platform === "darwin" || platform === "win32");
}

/** What to show, from what the system says now, and after a change what was asked. */
export function loginState(s: SystemSays, opts: { asked?: boolean; movable?: boolean } = {}): LoginState {
  const waits = s.status === "requires-approval";
  const on = waits || s.openAtLogin === true;
  if (opts.asked !== undefined && opts.asked !== on) return { on, note: "refused" };
  if (waits) return { on, note: "needs_ok" };
  if (!on && opts.movable) return { on, note: "move_first" };
  return { on };
}

export function openedAtLogin(s: SystemSays, argv: readonly string[]): boolean {
  return s.wasOpenedAtLogin === true || argv.includes(AT_LOGIN);
}
