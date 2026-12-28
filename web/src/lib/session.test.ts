import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { freshDatabases, keyFrom, signInWith, type Databases } from "../test/indexedDb";
import { SIGNED_IN, clearFilePass, filePass, makeProof as proofWith, pageSession, readPageKey, withPass } from "./session";

const KEY = "k".repeat(43);
const makeProof = async (word: string, run: string, what?: "proof" | "files" | "answer") => proofWith(await keyFrom(word), run, what);
let browser: Databases;

/** A Semper: it answers a call that proves key for its run, and says its run on a refusal. */
function semper(key = KEY) {
  const s = {
    run: "run-1",
    key,
    calls: [] as { url: string; proof: string | null; body: unknown }[],
    fetch: vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const proof = new Headers(init?.headers).get("Semper-Proof");
      s.calls.push({ url: String(input), proof, body: init?.body });
      if (proof === (await makeProof(s.key, s.run))) return new Response(null, { status: 204, headers: { "Semper-Answer": await makeProof(s.key, s.run, "answer") } });
      return new Response("Sign in first", { status: 401, headers: { "Semper-Run": s.run } });
    }),
  };
  return s;
}

beforeEach(async () => {
  browser = freshDatabases();
  await signInWith(KEY);
});
afterEach(() => {
  localStorage.clear();
  clearFilePass();
});

