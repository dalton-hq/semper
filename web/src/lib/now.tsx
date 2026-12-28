// The current time for relative times ("4 s ago"), ticking. Tests pass a fixed time.
import { createContext, useContext, useEffect, useState, type ReactNode } from "react";

const FixedNow = createContext<Date | null>(null);

export function NowProvider({ now, children }: { now?: Date; children: ReactNode }) {
  return <FixedNow.Provider value={now ?? null}>{children}</FixedNow.Provider>;
}

/** Now, updated every few seconds unless a fixed time was given. */
export function useNow(everyMs = 5_000): Date {
  const fixed = useContext(FixedNow);
  const [now, setNow] = useState(() => fixed ?? new Date());
  useEffect(() => {
    if (fixed) return;
    const t = window.setInterval(() => setNow(new Date()), everyMs);
    return () => window.clearInterval(t);
  }, [fixed, everyMs]);
  return fixed ?? now;
}

/** The real time, every quarter second while `active`: for a countdown (the send hold is real time). */
export function useCountdownClock(active: boolean): Date {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    if (!active) return;
    setNow(new Date());
    const t = window.setInterval(() => setNow(new Date()), 250);
    return () => window.clearInterval(t);
  }, [active]);
  return now;
}
