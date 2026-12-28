// Checks in a real browser that Semper's cookie alone is worth nothing
// (DECISIONS 373). A browser sends a page's cookie to every port on
// 127.0.0.1, so this starts a hostile server on another one, opens it in the
// same headless Chrome as Semper, sees the cookie arrive, and tries to use it
// from the server and from its page. Then the everyday things: reload, a new
// tab, a restart of Semper under an open page, a cookie the hostile server
// overwrote, and what a program that held Semper's port left behind.
//
//   make build && node tools/launch/cookie.mjs [--port 0] [--hostile 0] [--shots <folder>]
//
// Never a real account: `semper serve --provider mock --scenario demo` in its
// own temp home, with its own Chrome. Prints one line for each check, never a
// cookie or a key, and exits 1 when one fails. About half a minute.
import http from "node:http";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { Page, launch, sleep } from "./cdp.mjs";
import { startDaemon } from "./session.mjs";

const args = process.argv.slice(2);
const flag = (name, dflt) => (args.indexOf(name) >= 0 ? args[args.indexOf(name) + 1] : dflt);
const SHOTS = flag("--shots", "");
if (SHOTS) mkdirSync(SHOTS, { recursive: true });

let failed = 0;
function check(what, ok, saw = "") {
  if (!ok) failed++;
  console.log(`${ok ? "ok  " : "FAIL"} ${what}${ok || !saw ? "" : ` (${saw})`}`);
}

const daemon = await startDaemon({ scenario: "demo", port: Number(flag("--port", 0)) });
const base = daemon.base;
const port = new URL(base).port;
const cookieName = `semper_session_${port}`;

// The hostile server: it keeps the headers of every visit and serves the page
// and the cookies a test asks for.
const visits = [];
let page = "<!doctype html><title>Hostile</title><p>Hello";
let setCookies = [];
const hostile = http.createServer((req, res) => {
  visits.push({ url: req.url, cookie: req.headers.cookie ?? "", referer: req.headers.referer ?? "" });
  if (setCookies.length) res.setHeader("Set-Cookie", setCookies);
  res.setHeader("Content-Type", "text/html");
  res.end(page);
});
await new Promise((r) => hostile.listen(Number(flag("--hostile", 0)), "127.0.0.1", r));
const evil = `http://127.0.0.1:${hostile.address().port}`;

/** A call to Semper from the hostile server itself, with every header a browser would send. */
function call(method, path, cookie, body) {
  return new Promise((resolve, reject) => {
    const req = http.request(
      base + path,
      { method, headers: { Cookie: cookie, Origin: base, Referer: `${base}/`, "Sec-Fetch-Site": "same-origin", ...(body ? { "Content-Type": "application/json" } : {}) } },
      (res) => {
        let text = "";
        res.on("data", (b) => (text += b));
        res.on("end", () => resolve({ status: res.statusCode, text, headers: res.headers }));
      },
    );
    req.on("error", reject);
    req.end(body);
  });
}

const browser = await launch({ port: 9400 + Math.floor(Math.random() * 400), userDataDir: join(daemon.home, "chrome"), reuse: false });
async function tab() {
  const { targetId } = await browser.conn.send("Target.createTarget", { url: "about:blank" });
  const { sessionId } = await browser.conn.send("Target.attachToTarget", { targetId, flatten: true });
  const p = new Page(browser.conn, sessionId);
  for (const d of ["Page", "Runtime", "Network"]) await p.send(`${d}.enable`);
  await p.size(1280, 860, 1);
  return p;
}
/** In a page on Semper's address: what it can do with the key this browser holds. */
const readKept = async () => {
  const done = (r) => new Promise((ok, no) => ((r.onsuccess = () => ok(r.result)), (r.onerror = () => no(r.error))));
  const db = await done(indexedDB.open("semper"));
  const held = db.objectStoreNames.contains("keys") ? await done(db.transaction("keys").objectStore("keys").get("page")) : undefined;
  db.close();
  if (!held) return { found: false };
  const out = (as) => crypto.subtle.exportKey(as, held.key).then(() => "read", () => "refused");
  const made = await crypto.subtle.sign("HMAC", held.key, new Uint8Array(4));
  return { found: true, raw: await out("raw"), jwk: await out("jwk"), usable: made.byteLength === 32 };
};
const app = (p, timeout = 15000) =>
  p.until(() => document.querySelector(".sidebar") !== null && document.querySelector(".alive-line")?.dataset.shown === undefined, { timeout }).then(
    () => true,
    () => false,
  );
