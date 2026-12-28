// Deadline schedules on the web side: the form's presets and id, and what the
// demo source needs to answer like the daemon (internal/duty). The daemon is
// the judge: the form asks it for the preview through PreviewDutySchedule.
// The rules and the sentences match internal/duty, DST included: a local time
// that does not exist is skipped, one that happens twice counts once.
import { scheduleInWords } from "./schedule";

export interface Schedule {
  minute: Set<number>;
  hour: Set<number>;
  dom: Set<number>;
  month: Set<number>;
  dow: Set<number>; // 0 is Sunday; 7 is folded into 0
  domStar: boolean;
  dowStar: boolean;
}

interface FieldSpec {
  name: string;
  min: number;
  max: number;
  names?: Record<string, number>;
}

const MONTHS: Record<string, number> = { jan: 1, feb: 2, mar: 3, apr: 4, may: 5, jun: 6, jul: 7, aug: 8, sep: 9, oct: 10, nov: 11, dec: 12 };
const DAYS: Record<string, number> = { sun: 0, mon: 1, tue: 2, wed: 3, thu: 4, fri: 5, sat: 6 };
const SPECS: FieldSpec[] = [
  { name: "minute", min: 0, max: 59 },
  { name: "hour", min: 0, max: 23 },
  { name: "day of month", min: 1, max: 31 },
  { name: "month", min: 1, max: 12, names: MONTHS },
  { name: "day of week", min: 0, max: 7, names: DAYS },
];

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const MAX_DAYS = 366 * 8 + 2;
export const MIN_GAP_MS = 15 * MINUTE;
export const MAX_GRACE_MS = 24 * HOUR;
export const MIN_LOOKBACK_MS = MINUTE;
export const MAX_LOOKBACK_MS = 7 * 24 * HOUR;

function value(text: string, spec: FieldSpec): number | undefined {
  const named = spec.names?.[text.toLowerCase()];
  if (named !== undefined) return named;
  return /^\d+$/.test(text) ? Number(text) : undefined;
}

function parseField(field: string, spec: FieldSpec): Set<number> | string {
  const out = new Set<number>();
  for (const item of field.split(",")) {
    const bad = `The ${spec.name} "${item}" is not valid: use a number from ${spec.min} to ${spec.max}, a range like 1-5, a list or */n.`;
    if (item === "") return bad;
    const [rng = "", stepText, extra] = item.split("/");
    if (extra !== undefined) return bad;
    let step = 1;
    if (stepText !== undefined) {
      if (!/^\d+$/.test(stepText) || Number(stepText) < 1) return `The step in the ${spec.name} "${item}" must be a whole number above 0.`;
      step = Number(stepText);
    }
    let lo = spec.min;
    let hi = spec.max;
    if (rng !== "*") {
      const dash = rng.indexOf("-");
      if (dash >= 0) {
        const a = value(rng.slice(0, dash), spec);
        const b = value(rng.slice(dash + 1), spec);
        if (a === undefined || b === undefined) return bad;
        if (a > b) return `The ${spec.name} range "${item}" runs backwards: write the smaller number first.`;
        lo = a;
        hi = b;
      } else {
        const v = value(rng, spec);
        if (v === undefined) return bad;
        lo = v;
        if (stepText === undefined) hi = v;
      }
    }
    if (lo < spec.min || hi > spec.max) return `The ${spec.name} "${item}" is out of range: use ${spec.min} to ${spec.max}.`;
    for (let v = lo; v <= hi; v += step) out.add(v);
  }
  return out;
}

/** Reads a 5-field cron. The error is one plain sentence. */
export function parseCron(expr: string): { schedule?: Schedule; error?: string } {
  const f = expr.trim().split(/\s+/).filter((x) => x !== "");
  if (f.length !== 5) return { error: "The schedule needs 5 fields: minute, hour, day of month, month and day of week." };
  const sets: Set<number>[] = [];
  for (let i = 0; i < 5; i++) {
    const r = parseField(f[i] ?? "", SPECS[i]!);
    if (typeof r === "string") return { error: r };
    sets.push(r);
  }
  const [minute, hour, dom, month, dow] = sets as [Set<number>, Set<number>, Set<number>, Set<number>, Set<number>];
  if (dow.has(7)) {
    dow.delete(7);
    dow.add(0);
  }
  return { schedule: { minute, hour, dom, month, dow, domStar: f[2]!.startsWith("*"), dowStar: f[4]!.startsWith("*") } };
}

