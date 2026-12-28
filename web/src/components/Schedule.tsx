import { useEffect, useId, useMemo, useState } from "react";
import { cronFromPreset, presetFromCron, type Preset } from "../lib/cron";
import { useDutyPreview } from "../lib/data";
import { toDate } from "../lib/proto";
import { startsAt } from "../lib/schedule";
import { dayClock, dayOffset } from "../lib/time";

/**
 * When something happens on its own, picked in words: a deadline (DESIGN 7.6)
 * or the schedule of a Semper bot (DECISIONS 344). The daemon reads the
 * schedule and says the next times before anything is saved
 * (PreviewDutySchedule).
 */

const DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
const KINDS: { kind: Preset["kind"]; words: string }[] = [
  { kind: "daily", words: "Every day at" },
  { kind: "weekdays", words: "Weekdays at" },
  { kind: "weekly", words: "Every week on" },
  { kind: "cron", words: "Cron" },
];

function browserZone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
}

function zones(current: string): string[] {
  const all = typeof Intl.supportedValuesOf === "function" ? Intl.supportedValuesOf("timeZone") : [];
  const out = new Set([...all, "UTC", browserZone(), current]);
  return [...out].filter((z) => z !== "").sort();
}

/** A due time in the deadline's zone: "Fri 20 Nov 17:00". */
function inZone(d: Date, zone: string): string {
  const parts: Record<string, string> = {};
  for (const p of new Intl.DateTimeFormat("en-GB", {
    timeZone: zone,
    weekday: "short",
    day: "numeric",
    month: "short",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).formatToParts(d)) {
    parts[p.type] = p.value;
  }
  return `${parts.weekday ?? ""} ${parts.day ?? ""} ${parts.month ?? ""} ${parts.hour ?? ""}:${parts.minute ?? ""}`;
}

/** A due time: "09:00 tomorrow" for today and tomorrow here, then "Tue 17 Nov 09:00", in the deadline's zone. */
function dayOffsetWords(d: Date, now: Date, zone: string, local: boolean): string {
  const off = dayOffset(d, now);
  return local && (off === 0 || off === 1) ? dayClock(d, now) : inZone(d, zone);
}

/** The value after it stopped changing for a moment, so typing a cron does not ask on every key. */
function useSettled<T>(value: T, ms = 250): T {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setSettled(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return settled;
}

/** What the person picked, and what the daemon said of it. */
export interface When {
  preset: Preset;
  setPreset: (change: (p: Preset) => Preset) => void;
  zone: string;
  setZone: (zone: string) => void;
  /** The pick as a cron. */
  schedule: string;
  /** The daemon read this very pick and it is fine: it can be saved. */
  ok: boolean;
  error: string;
  description: string;
  next: Date[];
}

/** A schedule as it is picked. `on` false asks the daemon nothing: nobody wants a schedule yet. */
export function useSchedule(cron?: string, timeZone?: string, on = true): When {
  const [preset, setPreset] = useState<Preset>(() => (cron ? presetFromCron(cron) : { kind: "daily", time: "09:00", day: 1, cron: "0 9 * * *" }));
  const [zone, setZone] = useState(timeZone || browserZone());
  const schedule = cronFromPreset(preset);
  const settled = useSettled(schedule);
  const preview = useDutyPreview(on ? settled : "", zone);
  // While the next answer loads, the last one stays on screen; Save waits for the fresh one.
  const answer = preview.data;
  const fresh = settled === schedule && answer !== undefined && !preview.isPlaceholderData;
  const error = answer?.error ?? "";
  return {
    preset,
    setPreset,
    zone,
    setZone,
    schedule,
    ok: fresh && error === "",
    error,
    description: answer?.description ?? "",
    next: (answer?.nextDue ?? []).map((t) => toDate(t)).filter((d): d is Date => d !== undefined),
  };
}

export function ScheduleFields({ when, label }: { when: When; label: string }) {
  const { preset, setPreset, zone, setZone } = when;
  const uid = useId();
  const field = (suffix: string) => `${uid}-${suffix}`;
  const zoneList = useMemo(() => zones(zone), [zone]);
  return (
    <>
      <div className="field">
        <label htmlFor={field("kind")}>{label}</label>
        <div className="field-row deadline-due">
          <select
            id={field("kind")}
            className="input"
            value={preset.kind}
            onChange={(e) => {
              const kind = e.target.value as Preset["kind"];
              setPreset((p) => ({ ...p, kind, cron: kind === "cron" ? cronFromPreset(p) : p.cron }));
            }}
          >
            {KINDS.map((k) => (
              <option key={k.kind} value={k.kind}>
                {k.words}
              </option>
            ))}
          </select>
          {preset.kind === "weekly" ? (
            <select aria-label="Day" className="input" value={preset.day} onChange={(e) => setPreset((p) => ({ ...p, day: Number(e.target.value) }))}>
              {DAYS.map((d, i) => (
                <option key={d} value={i}>
                  {d}
                </option>
              ))}
            </select>
          ) : null}
          {preset.kind === "cron" ? (
            <input
              aria-label="Cron"
              className="input"
              value={preset.cron}
              placeholder="0 9 * * 1-5"
              spellCheck={false}
              onChange={(e) => setPreset((p) => ({ ...p, cron: e.target.value }))}
            />
          ) : (
            <input aria-label="Time" type="time" className="input num" value={preset.time} required onChange={(e) => setPreset((p) => ({ ...p, time: e.target.value || p.time }))} />
          )}
        </div>
        {preset.kind === "cron" ? <p className="field-note">Minute, hour, day of month, month and day of week.</p> : null}
      </div>

      <div className="field">
        <label htmlFor={field("zone")}>Time zone</label>
        <select id={field("zone")} className="input" value={zone} onChange={(e) => setZone(e.target.value)}>
          {zoneList.map((z) => (
            <option key={z} value={z}>
              {z}
            </option>
          ))}
        </select>
      </div>
    </>
  );
}

/**
 * The next times, before saving: "Next due" and "Next 5 due times" for a
 * deadline. A deadline is due by a time; what runs, runs `at` it.
 */
export function SchedulePreview({ when, now, next, list, at = false }: { when: When; now: Date; next: string; list: string; at?: boolean }) {
  const { zone } = when;
  const words = at ? startsAt(when.description) : when.description;
  const local = zone === browserZone();
  return (
    <div className="deadline-preview" aria-live="polite">
      {when.error ? (
        <p className="field-error">{when.error}</p>
      ) : when.next.length > 0 ? (
        <>
          <p className="deadline-preview-head">
            {words ? <span>{words}</span> : null}
            <span className="deadline-preview-zone">{local ? next : `${next}, ${zone} time`}</span>
          </p>
          <ol className="deadline-preview-list num" aria-label={list}>
            {when.next.map((d) => (
              <li key={d.getTime()}>{dayOffsetWords(d, now, zone, local)}</li>
            ))}
          </ol>
        </>
      ) : (
        <p className="field-note">Checking the schedule.</p>
      )}
    </div>
  );
}
