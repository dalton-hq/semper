// Checks the app in many tabs of one browser (DECISIONS 165): Chrome allows 6
// connections to a host over plain http, and each full load of the app used to
// keep its own event stream open, so the 7th tab hung. This opens --tabs tabs
// of the demo, then makes --loads full loads in one tab with the back/forward
// cache on, and says which loaded, how many event streams are open, and
// whether a change reaches every tab.
//
//   make build && node tools/launch/tabs.mjs [--tabs 8] [--loads 8] [--wait 8000]
//
// Never a real account: `semper serve --provider mock --scenario demo` in its
// own temp home, on a free port, with its own headless Chrome. Exits 1 when a
// tab did not load or a change did not reach it.
import { join } from "node:path";
import { Page, launch, sleep } from "./cdp.mjs";
import { startDaemon } from "./session.mjs";

const args = process.argv.slice(2);
const flag = (name, dflt) => {
  const i = args.indexOf(name);
  return i >= 0 ? Number(args[i + 1]) : dflt;
};
const TABS = flag("--tabs", 8);
const LOADS = flag("--loads", 8);
const WAIT = flag("--wait", 8000);
// The streams a page keeps open as long as it lives. One tab holds each for all.
const WATCH = ["/semper.v1.SemperService/WatchEvents", "/semper.v1.SemperService/WatchConnectionRequests"];

const daemon = await startDaemon({ scenario: "demo" });
const port = 9400 + Math.floor(Math.random() * 400);
const browser = await launch({ port, userDataDir: join(daemon.home, "chrome"), reuse: false, bfcache: true });
const { conn } = browser;
console.log(`demo at ${daemon.base}, home ${daemon.home}`);

// Every such stream in the browser, open until it finishes or fails.
const open = new Map();
// What the page proves its key with, from its own calls: the cookie alone
// opens nothing (DECISIONS 373). One for each run of Semper.
let proof = "";
conn.on((msg) => {
  if (msg.method === "Network.requestWillBeSent") proof = Object.entries(msg.params.request.headers).find(([k]) => k.toLowerCase() === "semper-proof")?.[1] ?? proof;
  if (msg.method === "Network.requestWillBeSent" && WATCH.some((w) => msg.params.request.url.endsWith(w))) open.set(`${msg.sessionId}/${msg.params.requestId}`, msg.sessionId);
  if (msg.method === "Network.loadingFinished" || msg.method === "Network.loadingFailed") open.delete(`${msg.sessionId}/${msg.params.requestId}`);
  // A closed tab's streams close with it.
  if (msg.method === "Target.detachedFromTarget") for (const [k, s] of open) if (s === msg.params.sessionId) open.delete(k);
});
const streams = () => open.size;

async function newTab() {
  const { targetId } = await conn.send("Target.createTarget", { url: "about:blank" });
  const { sessionId } = await conn.send("Target.attachToTarget", { targetId, flatten: true });
  const page = new Page(conn, sessionId);
  page.targetId = targetId;
  await page.send("Page.enable");
  await page.send("Runtime.enable");
  await page.send("Network.enable");
  return page;
}

/**
 * Navigates and waits for the app's sidebar. False when it did not show in
 * time: a page whose requests wait for a connection never even commits, so
 * Page.navigate itself does not answer.
 */
async function load(page, url) {
  const end = Date.now() + WAIT;
  const navigated = await Promise.race([page.send("Page.navigate", { url }).then(() => true), sleep(WAIT).then(() => false)]);
  if (!navigated) return false;
  return page
    .until(() => document.querySelector(".sidebar") !== null, { timeout: Math.max(0, end - Date.now()) })
    .then(() => true)
    .catch(() => false);
}

/** Waits until the sidebar in each page shows Favorites. True for each that did. */
const showsFavorites = (pages) =>
  Promise.all(
    pages.map((p) =>
      p
        .until(() => [...document.querySelectorAll(".sidebar *")].some((el) => el.textContent?.trim() === "Favorites"), { timeout: WAIT })
        .then(() => true)
        .catch(() => false),
    ),
  );

/** Calls the API from a page, as the app's client does (Connect, JSON). Undefined when no answer came in time. */
const call = (page, method, body) =>
  Promise.race([
    page
      .eval(
        async (method, body, proof) => {
          const r = await fetch(`/semper.v1.SemperService/${method}`, { method: "POST", headers: { "content-type": "application/json", "semper-proof": proof }, body });
          return r.json();
        },
        method,
        JSON.stringify(body),
        proof,
      )
      .catch(() => undefined),
    sleep(WAIT).then(() => undefined),
  ]);

