// Keep going (DECISIONS 288 to 293): for an agent
// the person switched on, Semper starts its next task when a run ends, up to
// a cap a day, nudges a run that stopped moving, and tells it to go on past a
// question nobody answered. Approvals are never touched. The daemon decides
// every step; this file only says it in words. Pure.
import {
  KeepGoingOff,
  KeepGoingRest,
  KeepGoingStepKind,
  KeepGoingStepState,
  type GetSnapshotResponse,
  type KeepGoing,
  type KeepGoingStep,
} from "../gen/semper/v1/semper_pb";
import type { LightState } from "./lights";
import { toDate } from "./proto";
import { clock } from "./time";

/** The cap until the person sets one, and the most they can set. */
export const KEEP_GOING_CAP = 10;
export const KEEP_GOING_MAX_CAP = 50;

/** The agent's Keep going in the snapshot, if Semper keeps any. */
export function keepGoingOf(snap: GetSnapshotResponse | undefined, botKey: string): KeepGoing | undefined {
  return snap?.keepGoing.find((k) => k.botKey === botKey);
}

/** True when the agent keeps going now. */
export function keepsGoing(k: KeepGoing | undefined): boolean {
  return !!k && k.on && !k.cannot;
}

/** True when the agent shows stuck: no progress after a nudge (DESIGN 8.2: the hollow ring). */
export function isStuck(k: KeepGoing | undefined): boolean {
  return keepsGoing(k) && !!k?.stuckSince;
}

/** The light the Keep going line carries: on and moving, resting, stuck, or off by Semper. */
export function keepGoingLight(k: KeepGoing): LightState {
  if (isStuck(k)) return "missed";
  if (!keepsGoing(k)) return k.off === KeepGoingOff.ERRORS || k.off === KeepGoingOff.CANNOT ? "failed" : "quiet";
  if (k.rest !== KeepGoingRest.UNSPECIFIED) return "quiet";
  return k.step?.state === KeepGoingStepState.SENT ? "working" : "ran";
}

/** What it does, in one or two short lines, shown before it is turned on and while it is on. */
export function keepGoingWhat(k: KeepGoing, name: string): string[] {
  const cap = k.cap || KEEP_GOING_CAP;
  const lines = [
    `When ${name} finishes a run, Semper starts its next task: the first suggested one, or it asks ${name} for some. Up to ${cap} a day, 2 minutes apart.`,
    "If a run stops moving for 30 minutes, Semper nudges it once. Approvals always wait for you.",
  ];
  if (k.route === "pickup") lines.push(`Semper can't start ${name}'s run: the next task waits until ${name} checks Semper again.`);
  return lines;
}

/** Starts so far today, against the cap: "3 of 10 starts today". */
export function startsLine(k: KeepGoing): string {
  const cap = k.cap || KEEP_GOING_CAP;
  return `${k.startsToday} of ${cap} ${cap === 1 ? "start" : "starts"} today`;
}

/** What the next or last step is, in a few words. Untrusted text: the title is the agent's. */
export function stepWords(s: KeepGoingStep | undefined, name: string): string {
  if (!s) return "";
  const what =
    s.kind === KeepGoingStepKind.START
      ? `start "${s.title}"`
      : s.kind === KeepGoingStepKind.SUGGEST
        ? `ask ${name} for tasks`
        : s.kind === KeepGoingStepKind.RETRY
          ? `ask ${name} to try again`
          : "";
  if (!what) return "";
  const due = toDate(s.dueAt);
  switch (s.state) {
    case KeepGoingStepState.PLANNED:
      return due ? `Next: ${what} at ${clock(due)}.` : `Next: ${what}.`;
    case KeepGoingStepState.READY:
      return `Next: ${what} now.`;
    case KeepGoingStepState.SENT:
      return s.kind === KeepGoingStepKind.START ? `Started "${s.title}".` : s.kind === KeepGoingStepKind.SUGGEST ? `Asked ${name} for tasks.` : `Asked ${name} to try again.`;
    default:
      return "";
  }
}

/** Its state in one line: on, resting and why, stuck, or off and why. */
export function keepGoingState(k: KeepGoing, name: string): string {
  if (k.cannot) return k.cannot;
  if (!k.on) {
    switch (k.off) {
      case KeepGoingOff.STOP:
        return `Off: you stopped ${name}.`;
      case KeepGoingOff.STOP_ALL:
        return "Off: Stop all turned it off.";
      case KeepGoingOff.ERRORS:
        return "Paused: 3 starts in a row ended in an error. Turn it on again once it is fixed.";
      case KeepGoingOff.CANNOT:
        return k.offDetail ? `Off: ${k.offDetail}` : "Off: Semper could not send to it.";
      default:
        return "Off";
    }
  }
  if (isStuck(k)) {
    const since = toDate(k.stuckSince);
    return since ? `Stuck since ${clock(since)}: no progress after a nudge. Semper sends nothing more for this run.` : "Stuck: no progress after a nudge.";
  }
  switch (k.rest) {
    case KeepGoingRest.CAP:
      return `Kept going ${k.cap} times today. Starts again tomorrow, or raise the cap.`;
    case KeepGoingRest.NO_TASKS:
      return `Resting: ${name} suggested no tasks. Send it work, or ask it for tasks.`;
    case KeepGoingRest.OWN_WORDS:
      return `Resting: ${name} answered in its own words, with no task Semper can start.`;
    case KeepGoingRest.NO_ANSWER:
      return `Resting: ${name} did not start its next task in 30 minutes.`;
  }
  return `On. ${startsLine(k)}.`;
}

/** The short label on the agent's top bar while it keeps going. */
export function keepGoingBadge(k: KeepGoing | undefined): string {
  if (!keepsGoing(k)) return "Keep going";
  if (isStuck(k)) return "Keep going: stuck";
  if (k?.rest !== KeepGoingRest.UNSPECIFIED) return "Keep going: resting";
  return "Keep going: on";
}

/** Who sent a message Keep going sent, and why: never the person (DECISIONS 288). */
export function sentByKeepGoing(kind: KeepGoingStepKind): string {
  switch (kind) {
    case KeepGoingStepKind.START:
      return "Semper sent this. Keep going: next task";
    case KeepGoingStepKind.SUGGEST:
      return "Semper sent this. Keep going: Suggest tasks";
    case KeepGoingStepKind.RETRY:
      return "Semper sent this. Keep going: try again";
    case KeepGoingStepKind.NUDGE:
      return "Semper sent this. Keep going: no progress";
    case KeepGoingStepKind.UNANSWERED:
      return "Semper sent this. Keep going: no answer yet";
    default:
      return "";
  }
}

/** What Stop and Stop all say about Keep going, when it matters. */
export function stopLine(k: KeepGoing | undefined): string {
  return keepsGoing(k) ? "Stop also turns Keep going off." : "";
}

export function stopAllLine(snap: GetSnapshotResponse | undefined): string {
  const n = snap?.keepGoing.filter((k) => keepsGoing(k)).length ?? 0;
  if (n === 0) return "";
  return n === 1 ? "Stop all also turns Keep going off for the agent that keeps going." : `Stop all also turns Keep going off for the ${n} agents that keep going.`;
}

/** The person's IANA time zone, for the day the cap counts. */
export function personZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}