const formats = new Map<string, Intl.DateTimeFormat>();

function format(zone: string): Intl.DateTimeFormat {
  let f = formats.get(zone);
  if (!f) {
    f = new Intl.DateTimeFormat("en-US", {
      timeZone: zone,
      hourCycle: "h23",
      year: "numeric",
      month: "numeric",
      day: "numeric",
      hour: "numeric",
      minute: "numeric",
      second: "numeric",
    });
    formats.set(zone, f);
  }
  return f;
}

/** True when the browser knows the IANA zone. "Local" is refused, like the daemon. */
export function knownZone(zone: string): boolean {
  if (zone === "" || zone === "Local") return false;
  try {
    format(zone);
    return true;
  } catch {
    return false;
  }
}

/** The wall clock of an instant in a zone, as if it were UTC. */
function wall(ms: number, zone: string): number {
  const p: Record<string, number> = {};
  for (const part of format(zone).formatToParts(new Date(ms))) {
    if (part.type !== "literal") p[part.type] = Number(part.value);
  }
  return Date.UTC(p.year ?? 0, (p.month ?? 1) - 1, p.day ?? 1, p.hour ?? 0, p.minute ?? 0, p.second ?? 0);
}

/** The instant a wall-clock time happens in a zone: undefined when it does not exist, the earlier one when it happens twice. */
function localInstant(naive: number, zone: string): number | undefined {
  let best: number | undefined;
  const seen = new Set<number>();
  for (const probe of [-36 * HOUR, -12 * HOUR, 0, 12 * HOUR, 36 * HOUR]) {
    const at = naive + probe;
    const off = wall(at, zone) - at;
    if (seen.has(off)) continue;
    seen.add(off);
    const t = naive - off;
    if (wall(t, zone) !== naive) continue;
    if (best === undefined || t < best) best = t;
  }
  return best;
}

function dayMatches(s: Schedule, day: Date): boolean {
  if (!s.month.has(day.getUTCMonth() + 1)) return false;
  const dom = s.dom.has(day.getUTCDate());
  const dow = s.dow.has(day.getUTCDay());
  return s.domStar || s.dowStar ? dom && dow : dom || dow;
}

/** The first due time strictly after `after`, read in the zone; undefined when it never comes due. */
export function nextAfter(s: Schedule, after: Date, zone: string): Date | undefined {
  const w = new Date(wall(after.getTime(), zone));
  const hours = [...s.hour].sort((a, b) => a - b);
  const minutes = [...s.minute].sort((a, b) => a - b);
  for (let i = 0; i < MAX_DAYS; i++) {
    const day = new Date(Date.UTC(w.getUTCFullYear(), w.getUTCMonth(), w.getUTCDate() + i));
    if (!dayMatches(s, day)) continue;
    for (const h of hours) {
      for (const m of minutes) {
        const t = localInstant(day.getTime() + h * HOUR + m * MINUTE, zone);
        if (t !== undefined && t > after.getTime()) return new Date(t);
      }
    }
  }
  return undefined;
}

/** Up to n due times after from. */
export function nextDue(s: Schedule, from: Date, zone: string, n: number): Date[] {
  const out: Date[] = [];
  let at: Date | undefined = from;
  while (out.length < n && at) {
    at = nextAfter(s, at, zone);
    if (at) out.push(at);
  }
  return out;
}

/** The next due times, from 48 ahead, with the shortest gap: a schedule that never comes due or comes due too often is refused. */
function upcoming(s: Schedule, zone: string, from: Date): { due: Date[]; gap: number; error: string } {
  const due = nextDue(s, from, zone, 48);
  if (due.length === 0) return { due, gap: 0, error: "This schedule never comes due: check the day and the month." };
  let gap = 0;
  for (let i = 1; i < due.length; i++) {
    const d = due[i]!.getTime() - due[i - 1]!.getTime();
    if (gap === 0 || d < gap) gap = d;
  }
  if (gap !== 0 && gap < MIN_GAP_MS) return { due: [], gap, error: "Due times must be at least 15 minutes apart." };
  return { due, gap, error: "" };
}

function zoneError(zone: string): string {
  if (zone === "") return "Pick a time zone for the deadline.";
  return knownZone(zone) ? "" : `Semper does not know the time zone "${zone}": use a name like Europe/London.`;
}

