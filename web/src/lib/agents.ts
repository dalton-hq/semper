// Agents: the light, the state in words, the deadline record, reporting back.
import {
  BotHealth,
  DutyWindowState,
  RunSource,
  type Bot,
  type Duty,
  type Run,
} from "../gen/semper/v1/semper_pb";
import type { LightState } from "./lights";
import { providerName } from "./proto";
import { isOpen, runLight, waitsForAgent } from "./runs";

/**
 * An agent whose platform Semper does not read now (DECISIONS 321):
 * disconnected here, or stopped until you act. What it last did is history:
 * it is not working, asks nothing of you, and cannot get messages.
 */
export function isAway(bot: Bot): boolean {
  return bot.health === BotHealth.NOT_CONNECTED && !bot.gone;
}

/** "Semper is not connected to Grok Bot": why an away agent is out of reach. */
export function awayWords(bot: Pick<Bot, "provider">): string {
  return `Semper is not connected to ${providerName(bot.provider)}`;
}

/** Under an agent that has not taken what you sent it (DECISIONS 328). */
export const WORDS_WAIT = "Your words wait until it checks in.";

/** The light for an agent: its health, or its last run's light when idle. */
export function agentLight(bot: Bot, lastRun?: Run): LightState {
  switch (bot.health) {
    case BotHealth.NEEDS_YOU:
      return "needs";
    case BotHealth.MISSED:
      return "missed";
    case BotHealth.WORKING:
      return "working";
    case BotHealth.IDLE:
      return lastRun ? runLight(lastRun) : "quiet";
    default:
      return "quiet";
  }
}

/**
 * An agent Stop all lists, as the daemon's review does (DECISIONS 204, 270):
 * running, at work, or in the middle of a run whatever its light, so one whose
 * question waits mid-run counts too. Never a group or an agent gone.
 */
export function workingNow(bot: Bot): boolean {
  return !bot.isGroup && !bot.gone && (bot.running || bot.openRunId !== "" || bot.health === BotHealth.WORKING);
}

/** Words for the light when the visible note is a time. */
export function agentLightWords(bot: Bot, lastRun?: Run): string {
  switch (bot.health) {
    case BotHealth.NEEDS_YOU:
      return "needs you";
    case BotHealth.MISSED:
      return "missed a deadline";
    case BotHealth.WORKING:
      return "working";
    case BotHealth.DEGRADED:
      return "Semper cannot read it";
    case BotHealth.NOT_CONNECTED:
      return awayWords(bot);
  }
  if (!lastRun) return "has not run yet";
  if (waitsForAgent(lastRun)) return "has not taken your words yet";
  switch (runLight(lastRun)) {
    case "failed":
      return "last run failed";
    case "quiet":
      return "last run ended without a report";
    default:
      return "last run reported back";
  }
}

/** The state in words on the agent screen. */
export function agentStateWords(bot: Bot, lastRun: Run | undefined): string {
  switch (bot.health) {
    case BotHealth.NEEDS_YOU:
      return bot.openInterrupts > 1 ? `${bot.openInterrupts} things need you` : "needs you";
    case BotHealth.MISSED:
      return "missed a deadline";
    case BotHealth.WORKING:
      return "working now";
    case BotHealth.DEGRADED:
      return "Semper cannot read it right now";
    case BotHealth.NOT_CONNECTED:
      return "not connected";
    default:
      // The line under the name says when it last ran (lib/sidebar.ts agentNow).
      return lastRun ? "idle" : "has not run yet";
  }
}

/** Met and waived windows count as on time, out of the windows that were decided. */
export function deadlineRecord(duties: readonly Duty[]): { onTime: number; total: number } {
  let onTime = 0;
  let total = 0;
  for (const d of duties) {
    for (const w of d.recentWindows) {
      if (w.state === DutyWindowState.MET || w.state === DutyWindowState.WAIVED) {
        onTime += 1;
        total += 1;
      } else if (w.state === DutyWindowState.MISSED) {
        total += 1;
      }
    }
  }
  return { onTime, total };
}

/**
 * How often it reports back: "17 of its last 20 runs", from the closed runs
 * given, newest first. Without closed runs at hand, the daemon's 30 day share
 * (Bot.receipt_compliance, -1 for none): "80% of its runs in the last 30 days".
 */
export function reportRecord(runs: readonly Run[], compliance: number): string {
  const closed = runs.filter((r) => !isOpen(r)).slice(0, 20);
  if (closed.length === 0) {
    return compliance < 0 ? "No finished run yet" : `${Math.round(compliance * 100)}% of its runs in the last 30 days`;
  }
  const withReport = closed.filter((r) => r.source === RunSource.RECEIPT).length;
  return `${withReport} of its last ${closed.length} ${closed.length === 1 ? "run" : "runs"}`;
}
