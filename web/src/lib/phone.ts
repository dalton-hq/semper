// The bridge the phone app gives the page (apps/mobile, DECISIONS 225). The
// phone runs the same app as the browser; the bridge adds what only the
// phone has: the paired computer's link (DECISIONS 224), the camera for the
// pairing code, and the approval key behind Face ID or a fingerprint. In a
// browser or the desktop app it is not there.
import { ConnectError, type Interceptor } from "@connectrpc/connect";
import type { ApprovalSigner, PhoneSigner } from "./deviceAnswer";

/** This phone's pairing with one computer. */
export interface PhoneLink {
  /** The loopback mirror on the phone that reaches the computer (DECISIONS 224): the app's calls go here. */
  baseUrl: string;
  /** The mirror's key for this launch: every call carries it. */
  token: string;
  daemonId: string;
  deviceId: string;
  /** The computer's name, as it paired. */
  computer: string;
}

/**
 * Where the approval key lives (DECISIONS 242): the Secure Enclave or a
 * StrongBox chip; the processor's secure area (Android's TEE) on a phone
 * with no StrongBox; or software, on a phone with no secure hardware at all,
 * such as the Android emulator.
 */
export type KeyStore = "secure_enclave" | "strongbox" | "tee" | "software";

const KEY_STORES: readonly string[] = ["secure_enclave", "strongbox", "tee", "software"];

/** A key store the phone reported, or undefined for anything else. */
export function asKeyStore(v: unknown): KeyStore | undefined {
  return typeof v === "string" && KEY_STORES.includes(v) ? (v as KeyStore) : undefined;
}

/**
 * Why a key store is weaker than a separate chip, or undefined when it is one
 * or unknown. Shown with the degraded light, on the phone ("This phone has...")
 * and on the computer's list of phones ("It has...", DECISIONS 271).
 */
export function keyStoreNotice(k: KeyStore | undefined, who = "This phone"): string | undefined {
  switch (k) {
    case "tee":
      return `${who} has no StrongBox chip, so its approval key is kept in the processor's secure area instead.`;
    case "software":
      return `${who} has no secure hardware for keys, so its approval key is kept in software.`;
    default:
      return undefined;
  }
}

export interface SemperPhone {
  platform: "ios" | "android";
  /** The pairing kept on this phone, or undefined before it pairs. */
  link(): Promise<PhoneLink | undefined>;
  /** Opens the camera for the pairing code; resolves with its link, or undefined when the person closes the camera. */
  scan(): Promise<string | undefined>;
  /** False where the phone app has no scanner yet: pairing then takes the pasted link only (DECISIONS 247). */
  canScan: boolean;
  /** Pairs from a link. onCode gets the check code to show; it resolves once the person clicked Pair on the computer. */
  pair(link: string, onCode: (code: string) => void): Promise<PhoneLink>;
  /** True when this phone keeps an approval key behind Face ID or a fingerprint, so it can answer asks. */
  canApprove: boolean;
  /** Where the approval key lives, when the phone says. */
  keyStore?: KeyStore;
  signApproval: ApprovalSigner;
  /** Forgets the pairing on this phone: after it was unpaired, here or on the computer. */
  forget(): Promise<void>;
}

declare global {
  interface Window {
    semperPhone?: SemperPhone;
  }
}

/** The phone app's bridge, when the page runs inside it. */
export function phoneBridge(): SemperPhone | undefined {
  return typeof window === "undefined" ? undefined : window.semperPhone;
}

/** The header the mirror checks on every call. */
export const LINK_TOKEN_HEADER = "X-Semper-Link";

/** Adds the mirror's key to every call. */
export function linkToken(token: string): Interceptor {
  return (next) => (req) => {
    req.header.set(LINK_TOKEN_HEADER, token);
    return next(req);
  };
}

/** The header the device door sets when it refuses a phone that was unpaired (devices.DeviceStateHeader, DECISIONS 243). */
export const DEVICE_STATE_HEADER = "Semper-Device";

/**
 * Calls onUnpaired once when the computer refuses this phone because it was
 * unpaired, here or on the computer: the app then forgets the pairing and
 * shows the pairing screen. Every other refusal passes as it is.
 */
export function forgetWhenUnpaired(onUnpaired: () => void): Interceptor {
  let done = false;
  return (next) => async (req) => {
    try {
      return await next(req);
    } catch (e) {
      if (!done && e instanceof ConnectError && e.metadata.get(DEVICE_STATE_HEADER) === "unpaired") {
        done = true;
        onUnpaired();
      }
      throw e;
    }
  };
}

/** Why a phone with no approval key answers nothing. */
export const CANNOT_APPROVE = "This phone paired without Face ID or a fingerprint, so it cannot answer asks. Set one up, then pair again.";

/** The answers' signer on a phone. One that paired with no approval key refuses, with why. */
export function phoneSigner(phone: SemperPhone, link: PhoneLink): PhoneSigner {
  const sign: ApprovalSigner = phone.canApprove ? (m, p) => phone.signApproval(m, p) : () => Promise.reject(new Error(CANNOT_APPROVE));
  return { daemonId: link.daemonId, deviceId: link.deviceId, sign };
}