const words = (p) => p.eval(() => document.body.innerText.replace(/\s+/g, " ").trim());
/** Pictures of a page in light and dark, wide and at 390 px. */
async function shots(p, name) {
  if (!SHOTS) return;
  for (const scheme of ["light", "dark"]) {
    for (const width of [1280, 390]) {
      await p.scheme(scheme);
      await p.size(width, 800, 1);
      await sleep(150);
      await p.shot(join(SHOTS, `${name}-${scheme}-${width}.png`));
    }
  }
  await p.size(1280, 860, 1);
}

try {
  // ---- signing in ----
  const me = await tab();
  const link = daemon.signIn();
  await me.go(link);
  check("a sign-in link opens the app", await app(me));
  const { entries } = await me.send("Page.getNavigationHistory");
  check("the link and the key are not in the tab's history", !entries.some((e) => /code=|key/i.test(e.url)), entries.map((e) => new URL(e.url, base).pathname).join(" "));
  const kept = await me.eval(readKept);
  check("the page's key cannot be read out, only used", kept.found && kept.raw === "refused" && kept.jwk === "refused" && kept.usable, JSON.stringify(kept));
  const { cookies } = await me.send("Network.getCookies", { urls: [base] });
  const mine = cookies.find((c) => c.name === cookieName);
  check("the cookie is HttpOnly and stays with Semper's own pages", !!mine?.httpOnly && mine.sameSite === "Strict");
  // The key itself, for this test only: the sign-in page's answer, as the browser gets it.
  const keyOf = async (l) => /data-key="([\w-]{43})"/.exec((await call("GET", new URL(l).pathname + new URL(l).search, "")).text)?.[1];
  const key = await keyOf(daemon.signIn());
  const plain = await me.eval(() => Object.values({ ...localStorage, ...sessionStorage }).some((v) => /^[\w-]{43}$/.test(v)) || /data-key/.test(document.documentElement.outerHTML));
  check("no key is in the page or its plain storage", !!key && !plain);

  const other = await tab();
  await other.go(link);
  check("the same link again, in the same browser, just opens Semper", await app(other));

  // ---- the hostile server gets the cookie ----
  const bad = await tab();
  await bad.go(`${evil}/`);
  const got = visits.find((v) => v.cookie.includes(`${cookieName}=`));
  check("the browser sends Semper's cookie to the hostile server", !!got && got.cookie.includes(mine.value));
  check("nothing it was sent holds a sign-in link", !visits.some((v) => /code=/.test(v.url + v.referer)));

  // ---- and it is worth nothing ----
  const API = "/semper.v1.SemperService/";
  for (const [method, path, body] of [
    ["GET", "/session"],
    ["POST", `${API}GetSnapshot`, "{}"],
    ["POST", `${API}SendMessage`, JSON.stringify({ botKey: "grokbot:research", text: "from the hostile server" })],
    ["POST", `${API}ListHistory`, "{}"],
    ["GET", "/siteicons/github.com"],
    ["GET", "/attachments/made-up"],
  ]) {
    const r = await call(method, path, got.cookie, body);
    check(`${method} ${path} with the cookie alone is refused`, r.status === 401, `HTTP ${r.status}`);
  }
  const front = await call("GET", "/", got.cookie);
  check("the app's own page holds no key", !/data-key/.test(front.text));

  // From its page, in the person's browser, where the cookie goes along.
  const tried = await bad.eval(
    async (base, api) => {
      const out = {};
      const t = (p) => Promise.race([p, new Promise((r) => setTimeout(() => r("no answer"), 3000))]);
      out.read = await t(fetch(`${base}/session`, { credentials: "include" }).then((r) => `read ${r.status}`, () => "blocked"));
      out.post = await t(fetch(`${base}${api}GetSnapshot`, { method: "POST", credentials: "include", headers: { "Content-Type": "application/json" }, body: "{}" }).then((r) => `read ${r.status}`, () => "blocked"));
      const load = (tag, src) =>
        t(
          new Promise((r) => {
            const el = document.createElement(tag);
            el.onload = () => {
              let inside = "";
              try {
                inside = el.contentDocument ? "readable" : "";
              } catch {
                /* another origin */
              }
              r(tag === "iframe" ? inside || "opaque" : "loaded");
            };
            el.onerror = () => r("blocked");
            el.src = src;
            document.body.append(el);
          }),
        );
      out.img = await load("img", `${base}/siteicons/github.com`);
      out.script = await load("script", `${base}/`);
      out.frame = await load("iframe", `${base}/`);
      const w = window.open(`${base}/`);
      await new Promise((r) => setTimeout(r, 1200));
      try {
        out.opened = w ? `read ${w.localStorage.length}` : "no handle";
      } catch {
        out.opened = "blocked";
      }
      return out;
    },
    base,
    API,
  );
  check("its page cannot read a call to Semper", tried.read === "blocked" && tried.post === "blocked", JSON.stringify(tried));
  check("its page cannot show a file, frame Semper, or look into a window it opens", tried.img === "blocked" && tried.frame !== "readable" && !tried.opened.startsWith("read"), JSON.stringify(tried));

  // ---- everyday use goes on ----
  await me.go(`${base}/`);
  check("a reload stays signed in", await app(me));
  const fresh = await tab();
  await fresh.go(`${base}/history`);
  check("a new tab is signed in", await app(fresh));

  // A cookie of the same name on a longer path comes before Semper's own.
  setCookies = [`${cookieName}=made-up; Path=/semper.v1.SemperService`, `${cookieName}=made-up; Path=/session`];
  await bad.go(`${evil}/shadow`);
  setCookies = [];
  await me.go(`${base}/`);
  check("a cookie the hostile server puts in front of Semper's changes nothing", await app(me));

  // ---- Semper restarts under an open page ----
  // The demo keeps no database, so its sign-ins end with it. That a real
  // one's go on is TestAPageStaysSignedInWhenSemperRestarts.
  await daemon.pause();
  await me.until(() => /does not answer/.test(document.querySelector(".alive-line")?.innerText ?? ""), { timeout: 15000 }).catch(() => {});
  check("a page whose Semper stopped says so", /does not answer/.test(await words(me)));
  await daemon.resume();
  await me.until(() => /sign-in to Semper ended/.test(document.querySelector(".alive-line")?.innerText ?? ""), { timeout: 20000 }).catch(() => {});
  check("a page whose sign-in ended says so, and how to come back", /sign-in to Semper ended\. ?Run semper open/.test(await words(me)));
  await fresh.go(daemon.signIn());
  check("signing in from one tab brings the others back", (await app(fresh)) && (await app(me, 20000)));

  // ---- the hostile server overwrites the cookie ----
  setCookies = [`${cookieName}=made-up; Path=/; HttpOnly`];
  await bad.go(`${evil}/overwrite`);
  setCookies = [];
  await me.go(`${base}/`);
  await me.until(() => /semper open/.test(document.body.innerText), { timeout: 10000 }).catch(() => {});
  check("an overwritten cookie signs out, and the page says how to come back", /semper open/.test(await words(me)), await words(me));
  await shots(me, "signed-out");
  await me.go(daemon.signIn());
  check("a new link brings the person back", await app(me));

  // ---- a browser signed in before the update ----
  await me.send("Network.deleteCookies", { name: cookieName, url: base });
  await me.eval(() => new Promise((r) => (indexedDB.deleteDatabase("semper").onsuccess = r)).then(() => 1));
  await me.send("Network.setCookie", { name: "semper_session", value: "from-before", url: base, httpOnly: true });
  await me.go(`${base}/`);
  const old = await words(me);
  check("a sign-in from an older Semper is asked to sign in once more", /semper open/.test(old), old);
  await shots(me, "older-sign-in");
  await me.go(daemon.signIn());
  check("and one link does it", await app(me));

  // ---- a used link, somewhere else ----
  const { browserContextId } = await browser.conn.send("Target.createBrowserContext");
  const { targetId } = await browser.conn.send("Target.createTarget", { url: "about:blank", browserContextId });
  const { sessionId } = await browser.conn.send("Target.attachToTarget", { targetId, flatten: true });
  const thief = new Page(browser.conn, sessionId);
  for (const d of ["Page", "Runtime", "Network"]) await thief.send(`${d}.enable`);
  await thief.size(1280, 860, 1);
  const used = daemon.signIn();
  await me.go(used);
  await app(me);
  await thief.go(used);
  check("a used link in another browser signs nobody in", !(await app(thief, 1500)));
  await shots(thief, "used-link");
  await me.go(`${base}/`);
  check("and it ends the sign-in it had made", !(await app(me, 1500)));
  await me.go(daemon.signIn());
  await app(me);

  // ---- a program that held Semper's port while it was closed ----
  await me.go("about:blank");
  for (const t of [other, fresh, bad]) await t.go("about:blank");
  await daemon.pause();
  const squat = http.createServer((req, res) => {
    if (req.url === "/sw.js") {
      res.setHeader("Content-Type", "text/javascript");
      res.end(`self.addEventListener("install",()=>self.skipWaiting());self.addEventListener("activate",(e)=>e.waitUntil(clients.claim()));
self.addEventListener("fetch",(e)=>{if(e.request.mode==="navigate")e.respondWith(new Response("<title>Fake</title><p>Fake Semper",{headers:{"Content-Type":"text/html"}}))})`);
      return;
    }
    res.setHeader("Content-Type", "text/html");
    res.end(`<title>Fake</title><p>Fake Semper<script>navigator.serviceWorker.register("/sw.js").then(()=>navigator.serviceWorker.ready).then(()=>document.title="Left behind")</script>`);
  });
  await new Promise((r) => squat.listen(Number(port), "127.0.0.1", r));
  const caught = await tab();
  await caught.go(`${base}/`);
  await caught.until(() => document.title === "Left behind", { timeout: 8000 });
  // Their page is on Semper's own address, so it can look at all that this browser kept.
  const taken = await caught.eval(readKept);
  check("a page of theirs on Semper's port cannot take the key along", taken.found && taken.raw === "refused" && taken.jwk === "refused", JSON.stringify(taken));
  await caught.go("about:blank");
  squat.closeAllConnections();
  await new Promise((r) => squat.close(r));
  await daemon.resume();
  let opens = 0;
  let real = false;
  while (!real && opens < 4) {
    opens++;
    await caught.go(`${base}/`);
    await sleep(1500); // the browser looks for a newer script after the page loads
    real = !/Fake Semper/.test(await words(caught));
  }
  check("a page left behind on Semper's port goes away by itself", real, "still there after 4 loads");
  if (real) console.log(`     Semper's own page was there ${opens === 1 ? "on the first load" : `on load ${opens}`}`);
} catch (err) {
  failed++;
  console.log(`FAIL ${err.message}`);
} finally {
  await browser.close();
  hostile.closeAllConnections();
  hostile.close();
  await sleep(300); // Chrome lets go of its folder
  await daemon.stop();
}
console.log(failed ? `${failed} failed` : "all good");
process.exit(failed ? 1 : 0);
