// Notifications for what needs you (DESIGN 10, PLAN T2.5). lib/notify.ts
// decides what and when; this file keeps the switch from Settings, follows
// the snapshot and the screen, and shows each note: through the desktop app's
// main process when the page runs inside it, else with the browser's
// Notification API, and there only after the person turned it on.
import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { useRouter, useRouterState } from "@tanstack/react-router";
import { ProviderHealth } from "../gen/semper/v1/semper_pb";
import { useAddressChanges, useConnectionRequests, useSnapshot } from "./data";
import { liveRequests } from "./connectionRequests";
import { useNow } from "./now";
import { desktopBridge, type DesktopNoteResult } from "./desktop";
import { inReach } from "./interrupts";
import { fromMemory, initialNotifyState, notifyStep, onScreenIds, toMemory, type Note, type NotifyState } from "./notify";
import { providerName } from "./proto";

export type NotifyPermission = "granted" | "denied" | "default" | "unsupported";

export interface NotifyEnv {
  /** The page runs in the desktop app. */
  desktop: boolean;
  /** The browser's permission, when it matters. */
  permission: NotifyPermission;
}

function browserNotification(): (typeof Notification) | undefined {
  return typeof window !== "undefined" && "Notification" in window ? window.Notification : undefined;
}

export function readNotifyEnv(): NotifyEnv {
  const n = browserNotification();
  const permission: NotifyPermission = n ? (n.permission as NotifyPermission) : "unsupported";
  return { desktop: desktopBridge() !== undefined, permission };
}

const KEY = "semper.notify";
const listeners = new Set<() => void>();
// Used only when storage is blocked.
let fallback: boolean | undefined;

/** On in the desktop app, off in a browser until the person turns it on. */
export function notifyDefault(env: NotifyEnv): boolean {
  return env.desktop;
}

const MEMORY_KEY = "semper.notify.memory";

/** What this browser told the person before (DECISIONS 360): a restart neither repeats it nor forgets it. */
export function readNotifyMemory(): NotifyState {
  try {
    return fromMemory(window.localStorage.getItem(MEMORY_KEY)) ?? initialNotifyState();
  } catch {
    return initialNotifyState();
  }
}

export function keepNotifyMemory(memory: string): void {
  try {
    if (window.localStorage.getItem(MEMORY_KEY) !== memory) window.localStorage.setItem(MEMORY_KEY, memory);
  } catch {
    // Storage is blocked: this page still knows, the next one starts anew.
  }
}

/** The switch, kept per browser like the theme. */
export function readNotify(env: NotifyEnv = readNotifyEnv()): boolean {
  if (fallback !== undefined) return fallback;
  try {
    const v = window.localStorage.getItem(KEY);
    return v === null ? notifyDefault(env) : v === "on";
  } catch {
    return notifyDefault(env);
  }
}

export function setNotify(on: boolean): void {
  try {
    window.localStorage.setItem(KEY, on ? "on" : "off");
    fallback = undefined;
  } catch {
    fallback = on;
  }
  for (const l of [...listeners]) l();
}

