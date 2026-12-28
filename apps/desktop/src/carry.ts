// What the desktop app carries over from before a rename (DECISIONS 070): the
// environment variables and the app's data folder, where Chromium keeps the
// page's settings. The daemon moves the Semper home itself. No Electron here, so
// Node's test runner can load it.
import fs from "node:fs";
import path from "node:path";

/** The app's name. tools/rename rewrites it with the rest of the code. */
export const APP_NAME = "Semper";

/** Every environment variable the app and its daemon read starts with this. */
export const ENV_PREFIX = "SEMPER_";

// The names from before a rename, newest first. The lines are marked
// rename:keep, so tools/rename leaves them as they are; an entry equal to the
// current name, as before the sweep that retires it, is skipped.
export const FORMER_APP_NAMES: readonly string[] = ["Orus"]; // rename:keep
export const FORMER_ENV_PREFIXES: readonly string[] = ["ORUS_"]; // rename:keep

export type Adopted = { old: string; new: string };

/**
 * Sets each variable under a former prefix under the current prefix, when the
 * current variable is not set at all, so the rest of the app and the daemon it
 * starts read only current names. A current variable set to anything, even
 * empty, wins; nothing is set when neither is, so the dev guardrail stays closed.
 */
export function adoptFormerEnv(env: NodeJS.ProcessEnv, current = ENV_PREFIX, former: readonly string[] = FORMER_ENV_PREFIXES): Adopted[] {
  const out: Adopted[] = [];
  for (const prefix of former) {
    if (prefix === current) continue;
    for (const [k, v] of Object.entries(env)) {
      if (!k.startsWith(prefix) || k.length === prefix.length || v === undefined) continue;
      const nk = current + k.slice(prefix.length);
      if (nk in env) continue;
      env[nk] = v;
      out.push({ old: k, new: nk });
    }
  }
  return out;
}

/**
 * The data folders the app had under each former name, newest first, next to
 * the current one. Electron names the folder after the app ("Semper"), or after
 * the package in a development run ("semper-desktop"), so the name is swapped in
 * the folder's own name.
 */
export function formerFolders(userData: string, current = APP_NAME, former: readonly string[] = FORMER_APP_NAMES): string[] {
  const base = path.basename(userData);
  const out: string[] = [];
  for (const name of former) {
    if (name === current) continue;
    let swapped = base;
    if (base.includes(current)) swapped = base.replace(current, name);
    else if (base.includes(current.toLowerCase())) swapped = base.replace(current.toLowerCase(), name.toLowerCase());
    if (swapped !== base) out.push(path.join(path.dirname(userData), swapped));
  }
  return out;
}

/**
 * Copies the newest former data folder to userData when userData does not
 * exist yet, and returns the folder it copied from. The former folder stays,
 * and its single-instance lock is not copied. Call before the app is ready and
 * before it takes its single-instance lock: both create userData.
 */
export function carryUserData(userData: string, formers: readonly string[]): string | undefined {
  if (fs.existsSync(userData)) return undefined;
  for (const from of formers) {
    if (!fs.existsSync(from) || !fs.statSync(from).isDirectory()) continue;
    fs.cpSync(from, userData, {
      recursive: true,
      verbatimSymlinks: true,
      filter: (src) => !path.basename(src).startsWith("Singleton"),
    });
    return from;
  }
  return undefined;
}
