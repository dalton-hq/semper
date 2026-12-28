import type { KeyboardEvent } from "react";
import type { Interrupt } from "../gen/semper/v1/semper_pb";
import { ASIDE_KEYS, ASIDE_WORDS, asideActions, asideDoneLine, asideForKey, asideHoldLine, asideHoldSpoken, type LocalAside } from "../lib/aside";
import { useCountdownClock, useNow } from "../lib/now";
import { useSetAside } from "../lib/setaside";
import { LightShape } from "./Light";

const TITLES = {
  snooze: "Hide it for 1 hour. Nothing goes to the agent.",
  dismiss: "Clear it in Semper. Nothing goes to the agent.",
  done: "Count this deadline as met.",
} as const;

/** Not now, Dismiss and, on a missed deadline, Mark as done: small text actions. */
export function AsideButtons({ it }: { it: Interrupt }) {
  const { start } = useSetAside();
  return (
    <>
      {asideActions(it).map((kind) => (
        <button key={kind} type="button" className="text-action" aria-keyshortcuts={ASIDE_KEYS[kind]} title={TITLES[kind]} onClick={() => start(it, kind)}>
          {ASIDE_WORDS[kind]}
        </button>
      ))}
    </>
  );
}

function typing(target: EventTarget | null): boolean {
  return target instanceof HTMLElement && target.closest("input, textarea, select, [contenteditable]:not([contenteditable='false'])") !== null;
}

/** S, X and M on a focused item. Returns true when it took the key. */
export function useAsideKeys(it: Interrupt | undefined): (e: KeyboardEvent<HTMLElement>) => boolean {
  const { start } = useSetAside();
  return (e) => {
    if (!it || e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || e.repeat || typing(e.target)) return false;
    const kind = asideForKey(e.key, it);
    if (!kind) return false;
    e.preventDefault();
    e.stopPropagation();
    start(it, kind);
    return true;
  };
}

const SENDING: Record<LocalAside["kind"], string> = { snooze: "Setting it aside", dismiss: "Dismissing", done: "Marking as done" };

/** While it holds: the countdown with Undo. While it goes: a working light. If it failed: why. */
export function AsideStatus({ a, provider }: { a: LocalAside; provider: string }) {
  const { undo } = useSetAside();
  const now = useCountdownClock(a.phase === "holding");
  if (a.phase === "holding") {
    return (
      <p className="ask-line">
        <span aria-hidden="true">{asideHoldLine(a, now)}</span>
        <span className="sr-only" role="status">
          {asideHoldSpoken(a)}
        </span>
        <button type="button" className="text-action text-action-strong" onClick={() => undo(a.interruptId)}>
          Undo
        </button>
      </p>
    );
  }
  if (a.phase === "sending") {
    return (
      <p className="ask-line">
        <span className="light-slot">
          <LightShape state="working" />
        </span>
        {SENDING[a.kind]}
      </p>
    );
  }
  return (
    <p className={a.phase === "failed" ? "ask-note" : "ask-done"} role={a.phase === "failed" ? "alert" : "status"}>
      {a.phase === "sent" ? (
        <span className="light-slot">
          <LightShape state="ran" />
        </span>
      ) : null}
      <span>{asideDoneLine(a, now, provider)}</span>
    </p>
  );
}

/** One line for an item you set aside, after it left the list. */
export function AsideDoneLine({ a, provider }: { a: LocalAside; provider: string }) {
  const now = useNow();
  return (
    <p className="ask-done" role="status">
      <span className="light-slot">
        <LightShape state="ran" />
      </span>
      <span>{asideDoneLine(a, now, provider)}</span>
    </p>
  );
}

/** True while the item shows its set-aside status instead of its actions. */
export function asideBusy(a: LocalAside | undefined): boolean {
  return a !== undefined && (a.phase === "holding" || a.phase === "sending");
}
