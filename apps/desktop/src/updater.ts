// What downloads and installs an update (DECISIONS 406): electron-updater, on
// Semper's releases on GitHub. It is loaded when there is something to
// download, not at every start. What it may do is in src/update.ts.
//
// The files are checked before anything runs: each one's SHA-512 against the
// release's list, and on a Mac the new app's signature against the running
// one's, by macOS (Squirrel.Mac). It downloads only the parts that changed
// where it has the version before.
import { app, autoUpdater as native, session } from "electron";
import fs from "node:fs";
import path from "node:path";
import { cleanHeaders, mayFetch, offersUpdates, trialHost, type Engine } from "./update";

/** The browser session electron-updater makes its requests in. */
const PARTITION = "electron-updater";

/** macOS checks and unpacks the new app before it closes this one. Longer than this, something is wrong. */
const INSTALL_WITHIN_MS = 3 * 60_000;

const CASKS = ["/opt/homebrew/Caskroom/semper-app", "/usr/local/Caskroom/semper-app"];

function read(file: string): string | null {
  try {
    return fs.readFileSync(path.join(process.resourcesPath, file), "utf8");
  } catch {
    return null;
  }
}

/** Whether this very app can update itself. */
export function updatesItself(): boolean {
  return offersUpdates({
    platform: process.platform,
    packaged: app.isPackaged,
    version: app.getVersion(),
    feed: app.isPackaged && read("app-update.yml") !== null,
    homebrew: process.platform === "darwin" && CASKS.some((c) => fs.existsSync(c)),
    appImage: process.env.APPIMAGE,
    packageType: read("package-type")?.trim(),
  });
}

export interface InstallSteps {
  /** Before the installer starts, on Windows and Linux: it replaces files that are in use here. */
  makeWay(): Promise<void>;
  /** It did not start: Semper goes on as it was. */
  goOn(): void;
}

/** electron-updater, set up so that it asks only for Semper's releases and does nothing by itself. */
export async function makeEngine(steps: InstallSteps): Promise<Engine> {
  const trial = trialHost(read("app-update.yml") ?? "");
  const web = session.fromPartition(PARTITION, { cache: false }).webRequest;
  web.onBeforeRequest((d, done) => done({ cancel: !mayFetch(d.url, trial) }));
  web.onBeforeSendHeaders((d, done) => done({ requestHeaders: cleanHeaders(d.requestHeaders, app.getVersion()) }));

  const { autoUpdater } = await import("electron-updater");
  autoUpdater.autoDownload = false;
  autoUpdater.autoInstallOnAppQuit = false; // only a click installs
  autoUpdater.allowPrerelease = false;
  autoUpdater.allowDowngrade = false;
  autoUpdater.disableWebInstaller = true;
  autoUpdater.logger = {
    info: (m?: unknown) => console.info(`updater: ${m}`),
    warn: (m?: unknown) => console.warn(`updater: ${m}`),
    error: (m?: unknown) => console.error(`updater: ${m}`),
  };
  let onPart: (part: number) => void = () => {};
  autoUpdater.on("download-progress", (p) => onPart(p.percent / 100));

  return {
    async newest() {
      const r = await autoUpdater.checkForUpdates();
      return r?.isUpdateAvailable ? r.updateInfo.version : null;
    },
    async download(say) {
      onPart = say;
      await autoUpdater.downloadUpdate();
    },
    install() {
      return new Promise<void>((_, reject) => {
        const failed = (err: Error) => {
          clearTimeout(late);
          autoUpdater.removeListener("error", failed);
          steps.goOn();
          reject(err);
        };
        const late = setTimeout(() => failed(new Error("the installer did not start")), INSTALL_WITHIN_MS);
        autoUpdater.on("error", failed);
        // macOS checks the new app first and closes this one itself, so Semper
        // goes on until then. The others start their installer right away.
        (process.platform === "darwin" ? Promise.resolve() : steps.makeWay()).then(() => autoUpdater.quitAndInstall(true, true)).catch(failed);
      });
    },
  };
}

/** Says when macOS is about to close this app for the new one: its windows must really close then. */
export function onClosingForUpdate(listener: () => void): void {
  native.on("before-quit-for-update", listener);
}
