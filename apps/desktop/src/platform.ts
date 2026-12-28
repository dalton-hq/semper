// What differs between macOS, Windows and Linux in the shell. Pure, so the
// tests run in plain Node (test/platform.test.ts).

/** The daemon's file name, in the app's resources and in the repo's bin/. */
export function daemonFile(platform: NodeJS.Platform): string {
  return platform === "win32" ? "semper.exe" : "semper";
}

/**
 * How the window gets its one-time sign-in link. Node reaches the daemon's
 * Unix socket on macOS and Linux. On Windows it can only reach named pipes, so
 * the app runs `semper open --print`, whose Go code reaches the socket.
 */
export function signInRoute(platform: NodeJS.Platform): "socket" | "cli" {
  return platform === "win32" ? "cli" : "socket";
}

/** The sign-in link `semper open --print` wrote: one line, on the daemon's origin. Else null. */
export function printedLink(stdout: string, origin: string): string | null {
  const lines = stdout.split(/\r?\n/).filter((l) => l.trim() !== "");
  if (lines.length !== 1) return null;
  const link = lines[0]!.trim();
  return link.startsWith(origin + "/auth?") ? link : null;
}

/**
 * The tray image in assets/. macOS tints a template image for light and dark
 * menu bars. Windows and Linux show images as they are, so they get the S on
 * its dark square, which shows on any taskbar.
 */
export function trayIcon(platform: NodeJS.Platform): string {
  return platform === "darwin" ? "trayTemplate.png" : "tray.png";
}

/** Semper draws no frame of its own, so a frame inside the window may only be blank. */
export function frameMayNavigate(url: string): boolean {
  return url === "about:blank" || url === "about:srcdoc";
}

/**
 * Whether a new window is for a file Semper keeps, such as an image in a
 * message opened full size. Only this app's window is signed in, so it opens
 * here and not in the browser.
 */
export function isKeptFile(url: string, origin: string): boolean {
  try {
    const u = new URL(url);
    return u.origin === origin && u.pathname.startsWith("/attachments/");
  } catch {
    return false;
  }
}

/**
 * Whether a link may leave Semper for the system to open (DECISIONS 197): a
 * web page, an email (mailto:), a phone number (tel:, digits and an optional
 * +, as Semper writes it), an Apple Maps search (maps://?q=, as Semper writes
 * it for a street address) or Grok Bot's app. Anything else stays shut: no
 * file, script, share or other app's scheme.
 */
export function mayOpenOutside(url: string): boolean {
  if (/^tel:/i.test(url)) return /^tel:\+?\d{3,15}$/i.test(url);
  if (/^maps:/i.test(url)) return /^maps:\/\/\?q=[^#]+$/i.test(url);
  if (/^mailto:/i.test(url)) return /^mailto:[^@\s]+@[^@\s]+$/i.test(url.split("?", 1)[0] ?? "");
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    return false;
  }
  return u.protocol === "https:" || u.protocol === "http:" || u.protocol === "grokbot:";
}

/**
 * Stop all in the menu bar (DECISIONS 204): it opens Semper at /stop, the
 * review of every agent working now. Nothing stops from the menu itself: the
 * person still reviews the list and clicks, with the Undo window.
 */
export const TRAY_STOP_ALL = { label: "Stop all agents…", path: "/stop" } as const;

/**
 * Whether a load ended because the page went on to another one. The sign-in
 * page does, as soon as it kept its key (DECISIONS 373): Electron's loadURL
 * then fails with ERR_ABORTED, sometimes, and nothing is wrong.
 */
export function wentOn(err: unknown): boolean {
  return (err as { code?: unknown } | undefined)?.code === "ERR_ABORTED";
}
