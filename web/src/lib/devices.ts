// Phones paired with this computer (DECISIONS 222): the list in
// Settings, Devices, and one pairing at a time. Pairing shows a QR code; the
// phone that scans it shows a check code, and so does this screen; the person
// clicks Pair when they match. Only this computer's own door takes the click.
import { useCallback, useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ConnectError } from "@connectrpc/connect";
import { PairingState, type Device, type StartPairingResponse } from "../gen/semper/v1/semper_pb";
import { useSemper } from "./data";
import type { LightState } from "./lights";
import { asKeyStore, keyStoreNotice, type KeyStore } from "./phone";

export const devicesKey = ["devices"] as const;

/** The paired and unpaired devices, newest first; this device's id when asked from a phone. */
export function useDevices() {
  const { data } = useSemper();
  return useQuery({ queryKey: devicesKey, queryFn: () => data.listDevices({}), refetchInterval: 15_000 });
}

/** Unpairs a device: its connections close at once. */
export function useRevokeDevice() {
  const { data } = useSemper();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (deviceId: string) => data.revokeDevice({ deviceId }),
    onSettled: () => qc.invalidateQueries({ queryKey: devicesKey }),
  });
}

const PLATFORMS: Record<string, string> = { ios: "iPhone", android: "Android", macos: "Mac", windows: "Windows", linux: "Linux" };

export function platformName(p: string): string {
  return PLATFORMS[p] ?? p;
}

const ROUTES: Record<string, string> = { home: "your home network", tailnet: "your tailnet", loopback: "this computer" };

export function routeName(r: string): string {
  return ROUTES[r] ?? "an unknown route";
}

/** A device's state as a light and its words: connected, seen, or unpaired. */
export function deviceState(d: Device, now: Date): { light: LightState; state: string; line: string } {
  if (d.revokedAt) return { light: "quiet", state: "Unpaired", line: "Its connections were closed. Pair it again to use it." };
  if (d.connected) return { light: "ran", state: "Connected", line: `Over ${routeName(d.lastRoute)}.` };
  const seen = d.lastSeenAt ? new Date(Number(d.lastSeenAt.seconds) * 1000) : undefined;
  if (seen) return { light: "quiet", state: "Not connected", line: `Last seen ${agoWords(seen, now)} over ${routeName(d.lastRoute)}.` };
  return { light: "quiet", state: "Not connected", line: "Not seen since Semper started." };
}

function agoWords(t: Date, now: Date): string {
  const min = Math.max(0, Math.round((now.getTime() - t.getTime()) / 60_000));
  if (min < 1) return "just now";
  if (min < 60) return min === 1 ? "1 minute ago" : `${min} minutes ago`;
  const h = Math.round(min / 60);
  if (h < 24) return h === 1 ? "1 hour ago" : `${h} hours ago`;
  return t.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

/**
 * What a paired phone can do with asks, and where its approval key lives, as
 * the phone said when it paired (DECISIONS 271). A key outside a separate chip
 * also gets the degraded light with why. A phone that paired before Semper
 * recorded it, or did not say, is unknown: never a guess.
 */
export function deviceKeyWords(d: Device): { line: string; degraded?: string } {
  if (!d.canApprove) return { line: "Cannot answer asks." };
  const k = asKeyStore(d.keyStore);
  switch (k) {
    case "secure_enclave":
      return { line: "Answers asks with a key in its Secure Enclave." };
    case "strongbox":
      return { line: "Answers asks with a key in its StrongBox chip." };
    case "tee":
    case "software":
      return { line: "Answers asks.", degraded: keyStoreNotice(k, "It") };
    default:
      return { line: "Answers asks. Where it keeps its approval key is unknown." };
  }
}

/** A 6-digit check code as two groups of three, as both screens show it. */
export function spacedCode(code: string): string {
  return code.length === 6 ? `${code.slice(0, 3)} ${code.slice(3)}` : code;
}

/** Whether module (x, y) of a QR code is dark: packed one bit each, row by row, high bit first. */
export function qrDark(size: number, modules: Uint8Array, x: number, y: number): boolean {
  const i = y * size + x;
  return ((modules[i >> 3] ?? 0) >> (7 - (i & 7))) & 1 ? true : false;
}

/** The dark modules of a QR code as one SVG path, one unit per module. */
export function qrPath(size: number, modules: Uint8Array): string {
  const parts: string[] = [];
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      if (qrDark(size, modules, x, y)) parts.push(`M${x} ${y}h1v1h-1z`);
    }
  }
  return parts.join("");
}

