// Updates (DECISIONS 149): what changed in the tools Semper connects to and in
// each agent's setup, in words. Information, never an ask: no needs-you hue,
// no light of their own. A tool's health keeps its own light. Pure: the
// screens pass the update, the names Semper knows and the time.
import { create } from "@bufbuild/protobuf";
import { ProviderHealth, RoutineSchema, UpdateKind, type Bot, type ProviderStatus, type Update } from "../gen/semper/v1/semper_pb";
import { platformFor, providerProblem } from "./connections";
import type { LightState } from "./lights";
import { SEMPER_PROVIDER } from "./bots";
import { providerName, toDate } from "./proto";
import { routineSchedule } from "./routines";
import { ago, dayClock, dayWords } from "./time";

/** What a row says: one sentence, and the value before or the full text when it helps. */
export interface UpdateWords {
  text: string;
  /** A second, quieter line: what it was, or the new text in full. */
  detail?: string;
}

/** "CRON_TZ=Europe/Paris 0 9 * * *", "0 9 * * *" or the provider's words, as the routine's Details says it. */
export function scheduleWords(value: string): string {
  const m = /^(?:CRON_TZ=(\S+)\s+)?([\d*/,?-]+(?:\s+[\w*/,?#-]+){4})$/.exec(value.trim());
  if (!m) return value;
  return routineSchedule(create(RoutineSchema, { schedule: m[2], timeZone: m[1] ?? "" }));
}

/** "Every day at 09:00" reads "every day at 09:00" inside a sentence; a day's name keeps its capital. */
function lower(s: string): string {
  return s.startsWith("Every ") ? `every ${s.slice(6)}` : s;
}

/** "blog", "blog and social", "blog, social and ops". */
export function namesList(names: readonly string[]): string {
  if (names.length <= 1) return names[0] ?? "";
  return `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
}

/** Compares two versions by their numbers: below 0 when a is older. */
export function compareVersions(a: string, b: string): number {
  const pa = a.split(/[.-]/).map((x) => Number.parseInt(x, 10));
  const pb = b.split(/[.-]/).map((x) => Number.parseInt(x, 10));
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    const x = pa[i] ?? 0;
    const y = pb[i] ?? 0;
    if (Number.isNaN(x) || Number.isNaN(y)) return a.localeCompare(b);
    if (x !== y) return x - y;
  }
  return 0;
}

/** A tool's own update: "Hermes updated to 0.21.1." with what it was. */
export function versionWords(u: Pick<Update, "provider" | "from" | "to">): UpdateWords {
  const name = providerName(u.provider);
  if (!u.from) return { text: `${name} ${u.to}.` };
  if (compareVersions(u.to, u.from) < 0) return { text: `${name} went back to ${u.to}.`, detail: `It was ${u.from}.` };
  return { text: `${name} updated to ${u.to}.`, detail: `It was ${u.from}.` };
}

/**
 * What an agent's update says, after its name. `nameOf` names an agent by its
 * key (a group's members); unknown keys show their id.
 */
export function agentUpdateWords(u: Update, nameOf: (botKey: string) => string): UpdateWords {
  const app = providerName(u.provider);
  const routine = u.subject || "A routine";
  switch (u.kind) {
    case UpdateKind.ADDED:
      return { text: `New in ${app}.` };
    case UpdateKind.RENAMED:
      return { text: `Renamed from ${u.from}.` };
    case UpdateKind.TITLE:
      return u.to ? { text: `Its title is now "${u.to}".`, detail: u.from ? `It was "${u.from}".` : undefined } : { text: "Its title was removed." };
    case UpdateKind.DESCRIPTION:
      if (!u.to) return { text: "Its description was removed.", detail: u.from ? `It was: ${u.from}` : undefined };
      return { text: "Its description changed.", detail: u.to };
    case UpdateKind.LOOK:
      return { text: `Has a new look in ${app}.` };
    case UpdateKind.HIDDEN:
      return { text: `Hidden in ${app}. Semper still reads it.` };
    case UpdateKind.SHOWN:
      return { text: `Shown again in ${app}.` };
    case UpdateKind.MEMBERS: {
      const joined = u.addedBotKeys.map(nameOf);
      const left = u.removedBotKeys.map(nameOf);
      const parts = [
        joined.length > 0 ? `${namesList(joined)} joined.` : "",
        left.length > 0 ? `${namesList(left)} left.` : "",
      ].filter(Boolean);
      return { text: parts.join(" ") || "Its members changed." };
    }
    case UpdateKind.GONE:
      return { text: u.provider === SEMPER_PROVIDER ? "Archived." : `Removed from ${app}.` };
    case UpdateKind.BACK:
      return { text: u.provider === SEMPER_PROVIDER ? "Taken back." : `Back in ${app}.` };
    case UpdateKind.ROUTINE_ADDED:
      return { text: `New routine: ${routine}.`, detail: u.to ? `${scheduleWords(u.to)}.` : undefined };
    case UpdateKind.ROUTINE_REMOVED:
      return { text: `Routine removed: ${routine}.` };
    case UpdateKind.ROUTINE_RENAMED:
      return { text: `Routine ${u.from} is now ${u.to}.` };
    case UpdateKind.ROUTINE_PAUSED:
      return { text: `${routine} was turned off.` };
    case UpdateKind.ROUTINE_RESUMED:
      return { text: `${routine} was turned on.` };
    case UpdateKind.ROUTINE_SCHEDULE:
      return { text: `${routine} runs on a new schedule: ${lower(scheduleWords(u.to))}.`, detail: u.from ? `It was ${lower(scheduleWords(u.from))}.` : undefined };
    case UpdateKind.ROUTINE_PROMPT:
      return { text: `${routine} has a new prompt.`, detail: u.to };
    case UpdateKind.VERSION:
      return versionWords(u);
    default:
      // A kind this app does not know yet: say something true and plain.
      return { text: "Its setup changed." };
  }
}

/** The agent an update is about, by name: the bot Semper knows, else what the update says. */
export function updateAgentName(u: Update, bot: Bot | undefined): string {
  if (bot?.name) return bot.name;
  if (u.kind === UpdateKind.GONE && u.from) return u.from;
  if (u.kind === UpdateKind.ADDED && u.to) return u.to;
  return u.botKey.split(":").slice(1).join(":") || u.botKey;
}

/** Updates in days, newest first, each day with its words ("Today", "Yesterday", "Tue 10 Nov"). */
export function updatesByDay(updates: readonly Update[], now: Date): { day: string; updates: Update[] }[] {
  const out: { day: string; updates: Update[] }[] = [];
  for (const u of updates) {
    const at = toDate(u.at);
    const day = at ? dayWords(at, now) : "Earlier";
    const last = out.at(-1);
    if (last && last.day === day) last.updates.push(u);
    else out.push({ day, updates: [u] });
  }
  return out;
}

/** The newest update's seq: what opening the list marks as seen. 0n with none. */
export function newestSeq(updates: readonly Update[]): bigint {
  return updates.reduce((max, u) => (u.seq > max ? u.seq : max), 0n);
}

/**
 * Whether Semper still works with a tool, now: its own light and words. A
 * tool with a problem says it in the alert tone, like Settings; that is a
 * degraded provider, not an update.
 */
export function toolHealth(p: ProviderStatus | undefined, now: Date): { light: LightState; text: string; ok: boolean } {
  const name = providerName(p?.provider ?? "");
  if (!p || p.credentialSource === "") return { light: "quiet", text: `Semper does not read ${name} now.`, ok: true };
  const problem = providerProblem(p);
  if (problem) return { light: "failed", text: problem, ok: false };
  if (p.health !== ProviderHealth.OK) return { light: "quiet", text: `Semper has not checked ${name} yet.`, ok: true };
  const polled = toDate(p.lastPollAt);
  return { light: "ran", text: polled ? `Semper still reads ${name}. Checked ${ago(polled, now)}.` : `Semper still reads ${name}.`, ok: true };
}

/** The tool's version as Settings, Connections says it, or why there is none. Undefined while it is not connected. */
export function versionLine(p: ProviderStatus | undefined, now: Date): string | undefined {
  if (!p || p.credentialSource === "") return undefined;
  const platform = platformFor(p.provider);
  const name = providerName(p.provider);
  if (!p.version) {
    if (p.saysVersion) return `Semper has not read ${name}'s version yet.`;
    return platform?.noVersion ?? `${name} does not say its version.`;
  }
  const since = toDate(p.versionSince);
  const line = p.previousVersion && since ? `Version ${p.version}, updated from ${p.previousVersion} ${whenWords(since, now)}.` : `Version ${p.version}.`;
  return line;
}

/** "18 min ago" within the hour, then "at 12:31", "at 11:31 yesterday", "at 2 Nov 07:00". */
export function whenWords(d: Date, now: Date): string {
  return now.getTime() - d.getTime() < 3_600_000 ? ago(d, now) : `at ${dayClock(d, now)}`;
}
