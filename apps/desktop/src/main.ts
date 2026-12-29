// The Semper desktop app (DECISIONS 046, 048).
//
// One window around the same chat UI the daemon serves. The app attaches to a
// running daemon, or starts its own and stops it on Quit. It signs the window
// in by asking the daemon's private socket for a one-time link, so there is no
// browser and no `semper open`. Closing the window keeps Semper watching from the
// menu bar; the Dock and the menu bar show how many things need you.
//
// The window loads only the daemon's own pages. Every other link opens in the
// default browser or app; the page gets no Node access.
//
// Notifications: the page decides what needs you and when (one per agent every
// 2 minutes, never for what you snoozed or saw), and hands each note over the
// preload bridge. This process shows it natively; a click brings the window
// forward at that page. Nothing here acts on an ask.
import { app, BrowserWindow, Menu, Notification, Tray, ipcMain, nativeImage, nativeTheme, shell } from "electron";
import { adoptFormerEnv, carryUserData, formerFolders } from "./carry";
import { AT_LOGIN, loginState, offersLogin, openedAtLogin, type LoginState } from "./login";
import { noteResult, parseNote, type NoteResult } from "./notes";
import { TRAY_STOP_ALL, daemonFile, frameMayNavigate, isKeptFile, mayOpenOutside, printedLink, signInRoute, trayIcon, wentOn } from "./platform";
import { Updates, type UpdateState } from "./update";
import { makeEngine, onClosingForUpdate, updatesItself } from "./updater";
import { ASK_EVERY_MS, Patience, Restarts, START_PAGE, closeStart, daemonError, logSince, rebuildSaid, startFailure, startScript, startWords, type StartWords } from "./start";
import { execFile, spawn, spawnSync, type ChildProcess } from "node:child_process";
import http from "node:http";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

// From before a rename (DECISIONS 070): variables under the former prefix are
// read under the current one, and the page's settings come along in a copy of
// the former data folder. Both before anything reads them; the copy before the
// single-instance lock, which makes the folder.
for (const a of adoptFormerEnv(process.env)) console.warn(`${a.old} is the old name of ${a.new}. Rename it.`);
try {
  const carried = carryUserData(app.getPath("userData"), formerFolders(app.getPath("userData")));
  if (carried) console.warn(`Copied the app's data from ${carried}.`);
} catch (err) {
  console.error(`could not copy the app's former data: ${(err as Error).message}`);
}

const PORT = Number(process.env.SEMPER_PORT ?? 7724);
const HOME = process.env.SEMPER_HOME ?? path.join(os.homedir(), ".semper");
const SOCKET = path.join(HOME, "semper.sock");
const ORIGIN = `http://127.0.0.1:${PORT}`;

let win: BrowserWindow | null = null;
let starting: BrowserWindow | null = null; // the small window that says why the app waits
let tray: Tray | null = null;
let daemon: ChildProcess | null = null; // only when this app started it
let quitting = false;
let hidden = false; // the login opened Semper: no window until the person asks for one
let needsYou = 0;

// SEMPER_QUIET=1: a test window (development, screenshots). It opens behind
// other windows, never takes focus, and stays out of the Dock and menu bar.
const QUIET = process.env.SEMPER_QUIET === "1";

/** The daemon binary: inside the app when it is there, else the repo's bin/ (development). */
function daemonPath(): string {
  if (process.env.SEMPER_BIN) return process.env.SEMPER_BIN;
  const bundled = path.join(process.resourcesPath, "bin", daemonFile(process.platform));
  if (fs.existsSync(bundled)) return bundled;
  return path.resolve(__dirname, "..", "..", "..", "bin", daemonFile(process.platform));
}

/** A one-time sign-in link from the daemon (ARCHITECTURE 13). */
function signInLink(): Promise<string> {
  return signInRoute(process.platform) === "cli" ? signInLinkFromCLI() : signInLinkFromSocket();
}

