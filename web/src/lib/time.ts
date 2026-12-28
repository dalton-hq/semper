// Times in plain words (DESIGN 9): relative under one hour, then clock time.
// Clock time is 24 hour. Pure: "now" is always passed in.

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

const WEEKDAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

function pad(n: number): string {
  return n < 10 ? `0${n}` : String(n);
}

/** "08:05" */
export function clock(d: Date): string {
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** Calendar days from now's day to d's day, in local time: 0 today, -1 yesterday. */
export function dayOffset(d: Date, now: Date): number {
  const a = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const b = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  return Math.round((a - b) / DAY);
}

export function weekday(d: Date): string {
  return WEEKDAYS[d.getDay()] ?? "";
}

/** "2 Nov" */
export function shortDate(d: Date): string {
  return `${d.getDate()} ${MONTHS[d.getMonth()] ?? ""}`;
}

/** "08:12", "18:04 yesterday", "09:11 tomorrow", "Tue 18:04", "2 Nov 07:00". */
export function dayClock(d: Date, now: Date): string {
  const off = dayOffset(d, now);
  if (off === 0) return clock(d);
  if (off === -1) return `${clock(d)} yesterday`;
  if (off === 1) return `${clock(d)} tomorrow`;
  if (off > -7 && off < 0) return `${weekday(d)} ${clock(d)}`;
  return `${shortDate(d)} ${clock(d)}`;
}

/** A past time: "4 s ago", "18 min ago", then dayClock. */
export function ago(d: Date, now: Date): string {
  const ms = now.getTime() - d.getTime();
  if (ms < MINUTE) return `${Math.max(0, Math.floor(ms / 1000))} s ago`;
  if (ms < HOUR) return `${Math.floor(ms / MINUTE)} min ago`;
  return dayClock(d, now);
}

/** A future time: "in 7 min", then dayClock. */
export function inFuture(d: Date, now: Date): string {
  const ms = d.getTime() - now.getTime();
  if (ms < HOUR) return `in ${Math.max(0, Math.ceil(ms / MINUTE))} min`;
  return dayClock(d, now);
}

/** How long something took: "under 1 min", "7 min", "1 h 5 min". */
export function duration(ms: number): string {
  if (ms < MINUTE) return "under 1 min";
  const minutes = Math.round(ms / MINUTE);
  if (minutes < 60) return `${minutes} min`;
  const h = Math.floor(minutes / 60);
  const m = minutes % 60;
  return m === 0 ? `${h} h` : `${h} h ${m} min`;
}

/** A short past time for the rail: "just now", "18 min", "02:43", "yesterday", "Tue", "2 Nov". */
export function shortWhen(d: Date, now: Date): string {
  const ms = now.getTime() - d.getTime();
  if (ms < MINUTE) return "just now";
  if (ms < HOUR) return `${Math.floor(ms / MINUTE)} min`;
  const off = dayOffset(d, now);
  if (off >= 0) return clock(d);
  if (off === -1) return "yesterday";
  if (off > -7) return weekday(d);
  return shortDate(d);
}

/** True when both times fall on the same local day. */
export function sameDay(a: Date, b: Date): boolean {
  return dayOffset(a, b) === 0;
}

/** A day in the thread: "Today", "Yesterday", "Tue 10 Nov". */
export function dayWords(d: Date, now: Date): string {
  const off = dayOffset(d, now);
  if (off === 0) return "Today";
  if (off === -1) return "Yesterday";
  if (off === 1) return "Tomorrow";
  return `${weekday(d)} ${shortDate(d)}`;
}