/** What PreviewDutySchedule answers: the next five due times and the schedule in words, or why it cannot work. */
export function previewSchedule(schedule: string, zone: string, from: Date): { nextDue: Date[]; description: string; error: string } {
  const parsed = parseCron(schedule);
  if (!parsed.schedule) return { nextDue: [], description: "", error: parsed.error ?? "" };
  const zerr = zoneError(zone);
  if (zerr) return { nextDue: [], description: "", error: zerr };
  const up = upcoming(parsed.schedule, zone, from);
  if (up.error) return { nextDue: [], description: "", error: up.error };
  const words = scheduleInWords(schedule);
  return { nextDue: up.due.slice(0, 5), description: words === schedule.trim() ? "" : words, error: "" };
}

export interface DeadlineSpec {
  id: string;
  name: string;
  schedule: string;
  timeZone: string;
  graceMs: number;
  lookbackMs: number;
}

/** The daemon's checks (duty.Spec.Check), for the demo source. Empty when the deadline can be saved. */
export function checkDeadline(d: DeadlineSpec, from: Date): string {
  if (d.id === "null") return '"null" cannot be a deadline id: pick another.';
  if (!/^[a-z0-9-]{1,48}$/.test(d.id)) return "The deadline id must be 1 to 48 lower-case letters, digits or dashes.";
  const name = d.name.trim();
  if (name === "") return "Give the deadline a name.";
  if ([...name].length > 80) return "Keep the name to 80 characters.";
  const parsed = parseCron(d.schedule);
  if (!parsed.schedule) return parsed.error ?? "";
  const zerr = zoneError(d.timeZone);
  if (zerr) return zerr;
  if (d.graceMs < 0 || d.graceMs > MAX_GRACE_MS) return "Grace must be from 0 minutes to 24 hours.";
  if (d.lookbackMs < MIN_LOOKBACK_MS || d.lookbackMs > MAX_LOOKBACK_MS) return "Lookback must be from 1 minute to 7 days.";
  const up = upcoming(parsed.schedule, d.timeZone, from);
  if (up.error) return up.error;
  if (up.gap !== 0 && d.graceMs >= up.gap) return "Grace must be shorter than the time between due times.";
  return "";
}

/** An id from a name: lower case, a dash for anything else, at most 48 characters (duty.Slug). */
export function slugFromName(name: string): string {
  let out = name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");
  if (out.length > 48) out = out.slice(0, 48).replace(/-+$/, "");
  return out === "null" ? "null-deadline" : out;
}

/** The form's schedule: the presets of DESIGN 7.6, or a raw cron. */
export interface Preset {
  kind: "daily" | "weekdays" | "weekly" | "cron";
  time: string; // HH:MM
  day: number; // weekly: 0 is Sunday
  cron: string; // cron: as typed
}

export function cronFromPreset(p: Preset): string {
  if (p.kind === "cron") return p.cron.trim();
  const [h = "0", m = "0"] = p.time.split(":");
  const at = `${Number(m)} ${Number(h)}`;
  if (p.kind === "daily") return `${at} * * *`;
  if (p.kind === "weekdays") return `${at} * * 1-5`;
  return `${at} * * ${p.day}`;
}

/** The preset a cron is, so editing shows it the way it was made; anything else is a raw cron. */
export function presetFromCron(cron: string): Preset {
  const raw: Preset = { kind: "cron", time: "09:00", day: 1, cron: cron.trim() };
  const f = cron.trim().split(/\s+/);
  if (f.length !== 5) return raw;
  const [minute = "", hour = "", dom, month, dow = ""] = f;
  if (dom !== "*" || month !== "*" || !/^\d{1,2}$/.test(minute) || !/^\d{1,2}$/.test(hour)) return raw;
  const m = Number(minute);
  const h = Number(hour);
  if (m > 59 || h > 23) return raw;
  const time = `${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}`;
  if (dow === "*") return { ...raw, kind: "daily", time };
  if (dow === "1-5") return { ...raw, kind: "weekdays", time };
  const day = DAYS[dow.toLowerCase()] ?? (/^[0-7]$/.test(dow) ? Number(dow) % 7 : undefined);
  return day === undefined ? raw : { ...raw, kind: "weekly", time, day };
}
