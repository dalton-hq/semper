// Runs before the page, in its own world (contextIsolation, sandbox). It
// marks the page as the desktop app, so the window controls get room, and
// gives it one small bridge: hand a notification to the main process, and
// hear which page a click on one should open, say that Semper does not
// answer or that the page is not signed in, or read and change whether Semper opens at login. The page gets no
// Node or Electron access beyond that. The page does not exist yet when this
// runs, so the mark waits for it.
import { contextBridge, ipcRenderer, type IpcRendererEvent } from "electron";

const mark = () => {
  document.documentElement.dataset.desktop = process.platform === "darwin" ? "mac" : "other";
};
if (document.documentElement) mark();
else window.addEventListener("DOMContentLoaded", mark, { once: true });

contextBridge.exposeInMainWorld("semperDesktop", {
  // The main process checks the note again; it shows text and opens a page, nothing else.
  notify: (note: unknown) => ipcRenderer.send("semper:notify", note),
  onOpen: (listener: (path: string) => void) => {
    const handler = (_e: IpcRendererEvent, path: unknown) => {
      if (typeof path === "string") listener(path);
    };
    ipcRenderer.on("semper:open", handler);
    return () => ipcRenderer.removeListener("semper:open", handler);
  },
  // Semper does not answer the page: the main process looks, and starts it when it is not running.
  semperDown: () => ipcRenderer.send("semper:down"),
  // The page is not signed in: the main process signs the window in again.
  signIn: () => ipcRenderer.send("semper:sign-in"),
  // Opening Semper when the person logs in: what the system says, and changing it. Null where the app cannot.
  openAtLogin: {
    get: () => ipcRenderer.invoke("semper:open-at-login"),
    set: (on: boolean) => ipcRenderer.invoke("semper:open-at-login", on === true),
  },
  // What the system did with each note: shown, or refused with its reason.
  onNotifyResult: (listener: (result: { group: string; shown: boolean; error?: string }) => void) => {
    const handler = (_e: IpcRendererEvent, r: unknown) => {
      if (typeof r !== "object" || r === null) return;
      const o = r as Record<string, unknown>;
      if (typeof o.group !== "string" || typeof o.shown !== "boolean") return;
      listener({ group: o.group, shown: o.shown, ...(typeof o.error === "string" ? { error: o.error } : {}) });
    };
    ipcRenderer.on("semper:notify-result", handler);
    return () => ipcRenderer.removeListener("semper:notify-result", handler);
  },
});
