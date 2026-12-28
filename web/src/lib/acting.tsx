// Holds each verb (Stop, a rating, Run now, Pause or Resume on a routine, the
// receipt skill's install) for the Undo window, then sends it once and
// follows its action.* events. Lives above the routes, like answers: a held Stop survives
// leaving the thread. The pure part is lib/verbs.ts.
import { createContext, useCallback, useContext, useEffect, useMemo, useReducer, useRef, type ReactNode } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import type { ActionStatus, Verb } from "../gen/semper/v1/semper_pb";
import { useHold } from "./hold";
import { useLeaving } from "./leaving";
import { verbFor, verbsReducer, type LocalVerb, type VerbWords } from "./verbs";

/** One verb's call: it gets the request id and answers with the daemon's status, if any. */
export type VerbCall = (clientRequestId: string) => Promise<ActionStatus | undefined>;

interface ActingValue {
  all: readonly LocalVerb[];
  /**
   * Holds the verb for the Undo window, then calls it once. `after` runs when
   * the call returned; `words` are its own lines (lib/verbs.ts).
   */
  start: (key: string, verb: Verb, doing: string, call: VerbCall, after?: () => void, words?: VerbWords) => void;
  undo: (key: string) => void;
  /** Sends a held verb now. */
  sendNow: (key: string) => void;
  /** Forgets a settled verb, so its line goes away. */
  clear: (key: string) => void;
  /** An action.* event. */
  applyAction: (status: ActionStatus) => void;
  /** The Undo window now, in ms; 0 is Off. For a held action that is not one verb, like Stop all. */
  holdMs: number;
}

const ActingContext = createContext<ActingValue | null>(null);

// The daemon answered and refused: nothing was recorded.
const REFUSED = new Set([Code.InvalidArgument, Code.FailedPrecondition, Code.NotFound, Code.PermissionDenied, Code.Unimplemented, Code.AlreadyExists]);

interface Props {
  children: ReactNode;
  newId?: () => string;
  clock?: () => Date;
  /** The Undo window; Settings decides when unset. */
  holdMs?: number;
}

export function ActingProvider({ children, newId = () => crypto.randomUUID(), clock = () => new Date(), holdMs: fixedHold }: Props) {
  const storedHold = useHold();
  const holdMs = fixedHold ?? storedHold;
  const [all, dispatch] = useReducer(verbsReducer, []);
  const timers = useRef(new Map<string, ReturnType<typeof setTimeout>>());
  const calls = useRef(new Map<string, { call: VerbCall; after?: () => void; id: string }>());

  const fire = useCallback(
    (key: string) => {
      const t = timers.current.get(key);
      if (t) clearTimeout(t);
      timers.current.delete(key);
      const c = calls.current.get(key);
      calls.current.delete(key);
      if (!c) return;
      dispatch({ type: "release", key, at: clock() });
      c.call(c.id)
        .then((status) => {
          if (status) dispatch({ type: "status", status: { ...status, clientRequestId: c.id }, at: clock() });
        })
        .catch((e: unknown) => {
          const refused = e instanceof ConnectError && REFUSED.has(e.code);
          const error = e instanceof ConnectError ? e.rawMessage : e instanceof Error ? e.message : "";
          dispatch({ type: "failed", key, error, definite: refused, at: clock() });
        })
        .finally(() => c.after?.());
    },
    [clock],
  );

  const start = useCallback(
    (key: string, verb: Verb, doing: string, call: VerbCall, after?: () => void, words?: VerbWords) => {
      const at = clock();
      const id = newId();
      const old = timers.current.get(key);
      if (old) clearTimeout(old);
      calls.current.set(key, { call, after, id });
      dispatch({
        type: "start",
        verb: {
          key,
          verb,
          doing,
          clientRequestId: id,
          phase: "holding",
          at,
          sendAt: holdMs > 0 ? new Date(at.getTime() + holdMs) : undefined,
          error: "",
          note: "",
          words,
        },
      });
      if (holdMs > 0) timers.current.set(key, setTimeout(() => fire(key), holdMs));
      else fire(key);
    },
    [clock, fire, holdMs, newId],
  );

  const undo = useCallback((key: string) => {
    const t = timers.current.get(key);
    if (t) clearTimeout(t);
    timers.current.delete(key);
    calls.current.delete(key);
    dispatch({ type: "undo", key });
  }, []);

  const clear = useCallback((key: string) => dispatch({ type: "clear", key }), []);
  const applyAction = useCallback((status: ActionStatus) => dispatch({ type: "status", status, at: clock() }), [clock]);

  useLeaving(() => {
    for (const key of [...timers.current.keys()]) fire(key);
  });

  // Taken apart without leaving the page, it sends nothing it still holds.
  useEffect(() => {
    const pending = timers.current;
    return () => {
      for (const t of pending.values()) clearTimeout(t);
      pending.clear();
    };
  }, []);

  const value = useMemo(() => ({ all, start, undo, sendNow: fire, clear, applyAction, holdMs }), [all, start, undo, fire, clear, applyAction, holdMs]);
  return <ActingContext.Provider value={value}>{children}</ActingContext.Provider>;
}

export function useActing(): ActingValue {
  const v = useContext(ActingContext);
  if (!v) throw new Error("useActing must be used inside ActingProvider");
  return v;
}

/** The verb about one thing, if any. */
export function useVerb(key: string): LocalVerb | undefined {
  return verbFor(useActing().all, key);
}