/** Windows: `semper open --print` asks the socket, since Node cannot reach it there. */
function signInLinkFromCLI(): Promise<string> {
  return new Promise((resolve, reject) => {
    execFile(daemonPath(), ["open", "--print"], { env: process.env, timeout: 5000, windowsHide: true }, (err, stdout) => {
      if (err) return reject(err);
      const link = printedLink(stdout, ORIGIN);
      if (link) resolve(link);
      else reject(new Error("the daemon gave no sign-in link"));
    });
  });
}

/** Asks the daemon's socket for a one-time sign-in link. */
function signInLinkFromSocket(): Promise<string> {
  return new Promise((resolve, reject) => {
    const req = http.request({ socketPath: SOCKET, method: "POST", path: "/sign-in", timeout: 3000 }, (res) => {
      let body = "";
      res.setEncoding("utf8");
      res.on("data", (c: string) => (body += c));
      res.on("end", () => {
        try {
          const url = (JSON.parse(body) as { url?: string }).url;
          if (res.statusCode === 200 && url && url.startsWith(ORIGIN + "/auth?")) resolve(url);
          else reject(new Error(`the daemon answered ${res.statusCode}`));
        } catch (err) {
          reject(err as Error);
        }
      });
    });
    req.on("timeout", () => req.destroy(new Error("the daemon did not answer")));
    req.on("error", reject);
    req.end();
  });
}

const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

/**
 * Says in a small window what the app waits for (start.ts). Closing it hides
 * the words; the start goes on.
 */
function sayStarting(words: StartWords): void {
  if (!starting) {
    starting = new BrowserWindow({
      width: 420,
      height: 190,
      resizable: false,
      minimizable: false,
      maximizable: false,
      fullscreenable: false,
      show: false,
      title: "Semper",
      backgroundColor: nativeTheme.shouldUseDarkColors ? "#111113" : "#f9f9fb", // the sidebar color (tokens.css)
      titleBarStyle: process.platform === "darwin" ? "hiddenInset" : "default",
      webPreferences: { contextIsolation: true, sandbox: true, nodeIntegration: false },
    });
    const w = starting;
    w.setMenuBarVisibility(false);
    w.webContents.on("will-navigate", (e) => e.preventDefault());
    w.webContents.setWindowOpenHandler(() => ({ action: "deny" }));
    w.on("close", () => w.setProgressBar(-1)); // closed by hand: the bar on the Dock icon goes with it
    w.once("ready-to-show", () => (QUIET ? w.showInactive() : w.show()));
    w.loadURL(`data:text/html;charset=utf-8,${encodeURIComponent(START_PAGE)}`).catch((err: Error) => console.error(`the start window did not load: ${err.message}`));
  }
  if (starting.isDestroyed()) return;
  starting.setProgressBar(words.part ?? -1);
  starting.webContents.executeJavaScript(startScript(words)).catch(() => {}); // it was closed meanwhile
}

function doneStarting(): void {
  closeStart(starting);
  starting = null;
}

