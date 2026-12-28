// Keep going (DECISIONS 288 to 293): the per-agent switch, in the agent's
// Details and on its top bar. Off until the person turns it on; turning it on
// shows the daily cap and what it does, and waits for a click. Turning it off
// is one click. A state is a light (DESIGN 8.2); the switch itself is a
// setting, so it carries words, not a light.
import { useEffect, useId, useState } from "react";
import { ConnectError } from "@connectrpc/connect";
import type { Bot } from "../gen/semper/v1/semper_pb";
import { useSetKeepGoing, useSnapshot } from "../lib/data";
import {
  KEEP_GOING_CAP,
  KEEP_GOING_MAX_CAP,
  keepGoingBadge,
  keepGoingLight,
  keepGoingOf,
  keepGoingState,
  keepGoingWhat,
  keepsGoing,
  personZone,
  stepWords,
} from "../lib/keepGoing";
import { LightShape } from "./Light";

function why(err: unknown): string {
  return err ? ConnectError.from(err).rawMessage : "";
}

/** The cap as typed, or undefined when it is not a whole number from 1 to 50. */
function capOf(text: string): number | undefined {
  const n = Number(text);
  return Number.isInteger(n) && n >= 1 && n <= KEEP_GOING_MAX_CAP ? n : undefined;
}

interface SectionProps {
  bot: Bot;
  /** Bumped by the top bar's Keep going: open the turn-on step. */
  ask?: number;
}

/** Keep going in the agent's Details: its state with a light, what it does, the cap, on and off. */
export function KeepGoingSection({ bot, ask = 0 }: SectionProps) {
  const snap = useSnapshot();
  const set = useSetKeepGoing();
  const capId = useId();
  const k = keepGoingOf(snap.data, bot.botKey);
  const [asking, setAsking] = useState<"on" | "cap" | undefined>(undefined);
  const [cap, setCap] = useState("");
  useEffect(() => {
    if (ask > 0 && k && !keepsGoing(k) && !k.cannot) {
      setCap(String(k.cap || KEEP_GOING_CAP));
      setAsking("on");
    }
  }, [ask]); // only a new ask opens it, not a change in the row
  if (!k || bot.isGroup || bot.gone) return null;
  const on = keepsGoing(k);
  const light = keepGoingLight(k);
  const next = on ? stepWords(k.step, bot.name) : "";
  const typed = capOf(cap);
  const open = (what: "on" | "cap") => {
    setCap(String(k.cap || KEEP_GOING_CAP));
    setAsking(what);
    set.reset();
  };
  const save = (turnOn: boolean) => {
    if (typed === undefined) return;
    set.mutate({ botKey: bot.botKey, on: turnOn, cap: typed, timeZone: personZone() }, { onSuccess: () => setAsking(undefined) });
  };
  return (
    <section className="about-section" aria-label="Keep going">
      <h3>Keep going</h3>
      <div className="routine">
        <p className="routine-state">
          <span className="light-slot">
            <LightShape state={light} />
          </span>
          {keepGoingState(k, bot.name)}
        </p>
        {next ? <p className="routine-when">{next}</p> : null}
        {on || asking === "on"
          ? keepGoingWhat(k, bot.name).map((line) => (
              <p key={line} className="routine-desc">
                {line}
              </p>
            ))
          : null}
        {set.isError ? (
          <p className="field-error" role="alert">
            {why(set.error)}
          </p>
        ) : null}
        {k.cannot ? null : asking ? (
          <div className="deadline-confirm">
            <div className="field">
              <label htmlFor={capId}>Starts a day, at most</label>
              <input id={capId} className="input num" type="number" inputMode="numeric" min={1} max={KEEP_GOING_MAX_CAP} value={cap} onChange={(e) => setCap(e.target.value)} />
              {typed === undefined ? <p className="field-error">Pick a number from 1 to {KEEP_GOING_MAX_CAP}.</p> : <p className="field-note">Counted on your day, from midnight.</p>}
            </div>
            <div className="deadline-actions">
              <button type="button" className="button" disabled={set.isPending || typed === undefined} onClick={() => save(asking === "on" || on)}>
                {asking === "on" ? "Turn it on" : "Save"}
              </button>
              <button type="button" className="button button-quiet" onClick={() => setAsking(undefined)}>
                Cancel
              </button>
            </div>
          </div>
        ) : (
          <div className="deadline-actions">
            {on ? (
              <>
                <button type="button" className="button button-quiet" disabled={set.isPending} onClick={() => set.mutate({ botKey: bot.botKey, on: false })}>
                  Turn off
                </button>
                <button type="button" className="button button-quiet" onClick={() => open("cap")}>
                  Change the cap
                </button>
              </>
            ) : (
              <button type="button" className="button button-quiet" onClick={() => open("on")}>
                Turn on
              </button>
            )}
          </div>
        )}
      </div>
    </section>
  );
}

interface TopbarProps {
  bot: Bot;
  /** Opens Details at Keep going, to turn it on there. */
  onAsk: () => void;
}

/** Keep going on the agent's top bar: off, it opens the turn-on step in Details; on, one click turns it off. */
export function TopbarKeepGoing({ bot, onAsk }: TopbarProps) {
  const snap = useSnapshot();
  const set = useSetKeepGoing();
  const k = keepGoingOf(snap.data, bot.botKey);
  if (!k || k.cannot || bot.isGroup || bot.gone) return null;
  const on = keepsGoing(k);
  return (
    <button
      type="button"
      className="button button-quiet topbar-keep-going"
      aria-pressed={on}
      title={on ? `Turn Keep going off for ${bot.name}` : `Keep ${bot.name} going: Semper starts its next task when a run ends`}
      disabled={set.isPending}
      onClick={() => (on ? set.mutate({ botKey: bot.botKey, on: false }) : onAsk())}
    >
      {keepGoingBadge(k)}
    </button>
  );
}
