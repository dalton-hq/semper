// The page's half of the sign-in (DECISIONS 373, internal/api/guard.go).
//
// A browser sends Semper's cookie to every port on 127.0.0.1, so the cookie
// alone is worth nothing. The other half is a key: the sign-in page leaves it
// in this origin's storage, which no other port can read. The browser signs
// with it and shows it to nobody, this page included: a program that takes
// Semper's port while Semper is closed has this origin too, and could take
// along what a page can read (DECISIONS 392). So the page never sends the key,
// and could not. It proves it: each call carries an HMAC of this run of
// Semper, a random word Semper makes at each start and names when it refuses.
// So when Semper stops and another program takes its port, what an open page
// says there is worth nothing to the next Semper. Nor can that program speak
// for Semper: Semper proves the key back on each answer, and the page takes
// nothing else for an answer. After one that failed, it asks who is there
// before it sends anything more.
//
// An image, a download and a file in a new tab cannot carry a header. Their
// address carries a pass instead, made the same way: it opens files only,
// with the cookie, until Semper restarts.
import { useSyncExternalStore } from "react";

/** Written at each sign-in, for the other tabs to hear (internal/api/signin.js). It is worth nothing. */
export const SIGNED_IN = "semper.signedIn";

const SESSION_PATH = "/session";
const RUN_HEADER = "Semper-Run";
const PROOF_HEADER = "Semper-Proof";
const ANSWER_HEADER = "Semper-Answer";

/** The page is signed in, is not, or nothing answers. */
export type Standing = "in" | "out" | "down";

/** What the key proves for one run of Semper: the page's word, its pass for files, and Semper's answer. */
export async function makeProof(key: CryptoKey, run: string, what: "proof" | "files" | "answer" = "proof"): Promise<string> {
  const mac = await crypto.subtle.sign("HMAC", key, new TextEncoder().encode(`semper ${what} v1\n${run}`));
  return btoa(String.fromCharCode(...new Uint8Array(mac)))
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replace(/=+$/, "");
}

// ---------- files' addresses ----------

let pass = "";
const listeners = new Set<() => void>();

function setPass(next: string): void {
  if (next === pass) return;
  pass = next;
  for (const l of [...listeners]) l();
}

export function filePass(): string {
  return pass;
}

/** For tests: as a page that has not proved anything yet. */
export function clearFilePass(): void {
  setPass("");
}

/** The pass, for a component that shows a file: a restart of Semper changes it. */
export function useFilePass(): string {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
    filePass,
    filePass,
  );
}

/** A file's address at Semper, with the pass once there is one. */
export function withPass(path: string): string {
  if (!pass) return path;
  return `${path}${path.includes("?") ? "&" : "?"}pass=${pass}`;
}

// ---------- calls ----------

/** The key as the sign-in page left it, with a name of its own: each read gives a new object for the same key. */
export interface PageKey {
  id: string;
  key: CryptoKey;
}

function done<T>(r: IDBRequest<T>): Promise<T> {
  return new Promise((ok, no) => {
    r.onsuccess = () => ok(r.result);
    r.onerror = () => no(r.error);
  });
}

/** This browser's key, from where internal/api/signin.js puts it. One that a page could read out is not Semper's. */
export async function readPageKey(): Promise<PageKey | undefined> {
  try {
    const opens = indexedDB.open("semper");
    opens.onupgradeneeded = () => void opens.result.createObjectStore("keys");
    const db = await done(opens);
    try {
      const held = (await done(db.transaction("keys").objectStore("keys").get("page"))) as Partial<PageKey> | undefined;
      return held?.id && held.key instanceof CryptoKey && !held.key.extractable ? { id: held.id, key: held.key } : undefined;
    } finally {
      db.close();
    }
  } catch {
    return undefined; // nothing there, or storage is not allowed here
  }
}

interface Held {
  id: string;
  run: string;
  proof: string;
  answer: string;
}

export interface PageSession {
  /** Learns the run of Semper and says whether this page is signed in. Before the app draws. */
  open(): Promise<Standing>;
  /** fetch for the calls to Semper, each with the proof. */
  fetch: typeof fetch;
}

export function pageSession({ fetch: send }: { fetch: typeof fetch }): PageSession {
  let held: Held | undefined;
  /** Semper itself answered the last call. */
  let sure = false;

  const prove = async ({ id, key }: PageKey, run: string) => {
    if (held?.id === id && held.run === run) return;
    const [proof, files, answer] = await Promise.all([makeProof(key, run), makeProof(key, run, "files"), makeProof(key, run, "answer")]);
    held = { id, run, proof, answer };
    setPass(files);
  };

  const signed = (init: RequestInit | undefined): RequestInit | undefined => {
    if (!held) return init;
    const headers = new Headers(init?.headers);
    headers.set(PROOF_HEADER, held.proof);
    return { ...init, headers };
  };

  /** One call, made again when Semper has a new run. A 401 means signed out; any other answer is Semper's own. */
  const attempt: typeof fetch = async (input, init) => {
    let used = held;
    try {
      let res = await send(input, signed(init));
      if (res.status === 401) {
        const run = res.headers.get(RUN_HEADER);
        const key = run ? await readPageKey() : undefined; // another tab may have signed in since
        // Refused with the right run and the key this browser has: signed out.
        if (!run || !key || (used?.id === key.id && used.run === run)) {
          sure = false;
          return res;
        }
        await prove(key, run);
        used = held;
        res = await send(input, signed(init));
        if (res.status === 401) {
          sure = false;
          return res;
        }
      }
      if (!used || res.headers.get(ANSWER_HEADER) !== used.answer) throw new TypeError("Semper does not answer. Another program has its port.");
      sure = true;
      return res;
    } catch (e) {
      // A call the page itself gave up says nothing about Semper.
      if (!init?.signal?.aborted) sure = false;
      throw e;
    }
  };

  // While Semper answers, a call goes out at once, with no wait before it: a
  // page that goes away sends what waits (lib/leaving.ts), and nothing it
  // waits for comes back.
  const call: typeof fetch = async (input, init) => {
    if (!sure) {
      const who = await attempt(SESSION_PATH, { cache: "no-store", signal: init?.signal });
      if (who.status === 401) return who;
    }
    return attempt(input, init);
  };

  return {
    fetch: call,
    async open() {
      if (!(await readPageKey())) return "out";
      try {
        const res = await attempt(SESSION_PATH, { cache: "no-store" });
        return res.status === 401 ? "out" : "in";
      } catch {
        return "down";
      }
    },
  };
}