/** Attaches to a running daemon, or starts one and waits for its socket. */
async function ensureDaemon(): Promise<string> {
  try {
    return await signInLink();
  } catch {
    // Not running: start it.
  }
  const args = ["serve", "--port", String(PORT)];
  if (process.env.SEMPER_DEV) args.push("--dev"); // pages from Vite, for development
  // Every daemon command first moves the home from before a rename (DECISIONS
  // 061). Run a quick one before making the log folder below: that would make
  // the new home and keep the old one out. It refuses while the old daemon runs.
  // windowsHide: the daemon is a console program, and Windows would open a console window for it.
  const prep = spawnSync(daemonPath(), ["version"], { env: process.env, encoding: "utf8", timeout: 15_000, windowsHide: true });
  if (prep.stderr?.trim()) console.warn(prep.stderr.trim());
  if (!prep.error && prep.status !== 0) throw new Error(prep.stderr?.trim().replace(/^\w+: /, "") || "The daemon could not start.");
  // The daemon's log goes to the Semper home, so a problem in the installed app leaves a trace.
  fs.mkdirSync(path.join(HOME, "logs"), { recursive: true, mode: 0o700 });
  const logPath = path.join(HOME, "logs", "semper.log");
  const log = fs.openSync(logPath, "a", 0o600);
  const logFrom = fs.fstatSync(log).size; // what this daemon writes starts here
  daemon = spawn(daemonPath(), args, { env: process.env, stdio: ["ignore", log, log], windowsHide: true });
  fs.closeSync(log);
  let stopped = false;
  let spawnError: string | null = null;
  daemon.on("error", (err) => {
    console.error(`could not start semper serve: ${err.message}`);
    spawnError = err.message;
    stopped = true;
    daemon = null;
  });
  daemon.on("exit", (code) => {
    stopped = true;
    daemon = null;
    if (quitting) return;
    console.error(`semper serve stopped (code ${code})`);
    revive();
  });
  // A daemon that rebuilds the history listens but does not answer yet, so
  // asking can take seconds too: say what it does before asking.
  const patience = new Patience();
  while (!stopped && !patience.isOver) {
    const from = performance.now();
    await wait(ASK_EVERY_MS);
    const said = rebuildSaid(logSince(logPath, logFrom));
    if (!win && !hidden && (said || patience.shouldSay)) sayStarting(startWords(said)); // an open window says it itself
    try {
      return await signInLink();
    } catch {
      // Still starting.
    }
    patience.waited(Math.min(performance.now() - from, 10_000), said);
  }
  // It stopped, perhaps because another Semper started first: ask once more.
  try {
    return await signInLink();
  } catch {
    // Not running.
  }
  throw new Error(
    startFailure({
      reason: spawnError ?? daemonError(logSince(logPath, logFrom)),
      log: shownPath(logPath),
      daemon: daemonPath(),
    }),
  );
}

const restarts = new Restarts();
let reviving = false;

/**
 * Starts Semper again when it stopped under the open app (DECISIONS 325): the
 * daemon this app started, or one from a terminal it was attached to. The page
 * follows the new one by itself; its sign-in holds.
 */
function revive(): void {
  // Starting, or running: a page can be slower to notice than we are.
  if (quitting || opening || reviving || daemon) return;
  const pause = restarts.next(Date.now());
  reviving = true;
  void (pause === null ? askToRevive() : wait(pause))
    .then(() => (quitting ? undefined : ensureDaemon()))
    .then(
      () => (reviving = false),
      (err: Error) => {
        console.error(`could not start Semper again: ${err.message}`);
        lastFailure = err.message;
        reviving = false;
        revive();
      },
    );
}

let lastFailure = "";

/** It keeps stopping: say so, and start it again only when the person says. */
async function askToRevive(): Promise<void> {
  const { dialog } = await import("electron");
  const { response } = await dialog.showMessageBox({
    type: "error",
    message: "Semper keeps stopping",
    detail: lastFailure || `The log is at ${shownPath(path.join(HOME, "logs", "semper.log"))}.`,
    buttons: ["Try again", "Quit Semper"],
    defaultId: 0,
    cancelId: 0,
  });
  if (response === 1) {
    app.quit();
    return;
  }
  restarts.clear();
}

/** A path under the home folder as ~/..., outside Windows. */
function shownPath(p: string): string {
  const home = os.homedir();
  return process.platform !== "win32" && p.startsWith(home + path.sep) ? "~" + p.slice(home.length) : p;
}

function isDaemonPage(url: string): boolean {
  try {
    return new URL(url).origin === ORIGIN;
  } catch {
    return false;
  }
}

/** Links that leave Semper open outside it: the browser, the mail or phone app, Maps, or Grok Bot's app (platform.ts). */
function openOutside(url: string): void {
  if (mayOpenOutside(url)) void shell.openExternal(url);
}

let opening: Promise<void> | null = null;

/** Opens the window, once: the Dock and the menu bar ask again while the daemon starts, and a second ask must not start a second daemon. */
function createWindow(): Promise<void> {
  opening ??= openWindow().finally(() => {
    opening = null;
    doneStarting();
  });
  return opening;
}

