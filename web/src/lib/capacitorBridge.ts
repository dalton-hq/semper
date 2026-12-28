// The phone app's bridge, built on the two native plugins of apps/mobile
// (DECISIONS 225): SemperLink runs the Go link core (pairing, the loopback
// mirror) and SemperKeys holds the approval key behind Face ID or a
// fingerprint. Capacitor's native web view gives the page `window.Capacitor`
// with its plugins, so the web app needs no Capacitor package of its own.
// In a browser or the desktop app there is no `window.Capacitor`, and this
// installs nothing.
import { asKeyStore, type PhoneLink, type SemperPhone } from "./phone";

interface PluginListener {
  remove(): Promise<void> | void;
}

/** SemperLink, as apps/mobile/README.md defines it. */
export interface SemperLinkPlugin {
  paired(): Promise<{ paired: boolean; computer?: string; daemonId?: string; deviceId?: string }>;
  startMirror(): Promise<{ baseUrl: string; token: string }>;
  scan(): Promise<{ link?: string }>;
  pair(o: { link: string }): Promise<{ computer: string; daemonId: string; deviceId: string }>;
  forget(): Promise<void>;
  addListener(event: "checkCode", cb: (e: { code: string }) => void): Promise<PluginListener>;
}

/** SemperKeys, as apps/mobile/README.md defines it. Bytes travel as base64. */
export interface SemperKeysPlugin {
  /** keyStore: where the approval key lives or would live (DECISIONS 242). */
  canApprove(): Promise<{ value: boolean; keyStore?: string }>;
  signApproval(o: { message: string; prompt: string }): Promise<{ signature: string }>;
}

interface CapacitorGlobal {
  isNativePlatform?(): boolean;
  getPlatform?(): string;
  Plugins?: { SemperLink?: SemperLinkPlugin; SemperKeys?: SemperKeysPlugin };
}

declare global {
  interface Window {
    Capacitor?: CapacitorGlobal;
  }
}

function toBase64(b: Uint8Array): string {
  let s = "";
  for (const x of b) s += String.fromCharCode(x);
  return btoa(s);
}

function fromBase64(s: string): Uint8Array {
  const raw = atob(s);
  const out = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
  return out;
}

/** A plugin's refusal as an Error with its sentence; a cancelled Face ID as SignCancelled. */
function asError(e: unknown): Error {
  const code = typeof e === "object" && e !== null && "code" in e ? String((e as { code: unknown }).code) : "";
  const message = e instanceof Error ? e.message : typeof e === "object" && e !== null && "message" in e ? String((e as { message: unknown }).message) : "";
  const err = new Error(message || "The phone could not do that.");
  if (code === "SignCancelled") err.name = "SignCancelled";
  return err;
}

async function call<T>(f: () => Promise<T>): Promise<T> {
  try {
    return await f();
  } catch (e) {
    throw asError(e);
  }
}

/** Installs window.semperPhone from the native plugins, when the page runs in the phone app. */
export async function installCapacitorBridge(win: Window = window): Promise<SemperPhone | undefined> {
  const cap = win.Capacitor;
  const link = cap?.Plugins?.SemperLink;
  const keys = cap?.Plugins?.SemperKeys;
  if (!cap?.isNativePlatform?.() || !link || !keys) return undefined;
  const platform = cap.getPlatform?.() === "android" ? "android" : "ios";
  const { canApprove, keyStore } = await keys.canApprove().then(
    (r) => ({ canApprove: r.value, keyStore: asKeyStore(r.keyStore) }),
    () => ({ canApprove: false, keyStore: undefined }),
  );
  const phone: SemperPhone = {
    platform,
    canApprove,
    // No phone app has a scanner yet: SemperLinkPlugin.scan refuses on Android,
    // and there is no iOS app. Pairing takes the pasted link (DECISIONS 247).
    canScan: false,
    ...(keyStore ? { keyStore } : {}),
    async link(): Promise<PhoneLink | undefined> {
      const p = await call(() => link.paired());
      if (!p.paired || !p.daemonId || !p.deviceId) return undefined;
      const m = await call(() => link.startMirror());
      return { baseUrl: m.baseUrl, token: m.token, daemonId: p.daemonId, deviceId: p.deviceId, computer: p.computer ?? "" };
    },
    async scan() {
      const r = await call(() => link.scan());
      return r.link || undefined;
    },
    async pair(qr, onCode) {
      const listener = await link.addListener("checkCode", (e) => onCode(e.code));
      try {
        const p = await call(() => link.pair({ link: qr }));
        const m = await call(() => link.startMirror());
        return { baseUrl: m.baseUrl, token: m.token, daemonId: p.daemonId, deviceId: p.deviceId, computer: p.computer };
      } finally {
        await listener.remove();
      }
    },
    async signApproval(message, prompt) {
      const r = await call(() => keys.signApproval({ message: toBase64(message), prompt }));
      return fromBase64(r.signature);
    },
    forget: () => call(() => link.forget()),
  };
  win.semperPhone = phone;
  return phone;
}
