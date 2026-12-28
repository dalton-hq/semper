// Every key Semper keeps in browser storage starts with this prefix
// ("semper.theme"). tools/rename rewrites it with the rest of the code.
export const STORAGE_PREFIX = "semper.";

// The prefixes from before a rename, newest first (DECISIONS 070). The line is
// marked rename:keep, so tools/rename leaves it as it is.
export const FORMER_STORAGE_PREFIXES: readonly string[] = ["orus."]; // rename:keep

/**
 * Copies each key under a former prefix to the current prefix, once per
 * storage, so settings, drafts and recent picks survive a rename. A key the
 * current version already wrote is never overwritten, and the former keys
 * stay. A marker key remembers the copy, so a setting removed later is not
 * brought back. Returns how many keys were copied.
 */
export function carryOverStorage(
  storage: Storage,
  current: string = STORAGE_PREFIX,
  former: readonly string[] = FORMER_STORAGE_PREFIXES,
): number {
  let copied = 0;
  try {
    for (const prefix of former) {
      if (prefix === current) continue;
      const marker = `${current}carriedFrom:${prefix}`;
      if (storage.getItem(marker) !== null) continue;
      const keys: string[] = [];
      for (let i = 0; i < storage.length; i++) {
        const k = storage.key(i);
        if (k !== null && k.startsWith(prefix)) keys.push(k);
      }
      for (const k of keys) {
        const to = current + k.slice(prefix.length);
        const v = storage.getItem(k);
        if (v === null || storage.getItem(to) !== null) continue;
        storage.setItem(to, v);
        copied++;
      }
      storage.setItem(marker, "1");
    }
  } catch {
    // Storage blocked or full: the app works with its defaults.
  }
  return copied;
}

/** Carries both local and session storage over. Call before anything reads them. */
export function carryOverBrowserStorage(): void {
  for (const get of [() => window.localStorage, () => window.sessionStorage]) {
    try {
      carryOverStorage(get());
    } catch {
      // Storage is not allowed here: nothing to carry.
    }
  }
}
