// What you sent goes out when you leave (DECISIONS 356). An action waits a few
// seconds with Undo in the page (DECISIONS 041), and a page that goes away
// takes its timers along: closed, reloaded, or on a phone in the background,
// where a page stops. Leaving is not Undo, so what waits goes at once.
import { useEffect, useRef } from "react";

let leaving = false;

/** A browser refuses a call that outlives its page over 64 KB, all such calls together. */
const MOST_BYTES = 60_000;

/** A phone stops a page in the background; a computer lets it go on. */
function stopsInBackground(): boolean {
  return window.matchMedia?.("(hover: none) and (pointer: coarse)").matches ?? false;
}

/** Calls go when the page goes away, to send what still waits. Returns how to stop. */
export function onLeaving(go: () => void): () => void {
  const away = () => {
    leaving = true;
    go();
  };
  const back = () => {
    leaving = false;
  };
  const turned = () => {
    if (document.visibilityState !== "hidden") back();
    else if (stopsInBackground()) away();
  };
  window.addEventListener("pagehide", away);
  window.addEventListener("pageshow", back);
  document.addEventListener("visibilitychange", turned);
  return () => {
    window.removeEventListener("pagehide", away);
    window.removeEventListener("pageshow", back);
    document.removeEventListener("visibilitychange", turned);
  };
}

/** onLeaving for as long as a component is there. */
export function useLeaving(go: () => void): void {
  const latest = useRef(go);
  latest.current = go;
  useEffect(() => onLeaving(() => latest.current()), []);
}

function bytes(body: RequestInit["body"]): number {
  if (typeof body === "string") return new Blob([body]).size;
  if (body instanceof Uint8Array) return body.byteLength;
  return body ? Infinity : 0;
}

/** fetch for the calls to Semper: a call made while the page goes away outlives it. A stream never does. */
export const leavingFetch: typeof fetch = (input, init) => {
  const stream = new Headers(init?.headers).get("Content-Type")?.startsWith("application/connect+") ?? false;
  if (!leaving || stream || bytes(init?.body) > MOST_BYTES) return fetch(input, init);
  return fetch(input, { ...init, keepalive: true });
};
