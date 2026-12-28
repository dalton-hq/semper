// A small Chrome DevTools Protocol client for the launch pictures: Node's own
// WebSocket and fetch, and the Chrome already on this computer. No package.
//
//   const browser = await launch({ port: 9333, userDataDir });
//   const page = await browser.page();
//   await page.size(1600, 1000, 2);
//   await page.go("http://127.0.0.1:7790/");
//   await page.shot("out.png");
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const CHROME = [
  process.env.CHROME,
  "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  "/Applications/Chromium.app/Contents/MacOS/Chromium",
  "/usr/bin/google-chrome",
  "/usr/bin/chromium",
].filter(Boolean);

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

/**
 * Starts a headless Chrome with a debugging port, or reuses one already there.
 * The back/forward cache is off unless bfcache is true: a recording should
 * load each page fresh (tabs.mjs turns it on to check the app with it).
 */
export async function launch({ port = 9333, userDataDir, reuse = true, bfcache = false } = {}) {
  let proc;
  if (!(reuse && (await alive(port)))) {
    const bin = CHROME.find((p) => existsSync(p));
    if (!bin) throw new Error("No Chrome found. Set CHROME to its path.");
    mkdirSync(userDataDir, { recursive: true });
    proc = spawn(
      bin,
      [
        "--headless=new",
        `--remote-debugging-port=${port}`,
        `--user-data-dir=${userDataDir}`,
        "--no-first-run",
        "--no-default-browser-check",
        "--hide-scrollbars",
        "--force-color-profile=srgb",
        "--font-render-hinting=none",
        ...(bfcache ? [] : ["--disable-features=BackForwardCache"]),
        "about:blank",
      ],
      { stdio: "ignore" },
    );
    for (let i = 0; i < 100 && !(await alive(port)); i++) await sleep(100);
  }
  const version = await (await fetch(`http://127.0.0.1:${port}/json/version`)).json();
  const conn = await connect(version.webSocketDebuggerUrl);
  return {
    conn,
    proc,
    /** The first page, attached. */
    async page() {
      const { targetInfos } = await conn.send("Target.getTargets");
      let t = targetInfos.find((x) => x.type === "page");
      if (!t) t = { targetId: (await conn.send("Target.createTarget", { url: "about:blank" })).targetId };
      const { sessionId } = await conn.send("Target.attachToTarget", { targetId: t.targetId, flatten: true });
      const page = new Page(conn, sessionId);
      await page.send("Page.enable");
      await page.send("Runtime.enable");
      return page;
    },
    async close() {
      if (proc) proc.kill();
      conn.ws.close();
    },
  };
}

async function alive(port) {
  try {
    return (await fetch(`http://127.0.0.1:${port}/json/version`)).ok;
  } catch {
    return false;
  }
}

function connect(url) {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(url);
    let seq = 0;
    const waiting = new Map();
    const listeners = new Set();
    ws.onopen = () =>
      resolve({
        ws,
        send(method, params = {}, sessionId) {
          const id = ++seq;
          ws.send(JSON.stringify({ id, method, params, ...(sessionId ? { sessionId } : {}) }));
          return new Promise((res, rej) => waiting.set(id, { res, rej, method }));
        },
        on(fn) {
          listeners.add(fn);
          return () => listeners.delete(fn);
        },
      });
    ws.onerror = (e) => reject(e);
    ws.onmessage = (m) => {
      const msg = JSON.parse(m.data);
      if (msg.id && waiting.has(msg.id)) {
        const w = waiting.get(msg.id);
        waiting.delete(msg.id);
        if (msg.error) w.rej(new Error(`${w.method}: ${msg.error.message}`));
        else w.res(msg.result);
        return;
      }
      for (const fn of listeners) fn(msg);
    };
  });
}

export class Page {
  constructor(conn, sessionId) {
    this.conn = conn;
    this.sessionId = sessionId;
  }

  send(method, params = {}) {
    return this.conn.send(method, params, this.sessionId);
  }