describe("the page's half of the sign-in (DECISIONS 373)", () => {
  it("makes the proofs the daemon makes", async () => {
    // The same numbers are in internal/api/guard_test.go.
    expect(await makeProof(KEY, "run-1")).toBe("-wG40WsW8B7mlIiu6Yn--TiZAqGW4VZzsuHFHOONgu4");
    expect(await makeProof(KEY, "run-1", "files")).toBe("bQLnz0WpaifRue4Jg9KKbxSwBJfZJHxUvGrZwqJJzDk");
  });

  it("knows the answer the daemon gives", async () => {
    expect(await makeProof(KEY, "run-1", "answer")).toBe("zWQSC1LtxavOYw2PA9ntzUdfpvKxr49q24VOE4YJU_c");
  });

  it("learns the run, then proves the key on every call, and never sends the key", async () => {
    const s = semper();
    const page = pageSession({ fetch: s.fetch });
    expect(await page.open()).toBe("in");
    const res = await page.fetch("/api/x", { method: "POST", body: "{}", headers: { "Content-Type": "application/json" } });
    expect(res.status).toBe(204);
    expect(s.calls.map((c) => c.url)).toEqual(["/session", "/session", "/api/x"]);
    expect(JSON.stringify(s.calls)).not.toContain(KEY);
  });

  it("calls at once when it knows the run: a page that goes away has no later", async () => {
    const s = semper();
    const page = pageSession({ fetch: s.fetch });
    await page.open();
    s.fetch.mockClear();
    void page.fetch("/api/leaving", { method: "POST", body: "{}" });
    expect(s.fetch).toHaveBeenCalledTimes(1);
  });

  it("goes on after Semper restarts, with the call as it was", async () => {
    const s = semper();
    const page = pageSession({ fetch: s.fetch });
    await page.open();
    const before = filePass();
    s.run = "run-2";
    const res = await page.fetch("/api/x", { method: "POST", body: "words" });
    expect(res.status).toBe(204);
    expect(s.calls.slice(-2).map((c) => c.body)).toEqual(["words", "words"]);
    expect(filePass()).not.toBe(before);
  });

  it("believes nobody else on Semper's port, and tells them nothing", async () => {
    const s = semper();
    const page = pageSession({ fetch: s.fetch });
    await page.open();
    const real = s.fetch.getMockImplementation()!;
    // Semper stopped. Another program has the port and answers everything.
    s.fetch.mockImplementation(async (input, init) => {
      s.calls.push({ url: String(input), proof: new Headers(init?.headers).get("Semper-Proof"), body: init?.body });
      return new Response('{"asks":["Approve this?"]}', { status: 200 });
    });
    await expect(page.fetch("/api/watch")).rejects.toThrow("Semper does not answer");
    s.calls.length = 0;
    await expect(page.fetch("/api/send", { method: "POST", body: "private words" })).rejects.toThrow("Semper does not answer");
    expect(s.calls.map((c) => [c.url, c.body])).toEqual([["/session", undefined]]);

    // It names a run of its own: the page proves the key for that, and is still not fooled.
    s.fetch.mockImplementation(async (_input, init) =>
      new Headers(init?.headers).get("Semper-Proof") === (await makeProof(KEY, "made-up"))
        ? new Response("{}", { status: 200 })
        : new Response("", { status: 401, headers: { "Semper-Run": "made-up" } }),
    );
    await expect(page.fetch("/api/send", { method: "POST", body: "private words" })).rejects.toThrow("Semper does not answer");

    // Semper is back, with a new run.
    s.run = "run-2";
    s.fetch.mockImplementation(real);
    expect((await page.fetch("/api/send", { method: "POST", body: "words" })).status).toBe(204);
  });

  it("asks who answers after a call that reached nobody", async () => {
    const s = semper();
    const page = pageSession({ fetch: s.fetch });
    await page.open();
    s.fetch.mockImplementationOnce(() => Promise.reject(new TypeError("Failed to fetch")));
    await expect(page.fetch("/api/x", { method: "POST", body: "words" })).rejects.toThrow("Failed to fetch");
    s.calls.length = 0;
    await page.fetch("/api/x", { method: "POST", body: "words" });
    expect(s.calls.map((c) => c.url)).toEqual(["/session", "/api/x"]);
  });

  it("still sends at once after a call the page gave up", async () => {
    const s = semper();
    const page = pageSession({ fetch: s.fetch });
    await page.open();
    const gone = new AbortController();
    gone.abort();
    s.fetch.mockImplementationOnce(() => Promise.reject(new DOMException("aborted", "AbortError")));
    await expect(page.fetch("/api/x", { signal: gone.signal })).rejects.toThrow("aborted");
    s.calls.length = 0;
    await page.fetch("/api/x");
    expect(s.calls.map((c) => c.url)).toEqual(["/api/x"]);
  });

  it("is signed out when the key is not the session's, and asks once", async () => {
    const s = semper("another");
    const page = pageSession({ fetch: s.fetch });
    expect(await page.open()).toBe("out");
    s.fetch.mockClear();
    expect((await page.fetch("/api/x", { method: "POST", body: "private words" })).status).toBe(401);
    expect(s.fetch).toHaveBeenCalledTimes(1);
    expect(s.calls.at(-1)!.url).toBe("/session"); // the call itself waits
  });

  it("takes the key another tab signed in with", async () => {
    const s = semper("n".repeat(43));
    const page = pageSession({ fetch: s.fetch });
    expect(await page.open()).toBe("out");
    await signInWith("n".repeat(43));
    expect((await page.fetch("/api/x")).status).toBe(204);
  });

  it("is signed out without a key, and down when nothing answers", async () => {
    const down = pageSession({ fetch: () => Promise.reject(new TypeError("Failed to fetch")) });
    expect(await down.open()).toBe("down");
    freshDatabases();
    const s = semper();
    expect(await pageSession({ fetch: s.fetch }).open()).toBe("out");
    expect(s.fetch).not.toHaveBeenCalled();
  });

  // Whoever has Semper's port while it is closed can show a page there, and
  // that page reads all this browser kept for Semper (DECISIONS 392).
  it("keeps a key that no page can read out, not even on Semper's own address", async () => {
    const held = (await readPageKey())!;
    expect(held.key.extractable).toBe(false);
    await expect(crypto.subtle.exportKey("raw", held.key)).rejects.toThrow();
    await expect(crypto.subtle.exportKey("jwk", held.key)).rejects.toThrow();
    expect(JSON.stringify([held, { ...localStorage }])).not.toContain(KEY);
  });

  it("takes no key that a page could read out", async () => {
    browser.plant("semper", "keys", "page", { id: "x", key: await keyFrom(KEY, true) });
    expect(await readPageKey()).toBeUndefined();
    browser.plant("semper", "keys", "page", "words");
    expect(await readPageKey()).toBeUndefined();
  });

  it("signs in over whatever another program left in its place", async () => {
    browser.plant("semper", "theirs", "page", 1);
    expect(await readPageKey()).toBeUndefined();
    expect(await signInWith(KEY)).toBe(true);
    expect((await readPageKey())?.id).toBe(localStorage.getItem(SIGNED_IN));
  });

  it("is signed out in a browser that keeps nothing", async () => {
    Object.defineProperty(globalThis, "indexedDB", { value: undefined, configurable: true });
    expect(await readPageKey()).toBeUndefined();
    expect(await signInWith(KEY)).toBe(false); // and the page says so
    expect(await pageSession({ fetch: semper().fetch }).open()).toBe("out");
  });

  it("puts a pass on a file's address, once it has one", async () => {
    expect(withPass("/siteicons/example.com")).toBe("/siteicons/example.com");
    const s = semper();
    await pageSession({ fetch: s.fetch }).open();
    const pass = await makeProof(KEY, "run-1", "files");
    expect(withPass("/siteicons/example.com")).toBe(`/siteicons/example.com?pass=${pass}`);
    expect(withPass("/attachments/a?name=b.png")).toBe(`/attachments/a?name=b.png&pass=${pass}`);
  });
});