async function openWindow(): Promise<void> {
  const link = await ensureDaemon();
  win = new BrowserWindow({
    width: 1280,
    height: 820,
    minWidth: 860,
    minHeight: 560,
    title: "Semper",
    show: false,
    backgroundColor: "#111113", // the sidebar color (tokens.css), so the first frame is not white
    titleBarStyle: process.platform === "darwin" ? "hiddenInset" : "default",
    trafficLightPosition: { x: 16, y: 14 },
    webPreferences: {
      preload: path.join(__dirname, "preload.js"),
      contextIsolation: true,
      sandbox: true,
      nodeIntegration: false,
      spellcheck: true,
    },
    // Hidden at login: the page must know nobody sees it, so it still notifies.
    paintWhenInitiallyHidden: !hidden,
  });
  win.webContents.on("will-navigate", (e, url) => {
    if (!isDaemonPage(url)) {
      e.preventDefault();
      openOutside(url);
    }
  });
  // Semper draws no frame of its own: one that appears goes nowhere.
  win.webContents.on("will-frame-navigate", (e) => {
    if (!e.isMainFrame && !frameMayNavigate(e.url)) e.preventDefault();
  });
  win.webContents.setWindowOpenHandler(({ url }) => {
    if (isKeptFile(url, ORIGIN)) {
      // A plain window on the same sign-in, with no preload: it shows a file.
      return {
        action: "allow",
        overrideBrowserWindowOptions: { title: "Semper", webPreferences: { contextIsolation: true, sandbox: true, nodeIntegration: false } },
      };
    }
    openOutside(url);
    return { action: "deny" };
  });
  win.webContents.on("did-create-window", (file) => {
    file.setMenuBarVisibility(false);
    file.webContents.on("will-navigate", (e) => e.preventDefault());
    file.webContents.setWindowOpenHandler(() => ({ action: "deny" }));
  });
  // Another program can take the port once Semper stops (SECURITY.md). A page
  // loads only while this person's own daemon answers on its private socket.
  win.webContents.session.webRequest.onBeforeRequest({ urls: [ORIGIN + "/*"], types: ["mainFrame"] }, (_d, done) => {
    signInLink().then(
      () => done({}),
      () => done({ cancel: true }),
    );
  });
  // The sign-in ended, or is from before an update: sign in again.
  win.webContents.on("did-navigate", (_e, url, code) => {
    if (code === 401 && isDaemonPage(url)) signInAgain();
  });
  // A blank window says nothing: log why the page did not load or broke.
  win.webContents.on("did-fail-load", (_e, code, desc, url) => console.error(`page failed to load (${code} ${desc}): ${url}`));
  win.webContents.on("console-message", (e) => {
    if (e.level === "error" || e.level === "warning") console.error(`page ${e.level}: ${e.message} (${e.sourceId}:${e.lineNumber})`);
  });
  win.webContents.on("render-process-gone", (_e, d) => console.error(`page process gone: ${d.reason}`));
  // The page title is "(N) Semper" when N things need you.
  win.on("page-title-updated", (e, title) => {
    e.preventDefault();
    const m = /^\((\d+)\)/.exec(title);
    setNeedsYou(m ? Number(m[1]) : 0);
  });
  const show = () => {
    if (!hidden) showWindow();
  };
  win.once("ready-to-show", show);
  win.on("close", (e) => {
    if (!quitting) {
      e.preventDefault(); // keep watching from the menu bar
      win?.hide();
    }
  });
  await signInWith(win, link);
  show(); // in case ready-to-show came before the listener, or never
}

// The notification shown per group (an agent, or the provider), so a newer one
// replaces the older and neither is garbage collected while on screen.
const shown = new Map<string, Notification>();