  /** The page's size in CSS pixels and its pixel ratio. */
  async size(width, height, scale = 2) {
    await this.send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: scale, mobile: false });
  }

  /** Dark or light, as the system would say. */
  async scheme(value) {
    await this.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value }] });
  }

  async timezone(id) {
    await this.send("Emulation.setTimezoneOverride", { timezoneId: id });
  }

  /** Runs a script in every new document before the page's own. */
  async onNewDocument(source) {
    await this.send("Page.addScriptToEvaluateOnNewDocument", { source });
  }

  async go(url) {
    const loaded = this.wait("Page.loadEventFired", 15000);
    await this.send("Page.navigate", { url });
    await loaded;
  }

  wait(method, timeout = 10000) {
    return new Promise((resolve, reject) => {
      const t = setTimeout(() => {
        off();
        reject(new Error(`timed out waiting for ${method}`));
      }, timeout);
      const off = this.conn.on((msg) => {
        if (msg.sessionId === this.sessionId && msg.method === method) {
          clearTimeout(t);
          off();
          resolve(msg.params);
        }
      });
    });
  }

  /** Evaluates an expression (or a function and its arguments) in the page. */
  async eval(fn, ...args) {
    const expression = typeof fn === "function" ? `(${fn})(...${JSON.stringify(args)})` : fn;
    const r = await this.send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true });
    if (r.exceptionDetails) throw new Error(`eval: ${r.exceptionDetails.exception?.description ?? r.exceptionDetails.text}`);
    return r.result.value;
  }

  /** Waits until fn returns something truthy in the page. */
  async until(fn, { timeout = 10000, args = [] } = {}) {
    const end = Date.now() + timeout;
    for (;;) {
      const v = await this.eval(fn, ...args).catch(() => undefined);
      if (v) return v;
      if (Date.now() > end) throw new Error(`timed out: ${String(fn).slice(0, 160)}`);
      await sleep(100);
    }
  }

  /** The center of the first element matching a selector, or holding a text. */
  async where({ selector, text, within, exact = false, last = false }) {
    return this.eval(
      (selector, text, within, exact, last) => {
        const root = within ? document.querySelector(within) : document;
        if (!root) return null;
        const visible = (el) => {
          const r = el.getBoundingClientRect();
          const s = getComputedStyle(el);
          return r.width > 0 && r.height > 0 && s.visibility !== "hidden" && s.display !== "none";
        };
        let list = [...root.querySelectorAll(selector || "button, a, [role=button], [role=option], [role=menuitem], [role=tab], [role=radio], [role=switch], label, li, span, div, p, h1, h2, h3")];
        if (text) {
          const want = text.toLowerCase();
          list = list.filter((el) => {
            const own = (el.innerText || el.textContent || "").trim().replace(/\s+/g, " ").toLowerCase();
            return exact ? own === want : own.includes(want);
          });
          // The innermost holder of the words.
          list = list.filter((el) => !list.some((o) => o !== el && el.contains(o)));
        }
        list = list.filter(visible);
        const el = last ? list[list.length - 1] : list[0];
        if (!el) return null;
        el.scrollIntoView({ block: "nearest" });
        const r = el.getBoundingClientRect();
        return { x: r.x + r.width / 2, y: r.y + r.height / 2, w: r.width, h: r.height };
      },
      selector ?? "",
      text ?? "",
      within ?? "",
      exact,
      last,
    );
  }

  /** Moves the mouse in steps, so a recording shows it travel. */
  async move(x, y, steps = 1) {
    const from = this.mouse ?? { x: x - 40, y: y - 20 };
    for (let i = 1; i <= steps; i++) {
      const t = i / steps;
      const e = t < 0.5 ? 2 * t * t : 1 - (-2 * t + 2) ** 2 / 2;
      await this.send("Input.dispatchMouseEvent", { type: "mouseMoved", x: from.x + (x - from.x) * e, y: from.y + (y - from.y) * e });
      if (steps > 1) await sleep(16);
    }
    this.mouse = { x, y };
    await this.eval((x, y) => window.__cursor?.(x, y), x, y).catch(() => {});
  }

  async clickAt(x, y, { steps = 1, pause = 0 } = {}) {
    await this.move(x, y, steps);
    if (pause) await sleep(pause);
    await this.eval((x, y) => window.__click?.(x, y), x, y).catch(() => {});
    await this.send("Input.dispatchMouseEvent", { type: "mousePressed", x, y, button: "left", clickCount: 1 });
    await this.send("Input.dispatchMouseEvent", { type: "mouseReleased", x, y, button: "left", clickCount: 1 });
  }

  /** Clicks the first visible element that matches. */
  async click(target, opts = {}) {
    const spec = typeof target === "string" ? { text: target } : target;
    const deadline = Date.now() + (opts.timeout ?? 8000);
    // A thread scrolls to its end after it opens: click a place only once it has stopped moving.
    let at = null;
    for (;;) {
      const was = at;
      at = await this.where(spec);
      if (at && was && Math.abs(at.x - was.x) < 1 && Math.abs(at.y - was.y) < 1) break;
      if (Date.now() > deadline) throw new Error(`${at ? "it never held still" : "nothing to click"}: ${JSON.stringify(spec)}`);
      await sleep(at ? 80 : 100);
    }
    await this.clickAt(at.x, at.y, opts);
    return at;
  }

  async hover(target, opts = {}) {
    const spec = typeof target === "string" ? { text: target } : target;
    const at = await this.where(spec);
    if (!at) throw new Error(`nothing to hover: ${JSON.stringify(spec)}`);
    await this.move(at.x, at.y, opts.steps ?? 1);
    return at;
  }

  /** Types text, one key at a time, with a delay between keys. */
  async type(text, delay = 0) {
    for (const ch of text) {
      if (ch === "\n") await this.key("Enter");
      else await this.send("Input.insertText", { text: ch });
      if (delay) await sleep(delay);
    }
  }

  /** Presses a key: "Enter", "Escape", "Tab", "ArrowDown", "a"; modifiers: 1 Alt, 2 Ctrl, 4 Meta, 8 Shift. */
  async key(key, modifiers = 0) {
    const named = {
      Enter: { code: "Enter", keyCode: 13, text: "\r" },
      Escape: { code: "Escape", keyCode: 27 },
      Tab: { code: "Tab", keyCode: 9 },
      Backspace: { code: "Backspace", keyCode: 8 },
      ArrowDown: { code: "ArrowDown", keyCode: 40 },
      ArrowUp: { code: "ArrowUp", keyCode: 38 },
    }[key];
    const k = named ?? { code: /^[a-z]$/i.test(key) ? `Key${key.toUpperCase()}` : /^\d$/.test(key) ? `Digit${key}` : key, keyCode: key.toUpperCase().charCodeAt(0), text: key };
    const text = modifiers & (2 | 4) ? undefined : k.text;
    await this.send("Input.dispatchKeyEvent", { type: text ? "keyDown" : "rawKeyDown", key, code: k.code, windowsVirtualKeyCode: k.keyCode, modifiers, text });
    await this.send("Input.dispatchKeyEvent", { type: "keyUp", key, code: k.code, windowsVirtualKeyCode: k.keyCode, modifiers });
  }

  /** A PNG of the viewport at the page's pixel ratio. */
  async shot(path) {
    const { data } = await this.send("Page.captureScreenshot", { format: "png", captureBeyondViewport: false });
    writeFileSync(path, Buffer.from(data, "base64"));
  }

  /**
   * Records the page as JPEG frames with their times, for ffmpeg. Returns a
   * function that stops and resolves to the frames written.
   */
  async record(dir, { width, height, quality = 90 } = {}) {
    mkdirSync(dir, { recursive: true });
    const frames = [];
    const off = this.conn.on(async (msg) => {
      if (msg.sessionId !== this.sessionId || msg.method !== "Page.screencastFrame") return;
      const { data, metadata, sessionId } = msg.params;
      const file = join(dir, `f${String(frames.length).padStart(6, "0")}.jpg`);
      frames.push({ file, t: metadata.timestamp });
      writeFileSync(file, Buffer.from(data, "base64"));
      this.send("Page.screencastFrameAck", { sessionId }).catch(() => {});
    });
    await this.send("Page.startScreencast", { format: "jpeg", quality, maxWidth: width, maxHeight: height, everyNthFrame: 1 });
    return async () => {
      await this.send("Page.stopScreencast");
      off();
      return frames;
    };
  }
}
