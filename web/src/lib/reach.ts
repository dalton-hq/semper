// Whether a platform's agents can reach Semper (DECISIONS 301), its
// connections told apart, the connection log's lines (299), and when a held
// message was handed over (300). Pure: the words the thread, the sidebar,
// Details and the setup sheet share.
//
// Semper cannot see the platform. It knows when a connection last made a
// call it took, when its own address changed, and whether its own door
// answers. So a past call is said as the past, with its time, and never as
// "connected" or "can reach": after an address change, a call made before it
// proves nothing about now.
import type { ConnectorConnection, ConnectorLogEntry, ConnectorReach } from "../gen/semper/v1/semper_pb";
import type { LightState } from "./lights";
import { toDate } from "./proto";
import { ago, clock, dayClock, dayOffset } from "./time";

/** Who calls Semper for a platform, to start a sentence: "Claude", "ChatGPT", "Your agent's platform". */
export function reachWho(provider: string): string {
  if (provider === "claude-duet") return "Claude";
  if (provider === "openai-dots") return "ChatGPT";
  if (provider === "meta-muse") return "Muse";
  if (provider === "rakazo") return "Rakazo";
  return "Your agent's platform";
}

/** The same, inside a sentence. */
function whoIn(provider: string): string {
  const w = reachWho(provider);
  return w === "Your agent's platform" ? "your agent's platform" : w;
}

/** The line under a held message, the thread's composer and Details say. */
export const WAIT_WORDS = "Your messages wait until it does.";

export interface ReachView {
  light: LightState;
  text: string;
  /** Something Semper knows stops the platform's agents now. */
  blocked: boolean;
  /** Nothing stops them, and the last call is less than a day old. */
  lately?: boolean;
}

const LATELY_MS = 24 * 3_600_000;

/**
 * What Semper knows of whether a platform's agents can reach it: why they
 * cannot, when the platform last made a call, and whether that call was on
 * the old address. Undefined while the feed has not said.
 */
export function reachLine(r: ConnectorReach | undefined, now: Date): ReachView | undefined {
  if (!r) return undefined;
  const who = reachWho(r.provider);
  const last = toDate(r.lastReachedAt);
  const changed = toDate(r.addressChangedAt);
  const asks = r.asksToConnect ? ` ${who} asks to connect: Allow it in your Inbox.` : "";
  switch (r.blocked) {
    case "address_changed":
      return {
        light: "needs",
        blocked: true,
        text: `${who} has not reached Semper since ${last && (!changed || last.getTime() < changed.getTime()) ? dayClock(last, now) : "the address changed"}. ${WAIT_WORDS}${asks || ` Give ${whoIn(r.provider)} Semper's new address.`}`,
      };
    case "no_connection":
      // It never reached Semper, so nothing connects "again" and no message waits.
      if (!last) return { light: "needs", blocked: true, text: `${who} is not connected to Semper yet.${asks || ` Add Semper in ${whoIn(r.provider)}, then Allow it here.`}` };
      return {
        light: "needs",
        blocked: true,
        text: `${who} has no connection to Semper, and last reached it ${dayClock(last, now)}. Your messages wait until it connects again.${asks || ` Add Semper in ${whoIn(r.provider)}, then Allow it here.`}`,
      };
    case "door_closed":
      return {
        light: "failed",
        blocked: true,
        text: `Semper's address does not answer now, so ${whoIn(r.provider)} cannot reach it${last ? `. It last did ${dayClock(last, now)}` : ""}. ${WAIT_WORDS}`,
      };
  }
  if (!last) return { light: "quiet", blocked: false, text: `${who} has not reached Semper yet.${asks}` };
  if (changed && last.getTime() < changed.getTime()) {
    // A connection made since the change, not used yet: the last call was on the old address.
    return { light: "quiet", blocked: false, text: `${who} last reached Semper ${dayClock(last, now)}, before the address changed.${asks}` };
  }
  return { light: "quiet", blocked: false, lately: now.getTime() - last.getTime() < LATELY_MS, text: `${who} last reached Semper ${ago(last, now)}.${asks}` };
}

/** A few words after a platform's name, for the sidebar's label: never "connected". */
export function reachState(r: ConnectorReach | undefined, now: Date): string {
  if (!r) return "reports to Semper";
  const last = toDate(r.lastReachedAt);
  switch (r.blocked) {
    case "address_changed":
      return last ? `not reached Semper since ${dayClock(last, now)}` : "not reached Semper since the address changed";
    case "no_connection":
      return last ? "no connection" : "not connected yet";
    case "door_closed":
      return "Semper's address does not answer";
  }
  return last ? `last reached Semper ${ago(last, now)}` : "not reached Semper yet";
}

/** "today at 15:20", "18:02 yesterday", "Mon 09:10": when, after a verb. */
function when(d: Date, now: Date): string {
  return dayOffset(d, now) === 0 ? `today at ${clock(d)}` : dayClock(d, now);
}

/**
 * One connection's lines in the setup sheet: when it was made, which tells
 * two from the same client apart, when it was last used, and, for one left on
 * the old address, what to do. Revoke stays the person's click.
 */
export function connectionLines(c: ConnectorConnection, provider: string, now: Date): { made: string; used: string; unused?: string } {
  const made = toDate(c.createdAt);
  const used = toDate(c.lastUsedAt);
  const who = reachWho(provider);
  const out: { made: string; used: string; unused?: string } = {
    made: made ? `Connected ${when(made, now)}.` : "",
    used: used ? `Last used ${ago(used, now)}.` : "Not used yet.",
  };
  if (c.unusedSinceChange) {
    out.unused =
      who === "Your agent's platform"
        ? "Not used since the address changed. Your agent's platform may still have its old connector, on the old address: remove it there, then Revoke it here."
        : `Not used since the address changed. ${who}'s old connector still points at the old address: remove it in ${who}, then Revoke it here.`;
  }
  return out;
}

/** One line of the connection log: its time, and the times a refusal repeated. */
export function logWhen(e: ConnectorLogEntry, now: Date): string {
  const at = toDate(e.at);
  const last = toDate(e.lastAt);
  if (!at) return "";
  if (e.count > 1 && last) return `${e.count} times, last ${ago(last, now)}`;
  return ago(at, now);
}

/** A log line's light: what needed or needs the person, what failed, the rest quiet. */
export function logLight(e: ConnectorLogEntry): LightState {
  switch (e.kind) {
    case "request":
      return e.outcome === "waiting" ? "needs" : e.outcome === "allowed" ? "ran" : "quiet";
    case "connected":
      return "ran";
    case "refused":
      return "failed";
    case "address":
    case "unused":
      return "needs";
  }
  return "quiet";
}

/** "Handed over to blog at 09:42.": a held message, once the agent picked it up. */
export function handedLine(agent: string, at: Date, now: Date): string {
  return `Handed over to ${agent} ${dayOffset(at, now) === 0 ? `at ${clock(at)}` : dayClock(at, now)}.`;
}