ipcMain.on("semper:notify", (e, raw: unknown) => {
  // Only from our window, while it shows a page of the daemon.
  if (!win || e.sender !== win.webContents || !isDaemonPage(e.senderFrame?.url ?? "")) return;
  const note = parseNote(raw);
  if (!note) return;
  // Tell the page what the system did, so Settings' test can say it.
  const report = (r: NoteResult) => {
    if (win && !win.isDestroyed()) win.webContents.send("semper:notify-result", r);
  };
  if (!Notification.isSupported()) {
    report(noteResult(note.group, { error: "This computer cannot show notifications" }));
    return;
  }
  shown.get(note.group)?.close();
  const n = new Notification({ title: note.title, body: note.body });
  n.on("show", () => report(noteResult(note.group, { shown: true })));
  n.on("failed", (_e, error) => {
    console.error(`semper: the system did not show a notification: ${error}`);
    report(noteResult(note.group, { error }));
  });
  n.on("click", () => {
    showWindow();
    win?.webContents.send("semper:open", note.path);
  });
  n.on("close", () => {
    if (shown.get(note.group) === n) shown.delete(note.group);
  });
  shown.set(note.group, n);
  n.show();
});

ipcMain.on("semper:down", (e) => {
  if (win && e.sender === win.webContents && isDaemonPage(e.senderFrame?.url ?? "")) revive();
});

/** Opens a sign-in link in the window. Its page keeps the key and goes on to the app. */
async function signInWith(w: BrowserWindow, link: string): Promise<void> {
  try {
    await w.loadURL(link);
  } catch (err) {
    if (!wentOn(err)) throw err;
  }
}

let signedInAt = 0;

/** Signs the window in with a new link, so nobody types anything. At most once each 10 s: a sign-in that does not hold must not loop. */
function signInAgain(): void {
  if (quitting || Date.now() - signedInAt < 10_000) return;
  signedInAt = Date.now();
  signInLink()
    .then((link) => (win ? signInWith(win, link) : undefined))
    .catch((err: Error) => console.error(`could not sign in again: ${err.message}`));
}

ipcMain.on("semper:sign-in", (e) => {
  if (win && e.sender === win.webContents && isDaemonPage(e.senderFrame?.url ?? "")) signInAgain();
});

/** Opening at login: what the system says now, or after a change. Null where the app cannot do it. */
function openAtLogin(asked?: boolean): LoginState | null {
  if (!offersLogin(process.platform, app.isPackaged)) return null;
  const windows = process.platform === "win32" ? { args: [AT_LOGIN] } : {};
  const movable = process.platform === "darwin" && !app.isInApplicationsFolder();
  if (asked !== undefined && !(asked && movable)) {
    app.setLoginItemSettings({ openAtLogin: asked, ...windows });
    return loginState(app.getLoginItemSettings(windows), { asked, movable });
  }
  return loginState(app.getLoginItemSettings(windows), { movable });
}

ipcMain.handle("semper:open-at-login", (e, asked: unknown) => {
  if (!win || e.sender !== win.webContents || !isDaemonPage(e.senderFrame?.url ?? "")) return null;
  return openAtLogin(typeof asked === "boolean" ? asked : undefined);
});

/**
 * Updating this app from inside it (DECISIONS 406): null where it cannot. The
 * page says that a newer Semper is out, since the daemon asks GitHub.
 */
const updates = updatesItself()
  ? new Updates({ engine: () => makeEngine({ makeWay, goOn }), running: app.getVersion(), say: saidUpdate })
  : null;

function saidUpdate(state: UpdateState): void {
  if (win && !win.isDestroyed()) win.webContents.send("semper:update-state", state);
  if (state.step !== "downloading") updateTrayMenu();
  if (state.step === "failed") console.error(`semper: could not update to ${state.version}: ${state.reason}`);
}

/** Windows and Linux: the daemon lets go of its files and the new app may take this one's place. */
async function makeWay(): Promise<void> {
  quitting = true;
  await stopDaemon();
  app.releaseSingleInstanceLock();
}

/** The new Semper did not start: this one goes on. */
function goOn(): void {
  if (!quitting) return;
  quitting = false;
  app.requestSingleInstanceLock();
  revive();
}

ipcMain.handle("semper:update", (e, verb: unknown, version: unknown) => {
  if (!updates || !win || e.sender !== win.webContents || !isDaemonPage(e.senderFrame?.url ?? "")) return null;
  // Not waited for: the page hears each step (semper:update-state).
  if (verb === "look") void updates.look(version);
  else if (verb === "retry") void updates.retry();
  else if (verb === "restart") void updates.restart();
  return updates.state;
});