/** One pairing, as Settings shows it. */
export type Pairing =
  | { step: "idle" }
  | { step: "starting" }
  | { step: "waiting"; offer: StartPairingResponse }
  | { step: "claimed"; offer: StartPairingResponse; name: string; platform: string; code: string; canApprove: boolean; keyStore?: KeyStore }
  | { step: "confirming"; offer: StartPairingResponse; name: string; platform: string; code: string; canApprove: boolean; keyStore?: KeyStore }
  | { step: "paired"; device: Device }
  | { step: "ended"; message: string };

function words(e: unknown): string {
  if (e instanceof ConnectError) return e.rawMessage;
  if (e instanceof Error) return e.message;
  return "Semper could not pair the phone.";
}

/** Starts a pairing, follows it, and confirms or cancels it. Leaving the screen cancels it. */
export function usePairing() {
  const { data } = useSemper();
  const qc = useQueryClient();
  const [pairing, setPairing] = useState<Pairing>({ step: "idle" });
  const abort = useRef<AbortController | undefined>(undefined);
  const offerId = useRef("");

  const stop = useCallback(() => {
    abort.current?.abort();
    abort.current = undefined;
  }, []);

  const start = useCallback(async () => {
    stop();
    setPairing({ step: "starting" });
    let offer: StartPairingResponse;
    try {
      offer = await data.startPairing({});
    } catch (e) {
      setPairing({ step: "ended", message: words(e) });
      return;
    }
    if (offer.problem) {
      setPairing({ step: "ended", message: offer.problem });
      return;
    }
    offerId.current = offer.offerId;
    setPairing({ step: "waiting", offer });
    const ctl = new AbortController();
    abort.current = ctl;
    try {
      for await (const m of data.watchPairing({ offerId: offer.offerId }, { signal: ctl.signal })) {
        if (m.heartbeat) continue;
        switch (m.state) {
          case PairingState.CLAIMED:
            setPairing({
              step: "claimed",
              offer,
              name: m.deviceName,
              platform: m.platform,
              code: m.checkCode,
              canApprove: m.canApprove,
              keyStore: asKeyStore(m.keyStore),
            });
            break;
          case PairingState.PAIRED:
            offerId.current = "";
            if (m.device) setPairing({ step: "paired", device: m.device });
            void qc.invalidateQueries({ queryKey: devicesKey });
            return;
          case PairingState.EXPIRED:
            offerId.current = "";
            setPairing({ step: "ended", message: "The code expired before a phone paired. Start again to get a new one." });
            return;
          case PairingState.CANCELLED:
            offerId.current = "";
            setPairing({ step: "ended", message: "Pairing was cancelled." });
            return;
        }
      }
    } catch (e) {
      if (ctl.signal.aborted) return;
      setPairing({ step: "ended", message: words(e) });
    }
  }, [data, qc, stop]);

  const confirm = useCallback(async () => {
    if (pairing.step !== "claimed") return;
    setPairing({ ...pairing, step: "confirming" });
    try {
      await data.confirmPairing({ offerId: pairing.offer.offerId, checkCode: pairing.code });
    } catch (e) {
      setPairing({ step: "ended", message: words(e) });
    }
  }, [data, pairing]);

  const cancel = useCallback(async () => {
    const id = offerId.current;
    stop();
    offerId.current = "";
    setPairing({ step: "idle" });
    if (id) await data.cancelPairing({ offerId: id }).catch(() => undefined);
  }, [data, stop]);

  // Closing Settings ends an open pairing: a code nobody watches works for no one.
  useEffect(
    () => () => {
      abort.current?.abort();
      const id = offerId.current;
      if (id) void data.cancelPairing({ offerId: id }).catch(() => undefined);
    },
    [data],
  );

  return { pairing, start, confirm, cancel, reset: () => setPairing({ step: "idle" }) };
}
