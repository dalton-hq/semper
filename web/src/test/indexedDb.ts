// jsdom has no IndexedDB. This is the part of one that the sign-in uses
// (lib/session.ts): databases with stores of plain keys. tools/launch/cookie.mjs
// runs the same code in a real browser.
import { readFileSync } from "node:fs";

type Handler = (() => void) | null;

class Request {
  onsuccess: Handler = null;
  onerror: Handler = null;
  onblocked: Handler = null;
  onupgradeneeded: Handler = null;
  result: unknown;
  error: Error | null = null;
  constructor(work: (r: Request) => void) {
    setTimeout(() => {
      try {
        work(this);
        this.onsuccess?.();
      } catch (e) {
        this.error = e as Error;
        this.onerror?.();
      }
    }, 0);
  }
}

export class Databases {
  private all = new Map<string, Map<string, Map<string, unknown>>>();

  open(name: string): Request {
    return new Request((r) => {
      const fresh = !this.all.has(name);
      const stores = this.all.get(name) ?? new Map<string, Map<string, unknown>>();
      this.all.set(name, stores);
      r.result = {
        objectStoreNames: { contains: (s: string) => stores.has(s) },
        createObjectStore: (s: string) => stores.set(s, new Map()),
        close: () => {},
        transaction: (s: string) => {
          const store = stores.get(s);
          if (!store) throw new DOMException("No such store", "NotFoundError");
          const t = {
            oncomplete: null as Handler,
            objectStore: () => ({
              get: (k: string) => new Request((g) => void (g.result = store.get(k))),
              put: (v: unknown, k: string) =>
                new Request(() => {
                  store.set(k, v);
                  setTimeout(() => t.oncomplete?.(), 0);
                }),
            }),
          };
          return t;
        },
      };
      if (fresh) r.onupgradeneeded?.();
    });
  }

  deleteDatabase(name: string): Request {
    return new Request(() => void this.all.delete(name));
  }

  /** What any page on Semper's address can put there. */
  plant(name: string, store: string, key: string, value: unknown): void {
    this.all.set(name, new Map([[store, new Map([[key, value]])]]));
  }
}

/** The page's key as the browser holds it, from the word Semper gives. */
export function keyFrom(word: string, extractable = false): Promise<CryptoKey> {
  return crypto.subtle.importKey("raw", new TextEncoder().encode(word), { name: "HMAC", hash: "SHA-256" }, extractable, ["sign"]);
}

/** Signs this browser in with the word: runs the sign-in page's own script. Says whether it went on to the app. */
export async function signInWith(word: string): Promise<boolean> {
  const page = document.implementation.createHTMLDocument();
  page.body.dataset.key = word;
  page.body.innerHTML = '<p id="no" hidden></p>';
  const no = page.getElementById("no")!;
  const script = readFileSync("../internal/api/signin.js", "utf8");
  let to = "";
  new Function("document", "location", script)(page, { replace: (path: string) => (to = path) });
  while (!to && no.hidden) await new Promise((r) => setTimeout(r, 1));
  if (page.body.dataset.key) throw new Error("the key is still in the page");
  return to === "/";
}

/** A browser with nothing in it. */
export function freshDatabases(): Databases {
  const d = new Databases();
  Object.defineProperty(globalThis, "indexedDB", { value: d, configurable: true, writable: true });
  return d;
}
