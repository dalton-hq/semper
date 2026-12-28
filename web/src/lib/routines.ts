// Routines in an agent's Details (DECISIONS 086, 087, 089, 101): what runs it
// on its own, in words and lights. One shape for every provider: a Hermes
// routine, a Claude scheduled deployment, a Claude Desktop local task, a
// Hermes cron job. Run
// now, Pause and Resume are verbs held for the Undo window by lib/acting.tsx;
// the lines here say what each one asked. Pure.
import { RoutineAction, RoutineRunState, RoutineState, RunTrigger, type Routine, type RoutineRun } from "../gen/semper/v1/semper_pb";
import type { LightState } from "./lights";
import { providerName, toDate } from "./proto";
import { scheduleInWords, startsAt } from "./schedule";
import { runWhen } from "./runs";
import type { VerbWords } from "./verbs";

/** "Every day at 02:00 (UTC)", the provider's note, or that there is none. */
export function routineSchedule(r: Routine): string {
  if (r.schedule) {
    const words = startsAt(scheduleInWords(r.schedule));
    return r.timeZone ? `${words} (${r.timeZone})` : words;
  }
  return r.scheduleNote || "No schedule Semper can read";
}

/** A routine's light: on is a streak, paused is hollow, paused by an error is broken. */
export function routineLight(r: Routine): LightState {
  if (r.state === RoutineState.PAUSED) return r.pausedReason ? "failed" : "quiet";
  if (r.state === RoutineState.ACTIVE) return "ran";
  return "quiet";
}

/** "On", "Paused", or who keeps the answer when Semper cannot tell. */
export function routineStateWords(r: Routine, provider: string): string {
  switch (r.state) {
    case RoutineState.ACTIVE:
      return "On";
    case RoutineState.PAUSED:
      return "Paused";
    default:
      return provider === "claude-desktop" ? "On or off in Claude Desktop" : `${providerName(provider)} does not say if it is on`;
  }
}

export function routineRunLight(run: RoutineRun): LightState {
  if (run.state === RoutineRunState.FAILED) return "failed";
  if (run.state === RoutineRunState.STARTED) return "ran";
  return "quiet";
}

/**
 * "On schedule, Today 07:00", "Started by hand, Yesterday 02:00. Could not
 * start: …". A Hermes job's run started and then failed, so it says "Failed".
 * So does one with a run of its own, whose thread says why.
 */
export function routineRunWords(run: RoutineRun, now: Date, provider = "claude"): string {
  const at = toDate(run.at);
  const when = at ? runWhen(at, now) : "";
  const who = run.trigger === RunTrigger.SCHEDULE ? "On schedule" : run.trigger === RunTrigger.USER ? "Started by hand" : "";
  let line = [who, when].filter(Boolean).join(", ");
  const failed = provider === "hermes" ? "Failed" : "Could not start";
  if (run.state === RoutineRunState.FAILED && run.runId && !run.error) line += ". Failed";
  else if (run.state === RoutineRunState.FAILED) line += `. ${failed}: ${run.error || `${providerName(provider)} did not say why`}`;
  return line;
}

/**
 * What to say when a routine lists no runs: when it last ran, for a provider
 * that says only that, else how far back Semper looked.
 */
export function routineNoRuns(r: Routine, provider: string, now: Date, clock: (d: Date, now: Date) => string): string {
  const last = toDate(r.lastRunAt);
  if (last) return `Last ran ${clock(last, now)}`;
  if (provider === "claude") return "No runs in the last 7 days.";
  if (provider === "claude-desktop") return "No runs found in the last 30 days.";
  if (provider === "hermes") return "Hermes has not run it yet.";
  return "";
}

export function actionLabel(a: RoutineAction): string {
  switch (a) {
    case RoutineAction.RUN_NOW:
      return "Run now";
    case RoutineAction.PAUSE:
      return "Pause";
    case RoutineAction.RESUME:
      return "Resume";
    default:
      return "";
  }
}

/** The link to where a routine is managed, by provider. */
export function openLabel(provider: string): string {
  if (provider === "claude") return "Open in Claude Console";
  if (provider === "claude-desktop") return "How Claude Desktop runs it";
  return "Open its app";
}

/** The acting key for a routine: one action at a time per routine. */
export function routineVerbKey(botKey: string, routineId: string): string {
  return `routine:${botKey}:${routineId}`;
}

/** The hold line's start: "Running Nightly build", "Pausing Morning sweep". */
export function routineDoing(a: RoutineAction, name: string): string {
  switch (a) {
    case RoutineAction.PAUSE:
      return `Pausing ${name}`;
    case RoutineAction.RESUME:
      return `Resuming ${name}`;
    default:
      return `Running ${name}`;
  }
}

/**
 * The lines for an action once it went. They never claim an effect Semper
 * did not see: "Asked Hermes to run Daily digest."
 */
export function routineWords(a: RoutineAction, name: string, provider: string): VerbWords {
  const app = providerName(provider);
  switch (a) {
    case RoutineAction.PAUSE:
      return { sent: `Asked ${app} to pause ${name}.`, refused: "Not paused" };
    case RoutineAction.RESUME:
      return { sent: `Asked ${app} to resume ${name}.`, refused: "Not resumed" };
    default:
      return { sent: `Asked ${app} to run ${name}.`, refused: "Not run", took: "The run shows here once Semper reads it." };
  }
}
