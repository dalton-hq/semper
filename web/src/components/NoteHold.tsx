import { useCallback, useEffect, useRef, useState } from "react";
import { usePinNote, type PinNoteInit } from "../lib/data";

interface Held {
  req: PinNoteInit;
  /** Puts the text back where it was typed. */
  restore: () => void;
}

/**
 * A note waits out the same hold as a message before it is pinned (GROUPS
 * 2.6), with Undo and Pin now. Pinning sends nothing to any agent. Leaving
 * the screen during the hold puts the text back and pins nothing.
 */
export function useHeldPin(holdMs: number) {
  const pin = usePinNote();
  const [held, setHeld] = useState<Held | null>(null);
  const heldRef = useRef<Held | null>(null);
  heldRef.current = held;
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const mutate = pin.mutate;

  const go = useCallback(
    (h: Held) => {
      if (timer.current) clearTimeout(timer.current);
      timer.current = undefined;
      heldRef.current = null;
      setHeld(null);
      mutate(h.req, { onError: () => h.restore() });
    },
    [mutate],
  );

  const start = useCallback(
    (req: PinNoteInit, restore: () => void) => {
      pin.reset();
      const h = { req, restore };
      if (holdMs <= 0) {
        go(h);
        return;
      }
      heldRef.current = h;
      setHeld(h);
      timer.current = setTimeout(() => go(h), holdMs);
    },
    [go, holdMs, pin],
  );

  const undo = useCallback(() => {
    if (timer.current) clearTimeout(timer.current);
    timer.current = undefined;
    heldRef.current?.restore();
    heldRef.current = null;
    setHeld(null);
  }, []);

  const pinNow = useCallback(() => {
    if (heldRef.current) go(heldRef.current);
  }, [go]);

  useEffect(
    () => () => {
      if (timer.current) clearTimeout(timer.current);
      heldRef.current?.restore();
    },
    [],
  );

  return { held: held !== null, start, undo, pinNow, pinned: pin.isSuccess, error: pin.error, pending: pin.isPending };
}

/** The line under a box while a note waits, and once it is pinned. */
export function NoteHoldLine({ hold, holdMs }: { hold: ReturnType<typeof useHeldPin>; holdMs: number }) {
  if (hold.held) {
    return (
      <p className="note-hold" role="status">
        Pinning the note in {Math.round(holdMs / 1000)} s. Nothing is sent to any agent.{" "}
        <button type="button" className="text-action" onClick={hold.undo}>
          Undo
        </button>{" "}
        <button type="button" className="text-action" onClick={hold.pinNow}>
          Pin now
        </button>
      </p>
    );
  }
  if (hold.error) {
    return (
      <p className="note-hold" role="alert">
        Semper could not pin the note: {hold.error instanceof Error ? hold.error.message.replace(/^\[[a-z_]+\]\s*/, "") : "try again"}. Your text is back in the box.
      </p>
    );
  }
  if (hold.pinned) {
    return (
      <p className="note-hold" role="status">
        Note pinned. Each agent gets it with your next message to it.
      </p>
    );
  }
  return null;
}