function setNeedsYou(n: number): void {
  needsYou = n;
  app.setBadgeCount(n);
  tray?.setTitle(n > 0 ? ` ${n}` : "", { fontType: "monospacedDigit" });
  tray?.setToolTip(n > 0 ? `Semper: ${n} ${n === 1 ? "needs" : "need"} you` : "Semper");
  updateTrayMenu();
}

function showWindow(): void {
  hidden = false;
  if (!win) {
    // Still starting: whoever began it says why it failed. Bring the words forward.
    if (opening) {
      if (starting && !starting.isDestroyed() && !QUIET) starting.show();
      return;
    }
    createWindow().catch((err: Error) => console.error(`could not open the window: ${err.message}`));
    return;
  }
  if (QUIET) {
    win.showInactive();
    return;
  }
  if (win.isMinimized()) win.restore();
  win.show();
  win.focus();
  // Started from a terminal or at login, the app is not active: bring it forward.
  app.focus({ steal: true });
}

function updateTrayMenu(): void {
  const ready = updates?.state.step === "ready" ? updates.state.version : null;
  tray?.setContextMenu(
    Menu.buildFromTemplate([
      { label: "Open Semper", click: showWindow },
      { label: needsYou > 0 ? `${needsYou} ${needsYou === 1 ? "needs" : "need"} you` : "Nothing needs you", enabled: false },
      { type: "separator" },
      {
        label: TRAY_STOP_ALL.label,
        click: () => {
          showWindow();
          win?.webContents.send("semper:open", TRAY_STOP_ALL.path);
        },
      },
      { type: "separator" },
      ...(ready ? [{ label: `Restart to update to ${ready}`, click: () => void updates?.restart() }] : []),
      { label: "Quit Semper", accelerator: "CommandOrControl+Q", click: () => app.quit() },
    ]),
  );
}

function createTray(): void {
  if (QUIET) {
    app.dock?.hide();
    return;
  }
  // Semper's mark: a template image on macOS, which tints it for light and dark
  // menu bars, with the count next to it; on its dark square elsewhere.
  // Without the image, the word "Semper".
  const icon = nativeImage.createFromPath(path.join(app.getAppPath(), "assets", trayIcon(process.platform)));
  tray = new Tray(icon.isEmpty() ? nativeImage.createEmpty() : icon);
  tray.setToolTip("Semper");
  if (icon.isEmpty()) tray.setTitle(" Semper");
  updateTrayMenu();
  tray.on("click", showWindow);
}

async function stopDaemon(): Promise<void> {
  const child = daemon;
  if (!child) return;
  child.kill("SIGTERM");
  // It lets calls on their way finish, for 5 s at most (shutTime in
  // internal/daemon), so give it a little longer than that.
  for (let i = 0; i < 80 && daemon; i++) await wait(100);
  daemon?.kill("SIGKILL");
}

if (!app.requestSingleInstanceLock()) {
  app.quit();
} else {
  app.setName("Semper");
  app.on("second-instance", showWindow);
  app.on("activate", showWindow);
  app.on("before-quit", () => {
    quitting = true;
  });
  onClosingForUpdate(() => {
    quitting = true; // else closing the window would only hide it, and the update would wait forever
  });
  app.on("will-quit", (e) => {
    if (daemon) {
      e.preventDefault();
      void stopDaemon().then(() => app.quit());
    }
  });
  app.on("window-all-closed", () => {
    // Keep running in the menu bar on every system.
  });
  void app.whenReady().then(async () => {
    hidden = openedAtLogin(process.platform === "darwin" ? app.getLoginItemSettings() : {}, process.argv);
    createTray();
    try {
      await createWindow();
    } catch (err) {
      if (quitting) return; // the person quit while it started
      const { dialog } = await import("electron");
      dialog.showErrorBox("Semper could not start", (err as Error).message);
      app.quit();
    }
  });
}
