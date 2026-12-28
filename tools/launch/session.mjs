// Starts the made-up demo and a headless Chrome on it, signed in, in the Mac
// app's look. Never a real account: `semper serve --provider mock` with its
// own home in a temp folder, so nothing in ~/.semper is opened.
import { execFileSync, spawn } from "node:child_process";
import { existsSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { launch, sleep } from "./cdp.mjs";

export const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const BIN = join(ROOT, "bin", "semper");

// Zones to try, so the story's "morning" is morning on the screen: the one
// whose clock is nearest 08:45 now.
const ZONES = [
  "Pacific/Honolulu", "America/Anchorage", "America/Los_Angeles", "America/Denver", "America/Chicago", "America/New_York",
  "America/Halifax", "America/Sao_Paulo", "Atlantic/South_Georgia", "Atlantic/Azores", "Europe/London", "Europe/Berlin",
  "Europe/Athens", "Europe/Moscow", "Asia/Dubai", "Asia/Karachi", "Asia/Dhaka", "Asia/Bangkok", "Asia/Singapore",
  "Asia/Tokyo", "Australia/Brisbane", "Pacific/Noumea", "Pacific/Auckland", "Pacific/Tongatapu",
];

export function morningZone(now = new Date()) {
  if (process.env.LAUNCH_TZ) return process.env.LAUNCH_TZ;
  const minutes = (z) => {
    const [h, m] = new Intl.DateTimeFormat("en-GB", { timeZone: z, hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(now).split(":");
    return Number(h) * 60 + Number(m);
  };
  const want = 8 * 60 + 45;
  return ZONES.map((z) => ({ z, d: Math.abs(minutes(z) - want) })).sort((a, b) => a.d - b.d)[0].z;
}

// The window buttons of a Mac window (apps/desktop: hiddenInset, at x 16,
// y 14, 12 px each, 20 px apart), and the page marked as the Mac app, as the
// desktop app's preload marks it. With film, what a recording needs on top:
// a pointer moved by Page.move, a ring where it clicks, a caption, and the
// closing card, all in the app's own tokens.
/** The strip under the app in a film, in CSS px: the captions sit in it. */
export const STRIP = 64;

function macLook({ film }) {
  return `(() => {
    const mark = () => {
      document.documentElement.dataset.desktop = "mac";
      if (document.getElementById("__mac-lights")) return;
      const d = document.createElement("div");
      d.id = "__mac-lights";
      d.style.cssText = "position:fixed;left:16px;top:14px;display:flex;gap:8px;z-index:2147483646;pointer-events:none";
      for (const [bg, edge] of [["#ff5f57", "#e0443e"], ["#febc2e", "#dea123"], ["#28c840", "#1aab29"]]) {
        const c = document.createElement("span");
        c.style.cssText = "width:12px;height:12px;border-radius:50%;background:" + bg + ";box-shadow:inset 0 0 0 0.5px " + edge;
        d.appendChild(c);
      }
      document.body.appendChild(d);
      if (${film ? "true" : "false"}) film();
    };
    const film = () => {
      const top = "position:fixed;z-index:2147483647;pointer-events:none;";
      const p = document.createElement("div");
      p.style.cssText = top + "left:0;top:0;width:22px;height:22px;transform:translate(-100px,-100px)";
      p.innerHTML = '<svg width="22" height="22" viewBox="0 0 22 22"><path d="M5 2.5v15.2l3.9-3.7 2.6 6 2.6-1.1-2.6-5.9h5.4z" fill="#111" stroke="#fff" stroke-width="1.4" stroke-linejoin="round"/></svg>';
      document.body.appendChild(p);
      window.__cursor = (x, y) => {
        sessionStorage.setItem("__cursor", JSON.stringify([x, y]));
        p.style.transform = "translate(" + (x - 5) + "px," + (y - 2) + "px)";
      };
      try { const at = JSON.parse(sessionStorage.getItem("__cursor") || "null"); if (at) window.__cursor(...at); } catch {}
      window.__click = (x, y) => {
        const r = document.createElement("div");
        r.style.cssText = top + "left:" + (x - 18) + "px;top:" + (y - 18) + "px;width:36px;height:36px;border-radius:50%;border:2px solid var(--fg);opacity:.55;transition:transform .45s ease-out,opacity .45s ease-out;transform:scale(.4)";
        document.body.appendChild(r);
        requestAnimationFrame(() => { r.style.transform = "scale(1)"; r.style.opacity = "0"; });
        setTimeout(() => r.remove(), 600);
      };
      // A strip under the app holds the captions: they never cover it. A
      // sheet, not style attributes: the app's own rules set its height.
      const sheet = new CSSStyleSheet();
      sheet.replaceSync(".app{height:calc(100dvh - ${STRIP}px)!important}");
      document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet];
      const strip = document.createElement("div");
      strip.style.cssText = top + "left:0;right:0;bottom:0;height:${STRIP}px;background:var(--bg);border-top:1px solid var(--line-strong)";
      document.body.appendChild(strip);
      const cap = document.createElement("div");
      cap.style.cssText = top + "left:24px;right:230px;bottom:0;height:${STRIP}px;display:flex;align-items:center;" +
        "color:var(--fg);font:500 22px/1.3 var(--font-sans);letter-spacing:-0.01em;opacity:0;transition:opacity .25s ease";
      document.body.appendChild(cap);
      window.__caption = (text) => {
        sessionStorage.setItem("__caption", text || "");
        if (text) cap.textContent = text;
        cap.style.opacity = text ? "1" : "0";
      };
      // Said the whole time: nobody should take the demo's bots for real ones.
      const tag = document.createElement("div");
      tag.textContent = "Demo: these bots are made up";
      tag.style.cssText = top + "right:24px;bottom:0;height:${STRIP}px;display:flex;align-items:center;color:var(--fg-3);font:400 13px/1.3 var(--font-sans)";
      document.body.appendChild(tag);
      const kept = sessionStorage.getItem("__caption");
      if (kept) { cap.style.transition = "none"; window.__caption(kept); requestAnimationFrame(() => (cap.style.transition = "opacity .25s ease")); }
      // Built with the DOM and CSSOM: the app's content security policy drops
      // style attributes in parsed HTML.
      window.__endCard = (lines) => {
        const el = (tag, css, text) => {
          const e = document.createElement(tag);
          e.style.cssText = css;
          if (text) e.textContent = text;
          return e;
        };
        const c = el("div", top + "inset:0;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:18px;" +
          "background:var(--bg);color:var(--fg);font-family:var(--font-sans);opacity:0;transition:opacity .5s ease");
        const logo = document.querySelector(".sb-logo img");
        if (logo) {
          const img = el("img", "width:260px;height:auto;margin-bottom:10px");
          img.src = logo.currentSrc || logo.src;
          c.appendChild(img);
        }
        for (const line of lines.say) c.appendChild(el("div", "font-size:24px;line-height:1.35;color:var(--fg-2);letter-spacing:-0.01em", line));
        const row = el("div", "display:flex;align-items:center;gap:14px;margin-top:22px;font-size:20px");
        row.appendChild(el("span", "padding:11px 20px;border:1px solid var(--line-strong);border-radius:999px", lines.repo));
        row.appendChild(el("span", "padding:11px 20px;border-radius:999px;background:var(--fg);color:var(--bg);font-weight:600", "\u2605 Star"));
        c.appendChild(row);
        document.body.appendChild(c);
        requestAnimationFrame(() => (c.style.opacity = "1"));
      };
    };
    if (document.body) mark();
    else document.addEventListener("DOMContentLoaded", mark, { once: true });
  })();`;
}

/**
 * Starts `semper serve --provider mock` in a temp home, on a free port unless
 * one is given. Never the owner's Semper: its own home, so nothing in
 * ~/.semper is opened.
 */
export async function startDaemon({ scenario = "demo", tz = process.env.TZ, port = 0 } = {}) {
  if (!existsSync(BIN)) throw new Error("No bin/semper. Run make build first.");
  // A short home: the socket path must fit in 104 bytes on macOS.
  const home = mkdtempSync(join(existsSync("/tmp") ? "/tmp" : tmpdir(), "semper-launch-"));
  const env = { ...process.env, SEMPER_HOME: home, ...(tz ? { TZ: tz } : {}) };
  let daemon;
  const up = async (on) => {
    daemon = spawn(BIN, ["serve", "--provider", "mock", "--scenario", scenario, "--port", String(on)], { env, stdio: ["ignore", "pipe", "pipe"] });
    let out = "";
    daemon.stdout.on("data", (b) => (out += b));
    daemon.stderr.on("data", (b) => (out += b));
    let base = "";
    for (let i = 0; i < 200 && !base; i++) {
      base = out.match(/running at (http:\/\/127\.0\.0\.1:\d+)/)?.[1] ?? "";
      if (!base) await sleep(50);
    }
    if (!base) throw new Error(`semper serve did not start: ${out}`);
    if (!out.includes("Demo mode")) throw new Error(`not the demo: ${out}`);
    return base;
  };
  const down = async () => {
    daemon.kill("SIGTERM");
    await new Promise((r) => (daemon.exitCode !== null || daemon.signalCode !== null ? r() : daemon.once("exit", r)));
  };
  const base = await up(port);
  return {
    base,
    home,
    /** A one-time sign-in link, as `semper open` makes. */
    signIn: () => execFileSync(BIN, ["open", "--print"], { env }).toString().trim(),
    /** Quits Semper and keeps its home; resume starts it again on the same port. */
    pause: down,
    resume: () => up(new URL(base).port),
    async stop() {
      await down();
      rmSync(home, { recursive: true, force: true });
    },
  };
}

/**
 * Starts the demo and a page on it. scenario: "bots" (the launch story:
 * Grok Bot, Hermes and a bot made in Semper) or another of the mock's;
 * width and height in CSS px; scale is the pixel ratio.
 */
export async function startDemo({ scenario = "bots", width = 1600, height = 1000, scale = 2, film = false, log = console.log } = {}) {
  const tz = morningZone();
  const d = await startDaemon({ scenario, tz });
  const { base, home } = d;
  const started = Date.now();
  log(`demo (${scenario}) at ${base}, time zone ${tz}, home ${home}`);

  const port = 9400 + Math.floor(Math.random() * 400);
  const browser = await launch({ port, userDataDir: join(home, "chrome"), reuse: false });
  const page = await browser.page();
  await page.size(width, height, scale);
  await page.timezone(tz);
  await page.onNewDocument(macLook({ film }));
  await page.go(d.signIn());
  await page.until(() => document.querySelector(".sidebar") !== null, { timeout: 15000 });

  return {
    base,
    page,
    tz,
    /** Seconds since the demo started. */
    age: () => (Date.now() - started) / 1000,
    async go(path) {
      await page.go(base + path);
      await page.until(() => document.querySelector(".sidebar") !== null, { timeout: 15000 });
    },
    /** Sets the theme ("dark" or "light") and the send hold, then reloads. */
    async prefs({ theme, holdMs }) {
      await page.eval(
        (theme, holdMs) => {
          if (theme) localStorage.setItem("semper.theme", theme);
          if (holdMs !== undefined && holdMs !== null) localStorage.setItem("semper.sendHold", String(holdMs));
        },
        theme ?? "",
        holdMs ?? null,
      );
      if (theme) await page.scheme(theme === "light" ? "light" : "dark");
    },
    async stop() {
      await browser.close();
      await d.stop();
    },
  };
}
