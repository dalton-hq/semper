// Not now and Dismiss from the Inbox and the thread's dock (DECISIONS 026).
// Each waits out the Undo window from Settings, like every action
// (DECISIONS 041), then goes to the daemon once. Nothing reaches the daemon
// before then, and nothing ever reaches the provider: both are local.
import { createContext, useCallback, useContext, useEffect, useMemo, useReducer, useRef, useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { ConnectError } from "@connectrpc/connect";
import { durationFromMs, timestampDate } from "@bufbuild/protobuf/wkt";
import type { Interrupt } from "../gen/semper/v1/semper_pb";
import { NOT_NOW_MS, asideReducer, type AsideKind, type LocalAside } from "./aside";
import { queryKeys, useSemper } from "./data";
import { useHold } from "./hold";
import { useLeaving } from "./leaving";
import { thisClient } from "./desktop";

interface SetAsideValue {
  all: readonly LocalAside[];
  /** Holds Not now, Dismiss or Mark as done for the Undo window, then sends it. */
  start: (it: Interrupt, kind: AsideKind) => void;
  undo: (interruptId: string) => void;
  /** Snoozed asks you brought back into the thread's dock in this tab. */
  revealed: ReadonlySet<string>;
  reveal: (interruptId: string) => void;
}

const SetAsideContext = createContext<SetAsideValue | null>(null);

function reason(e: unknown): string {
  if (e instanceof ConnectError) return e.rawMessage;
  if (e instanceof Error) return e.message;
  return "";
}

interface Props {
  children: ReactNode;
  clock?: () => Date;
  /** The Undo window; Settings decides when unset. */
  holdMs?: number;
}

export function SetAsideProvider({ children, clock = () => new Date(), holdMs: fixedHold }: Props) {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  const storedHold = useHold();
  const holdMs = fixedHold ?? storedHold;
  const [all, dispatch] = useReducer(asideReducer, []);
  const current = useRef(all);
  current.current = all;
  const timers = useRef(new Map<string, ReturnType<typeof setTimeout>>());
  const [revealed, setRevealed] = useState<ReadonlySet<string>>(new Set());

  const send = useCallback(
    async (a: LocalAside) => {
      try {
        const res =
          a.kind === "snooze"
            ? await data.snoozeInterrupt({ interruptId: a.interruptId, duration: durationFromMs(NOT_NOW_MS), client: thisClient() })
            : await data.dismissInterrupt({ interruptId: a.interruptId, markDutyMet: a.kind === "done", client: thisClient() });
        const until = res.interrupt?.snoozedUntil ? timestampDate(res.interrupt.snoozedUntil) : undefined;
        dispatch({ type: "sent", interruptId: a.interruptId, at: clock(), until });
      } catch (e) {
        dispatch({ type: "failed", interruptId: a.interruptId, at: clock(), error: reason(e) });
      } finally {
        void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }, { cancelRefetch: true });
      }
    },
    [clock, data, queryClient],
  );

  const release = useCallback(
    (interruptId: string) => {
      const t = timers.current.get(interruptId);
      if (t) clearTimeout(t);
      timers.current.delete(interruptId);
      const a = current.current.find((x) => x.interruptId === interruptId && x.phase === "holding");
      if (!a) return;
      const at = clock();
      current.current = current.current.map((x) => (x === a ? { ...x, phase: "sending" as const, sendAt: undefined, at } : x));
      dispatch({ type: "release", interruptId, at });
      void send(a);
    },
    [clock, send],
  );

  const start = useCallback(
    (it: Interrupt, kind: AsideKind) => {
      const at = clock();
      const a: LocalAside = {
        interruptId: it.id,
        botKey: it.botKey,
        kind,
        isAsk: it.ask !== undefined,
        phase: holdMs > 0 ? "holding" : "sending",
        at,
        sendAt: holdMs > 0 ? new Date(at.getTime() + holdMs) : undefined,
        error: "",
      };
      const old = timers.current.get(it.id);
      if (old) clearTimeout(old);
      current.current = [...current.current.filter((x) => x.interruptId !== it.id), a];
      dispatch({ type: "start", aside: a });
      setRevealed((r) => {
        if (!r.has(it.id)) return r;
        const next = new Set(r);
        next.delete(it.id);
        return next;
      });
      if (holdMs > 0) timers.current.set(it.id, setTimeout(() => release(it.id), holdMs));
      else void send(a);
    },
    [clock, holdMs, release, send],
  );

  const undo = useCallback((interruptId: string) => {
    const t = timers.current.get(interruptId);
    if (t) clearTimeout(t);
    timers.current.delete(interruptId);
    current.current = current.current.filter((x) => !(x.interruptId === interruptId && x.phase === "holding"));
    dispatch({ type: "undo", interruptId });
  }, []);

  const reveal = useCallback((interruptId: string) => setRevealed((r) => new Set(r).add(interruptId)), []);

  useLeaving(() => {
    for (const a of current.current) if (a.phase === "holding") release(a.interruptId);
  });

  // Taken apart without leaving the page, it sends nothing it still holds.
  useEffect(() => {
    const pending = timers.current;
    return () => {
      for (const t of pending.values()) clearTimeout(t);
      pending.clear();
    };
  }, []);

  const value = useMemo(() => ({ all, start, undo, revealed, reveal }), [all, start, undo, revealed, reveal]);
  return <SetAsideContext.Provider value={value}>{children}</SetAsideContext.Provider>;
}

export function useSetAside(): SetAsideValue {
  const v = useContext(SetAsideContext);
  if (!v) throw new Error("useSetAside must be used inside SetAsideProvider");
  return v;
}

/** What you set aside on this item in this tab, if anything. */
export function useLocalAside(interruptId: string | undefined): LocalAside | undefined {
  const { all } = useSetAside();
  return interruptId ? all.find((a) => a.interruptId === interruptId) : undefined;
}