/** Stars an agent from a page and checks the star shows in every page. Unstars it after. */
async function starReaches(from, pages) {
  const snap = await call(from, "GetSnapshot", {});
  const botKey = snap?.bots?.find((b) => !b.isGroup)?.botKey;
  if (!botKey || !(await call(from, "SetFavorite", { botKey, starred: true }))) return pages.map(() => false);
  const live = await showsFavorites(pages);
  await call(from, "SetFavorite", { botKey, starred: false });
  await Promise.all(pages.map((p) => p.until(() => ![...document.querySelectorAll(".sidebar *")].some((el) => el.textContent?.trim() === "Favorites"), { timeout: WAIT }).catch(() => {})));
  return live;
}

let failed = false;
const say = (ok, line) => {
  if (!ok) failed = true;
  console.log(`${ok ? "ok  " : "FAIL"} ${line}`);
};

try {
  // 1. Many tabs, each a full load of the app.
  const tabs = [];
  for (let i = 1; i <= TABS; i++) {
    const page = await newTab();
    const ok = await load(page, i === 1 ? daemon.signIn() : `${daemon.base}/`);
    await sleep(300);
    tabs.push({ page, ok });
    say(ok && streams() <= WATCH.length, `tab ${i} ${ok ? "loaded" : `did not load in ${WAIT} ms`}, event streams open: ${streams()}`);
  }

  // A change made in the first tab shows in every tab that loaded.
  const loaded = tabs.filter((t) => t.ok).map((t) => t.page);
  if (loaded.length > 0) {
    const live = await starReaches(loaded[0], loaded);
    say(live.every(Boolean), `a star made in tab 1 showed in ${live.filter(Boolean).length} of ${loaded.length} loaded tabs`);
  }

  // The first tab closes: another takes over the stream, and changes still reach the rest.
  if (loaded.length > 2) {
    await conn.send("Target.closeTarget", { targetId: loaded[0].targetId });
    await sleep(1000);
    const rest = loaded.slice(1);
    const live = await starReaches(rest[0], rest);
    say(live.every(Boolean), `after tab 1 closed, a star showed in ${live.filter(Boolean).length} of ${rest.length} tabs, event streams open: ${streams()}`);
  }
  for (const t of tabs) await conn.send("Target.closeTarget", { targetId: t.page.targetId }).catch(() => {});
  await sleep(1000);

  // 2. Full loads in one tab, each kept for Back by the back/forward cache.
  const page = await newTab();
  for (let i = 1; i <= LOADS; i++) {
    const ok = await load(page, `${daemon.base}/?load=${i}`);
    // CDP does not say when a page it left lets go of a request, so no stream count here: a held one shows as a hang.
    say(ok, `full load ${i} in one tab ${ok ? "loaded" : `did not load in ${WAIT} ms`}`);
    if (!ok) break;
  }
  // Back shows the page before: from the back/forward cache when Chrome kept it. Either way it follows changes again.
  const { currentIndex, entries } = await page.send("Page.getNavigationHistory");
  if (currentIndex > 0) {
    const notCached = page.wait("Page.backForwardCacheNotUsed", WAIT).catch(() => null);
    const shown = page.wait("Page.frameNavigated", WAIT).catch(() => null);
    await page.send("Page.navigateToHistoryEntry", { entryId: entries[currentIndex - 1].id });
    const nav = await shown;
    const cached = nav?.type === "BackForwardCacheRestore";
    const why = cached ? null : await Promise.race([notCached, sleep(500).then(() => null)]);
    if (!cached) await page.until(() => document.querySelector(".sidebar") !== null, { timeout: WAIT }).catch(() => {});
    const restored = await page.eval(() => document.querySelector(".sidebar") !== null).catch(() => false);
    const live = restored && (await starReaches(page, [page]))[0];
    const from = cached ? "from the back/forward cache" : `loaded again${why ? ` (not cached: ${why.notRestoredExplanations.map((r) => r.reason).join(", ")})` : ""}`;
    say(live, `Back showed the page ${from}, and it ${live ? "follows" : "did not follow"} changes`);
  }
} finally {
  await browser.close();
  await daemon.stop();
}
console.log(failed ? "Some tabs hung or missed a change." : "Every tab loaded and followed changes.");
process.exit(failed ? 1 : 0);