function subscribe(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

const snapshot = () => readNotify();

/** The switch from Settings. */
export function useNotifySetting(): boolean {
  return useSyncExternalStore(subscribe, snapshot, snapshot);
}

/** Whether notes can show now: on, and in a browser with its permission. */
export function notifyLive(on: boolean, env: NotifyEnv): boolean {
  return on && (env.desktop || env.permission === "granted");
}

/** The line under the switch in Settings. */
export function notifyLine(on: boolean, env: NotifyEnv): string {
  if (env.desktop) {
    return on
      ? "A notification when something new needs you, or a snoozed item comes back, and one more when you did not see a question. At most one per agent every 2 minutes. A click opens it."
      : "No notifications. The app's icon and the menu bar still count what needs you.";
  }
  if (env.permission === "unsupported") return "This browser cannot show notifications.";
  if (env.permission === "denied") return "This browser blocks notifications from Semper. Allow them in its site settings, then turn this on.";
  return on && env.permission === "granted"
    ? "A notification when something new needs you, or a snoozed item comes back, and one more when you did not see a question, while this tab is open. At most one per agent every 2 minutes."
    : "Off. Turn it on for a notification when something new needs you, while this tab is open.";
}

/** Turns notifications on. A browser asks the person first; it stays off unless they allow it. */
export async function turnOnNotifications(): Promise<NotifyPermission> {
  const env = readNotifyEnv();
  if (env.desktop) {
    setNotify(true);
    return "granted";
  }
  const n = browserNotification();
  if (!n) return "unsupported";
  const permission = env.permission === "default" ? ((await n.requestPermission()) as NotifyPermission) : env.permission;
  setNotify(permission === "granted");
  return permission;
}

/** The test note Settings sends, through the same path as a real one. */
export const TEST_NOTE: Note = { group: "semper-test", title: "Semper", body: "A test notification. A click opens the Inbox.", path: "/", ids: [] };

/** How long the test waits for the system to say what it did. */
export const TEST_NOTE_WAIT_MS = 5_000;

/** What to say once the system said what it did with the test note. */
export function testNoteResultLine(r: DesktopNoteResult): string {
  if (r.shown) return "macOS took it. The first time, macOS asks if Semper may notify you: choose Allow. Still nothing? Check Focus.";
  const why = (r.error ?? "").trim().replace(/[.\s]+$/, "");
  return `macOS did not show it${why ? `: ${why}` : ""}. Check System Settings, Notifications, Semper.`;
}

/** What to say after a test note: where to look when nothing showed. */
export function testNoteLine(env: NotifyEnv): string {
  return env.desktop
    ? "Sent. If nothing showed, allow Semper in System Settings, Notifications."
    : "Sent. If nothing showed, allow notifications for this site in your browser.";
}

/** Shows one note: the desktop app's own, else a browser notification when allowed. */
export function showNote(note: Note, open: (path: string) => void): void {
  const bridge = desktopBridge();
  if (bridge) {
    bridge.notify({ group: note.group, title: note.title, body: note.body, path: note.path });
    return;
  }
  const N = browserNotification();
  if (!N || N.permission !== "granted") return;
  const shown = new N(note.title, { body: note.body, tag: note.group });
  shown.onclick = () => {
    window.focus();
    open(note.path);
    shown.close();
  };
}

/** True while the window shows the page and has focus: what is on screen counts as seen. */
function useWindowSeen(): boolean {
  const read = () => document.visibilityState === "visible" && document.hasFocus();
  const [seen, setSeen] = useState(read);
  useEffect(() => {
    const update = () => setSeen(read());
    document.addEventListener("visibilitychange", update);
    window.addEventListener("focus", update);
    window.addEventListener("blur", update);
    return () => {
      document.removeEventListener("visibilitychange", update);
      window.removeEventListener("focus", update);
      window.removeEventListener("blur", update);
    };
  }, []);
  return seen;
}

/** Follows the snapshot and shows a notification when something new needs you. Runs once, in the shell. */
export function useNotifications(): void {
  const snap = useSnapshot();
  const router = useRouter();
  const path = useRouterState({ select: (s) => s.location.pathname });
  const on = useNotifySetting();
  const seen = useWindowSeen();
  const state = useRef<NotifyState>(undefined);
  const [tick, setTick] = useState(0);

  // A click on a desktop notification opens its page here.
  useEffect(() => desktopBridge()?.onOpen((p) => router.history.push(p)), [router]);

  const data = snap.data;
  const allRequests = useConnectionRequests();
  const addressChanges = useAddressChanges();
  const clock = useNow(15_000);
  const runBots = useMemo(() => new Map([...(data?.openRuns ?? []), ...(data?.recentRuns ?? [])].map((r) => [r.id, r.botKey])), [data]);

  useEffect(() => {
    if (!data) return;
    const env = readNotifyEnv();
    const expired = data.providers.find((p) => p.health === ProviderHealth.AUTH_EXPIRED);
    const requests = liveRequests(allRequests, clock);
    const interrupts = inReach(data);
    const out = notifyStep((state.current ??= readNotifyMemory()), {
      now: Date.now(),
      interrupts,
      requests,
      addressChanges,
      onScreen: onScreenIds({ path, visible: seen, interrupts, runBots, requests, addressChanges }),
      enabled: notifyLive(on, env),
      authExpired: expired !== undefined,
      names: new Map(data.bots.map((b) => [b.botKey, b.name])),
      provider: providerName(expired?.provider ?? data.providers[0]?.provider ?? ""),
    });
    state.current = out.state;
    for (const note of out.notes) showNote(note, (p) => router.history.push(p));
    keepNotifyMemory(toMemory(out.state, [...interrupts, ...requests, ...addressChanges]));
    if (out.nextAt === undefined) return;
    const t = setTimeout(() => setTick((n) => n + 1), Math.max(0, out.nextAt - Date.now()));
    return () => clearTimeout(t);
  }, [data, allRequests, addressChanges, clock, path, seen, on, runBots, router, tick]);
}
