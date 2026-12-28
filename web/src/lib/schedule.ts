// A duty's cron schedule in words, for the presets of DESIGN 7.6 (every day
// at, weekdays at, every week on). Anything else is shown as the raw schedule.
// The daemon says the same (duty.Schedule.Describe).

const DAY_WORDS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
const DAY_NAMES: Record<string, number> = { sun: 0, mon: 1, tue: 2, wed: 3, thu: 4, fri: 5, sat: 6 };

function dayOfWeek(field: string): number | undefined {
  const named = DAY_NAMES[field.toLowerCase()];
  if (named !== undefined) return named;
  return /^[0-7]$/.test(field) ? Number(field) % 7 : undefined;
}

function hhmm(hour: string, minute: string): string | undefined {
  if (!/^\d{1,2}$/.test(hour) || !/^\d{1,2}$/.test(minute)) return undefined;
  const h = Number(hour);
  const m = Number(minute);
  if (h > 23 || m > 59) return undefined;
  return `${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}`;
}

/** A schedule in words for what runs, not for what is due: "Every day at 02:00", not "by 02:00". */
export function startsAt(words: string): string {
  return words.replace(" by ", " at ");
}

export function scheduleInWords(cron: string): string {
  const f = cron.trim().split(/\s+/);
  if (f.length !== 5) return cron;
  const [minute = "", hour = "", dom, month, dow] = f;
  if (dom !== "*" || month !== "*") return cron;
  const at = hhmm(hour, minute);
  if (at && dow === "1-5") return `Every weekday by ${at}`;
  if (at && dow === "*") return `Every day by ${at}`;
  const day = dow === undefined ? undefined : dayOfWeek(dow);
  if (at && day !== undefined) return `Every ${DAY_WORDS[day]} by ${at}`;
  if (dow !== "*") return cron;
  if (hour === "*" && /^\d{1,2}$/.test(minute)) return `Every hour, at ${Number(minute)} past`;
  const every = /^\*\/(\d{1,2})$/.exec(hour);
  if (every && /^\d{1,2}$/.test(minute)) return `Every ${Number(every[1])} hours`;
  return cron;
}
