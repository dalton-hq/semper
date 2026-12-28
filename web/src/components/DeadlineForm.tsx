import { useId, useState, type FormEvent } from "react";
import { durationFromMs, durationMs } from "@bufbuild/protobuf/wkt";
import { ConnectError } from "@connectrpc/connect";
import { DutyExpect, type Bot, type Duty } from "../gen/semper/v1/semper_pb";
import { slugFromName } from "../lib/cron";
import { SEMPER_PROVIDER } from "../lib/bots";
import { useSaveDuty } from "../lib/data";
import { ScheduleFields, SchedulePreview, useSchedule } from "./Schedule";

interface Props {
  bot: Bot;
  /** The deadline to edit; none to add one. */
  duty?: Duty;
  now: Date;
  onDone: () => void;
}

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const GRACE_CHOICES = [0, 5 * MINUTE, 15 * MINUTE, 30 * MINUTE, HOUR, 2 * HOUR];
const LOOKBACK_CHOICES = [HOUR, 2 * HOUR, 4 * HOUR, 6 * HOUR, 12 * HOUR, 24 * HOUR, 3 * 24 * HOUR, 7 * 24 * HOUR];
/** A length of time in words: "None", "15 min", "1 h", "3 days". */
function span(ms: number): string {
  if (ms === 0) return "None";
  if (ms < HOUR) return `${ms / MINUTE} min`;
  if (ms < 24 * HOUR || ms % (24 * HOUR) !== 0) return ms % HOUR === 0 ? `${ms / HOUR} h` : `${Math.round(ms / MINUTE)} min`;
  return ms === 24 * HOUR ? "1 day" : `${ms / (24 * HOUR)} days`;
}

/**
 * Add or edit a deadline (DESIGN 7.6), in the agent's Details panel: a name,
 * an id made from it, when it is due (a preset or a cron) in a time zone,
 * grace, lookback and what counts. The next 5 due times show before saving,
 * from the daemon (PreviewDutySchedule).
 */
export function DeadlineForm({ bot, duty, now, onDone }: Props) {
  const editing = duty !== undefined;
  const uid = useId();
  const [name, setName] = useState(duty?.name ?? "");
  const [id, setId] = useState(duty?.id ?? "");
  const [idTouched, setIdTouched] = useState(editing);
  const when = useSchedule(duty?.schedule, duty?.timeZone);
  const [graceMs, setGraceMs] = useState(duty?.grace ? durationMs(duty.grace) : 15 * MINUTE);
  const [lookbackMs, setLookbackMs] = useState(duty?.lookback ? durationMs(duty.lookback) : 12 * HOUR);
  // Semper's own bots write no report that names a deadline, so what they say is what counts.
  const reports = bot.provider !== SEMPER_PROVIDER;
  const [expect, setExpect] = useState(!reports || duty?.expect === DutyExpect.ANY_ACTIVITY ? DutyExpect.ANY_ACTIVITY : DutyExpect.RECEIPT_OK);
  const save = useSaveDuty();

  const shownId = idTouched ? id : slugFromName(name);
  const canSave = name.trim() !== "" && shownId !== "" && when.ok && !save.isPending;
  const graceChoices = GRACE_CHOICES.includes(graceMs) ? GRACE_CHOICES : [...GRACE_CHOICES, graceMs].sort((a, b) => a - b);
  const lookbackChoices = LOOKBACK_CHOICES.includes(lookbackMs) ? LOOKBACK_CHOICES : [...LOOKBACK_CHOICES, lookbackMs].sort((a, b) => a - b);
  const saveError = save.error ? ConnectError.from(save.error).rawMessage : "";

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!canSave) return;
    save.mutate(
      {
        createOnly: !editing,
        duty: {
          id: shownId,
          botKey: bot.botKey,
          name: name.trim(),
          schedule: when.schedule,
          timeZone: when.zone,
          grace: durationFromMs(graceMs),
          lookback: durationFromMs(lookbackMs),
          expect,
          paused: duty?.paused ?? false,
        },
      },
      { onSuccess: onDone },
    );
  };

  const field = (suffix: string) => `${uid}-${suffix}`;

  return (
    <form className="deadline-form" aria-label={editing ? `Edit ${duty.name}` : "Add a deadline"} onSubmit={onSubmit} noValidate>
      <p className="deadline-form-title">{editing ? "Edit deadline" : "Add a deadline"}</p>

      <div className="field">
        <label htmlFor={field("name")}>Name</label>
        <input id={field("name")} className="input" value={name} maxLength={80} placeholder="Daily post drafted" onChange={(e) => setName(e.target.value)} autoFocus />
      </div>

      <div className="field">
        <label htmlFor={field("id")}>Id</label>
        <input
          id={field("id")}
          className="input"
          value={shownId}
          disabled={editing}
          maxLength={48}
          onChange={(e) => {
            setIdTouched(true);
            setId(e.target.value.toLowerCase());
          }}
        />
      </div>

      <ScheduleFields when={when} label="Due" />

      <div className="field-row">
        <div className="field">
          <label htmlFor={field("grace")}>Grace</label>
          <select id={field("grace")} className="input" value={graceMs} onChange={(e) => setGraceMs(Number(e.target.value))}>
            {graceChoices.map((ms) => (
              <option key={ms} value={ms}>
                {span(ms)}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor={field("lookback")}>Lookback</label>
          <select id={field("lookback")} className="input" value={lookbackMs} onChange={(e) => setLookbackMs(Number(e.target.value))}>
            {lookbackChoices.map((ms) => (
              <option key={ms} value={ms}>
                {span(ms)}
              </option>
            ))}
          </select>
        </div>
      </div>
      <p className="field-note">It counts from {span(lookbackMs).toLowerCase()} before the due time to {graceMs === 0 ? "the due time" : `${span(graceMs)} after`}.</p>

      <fieldset className="field">
        <legend>What counts</legend>
        {reports ? (
          <div className="segmented">
            <label className="segment">
              <input type="radio" name={field("expect")} checked={expect === DutyExpect.RECEIPT_OK} onChange={() => setExpect(DutyExpect.RECEIPT_OK)} />
              <span>A report</span>
            </label>
            <label className="segment">
              <input type="radio" name={field("expect")} checked={expect === DutyExpect.ANY_ACTIVITY} onChange={() => setExpect(DutyExpect.ANY_ACTIVITY)} />
              <span>Any message</span>
            </label>
          </div>
        ) : null}
        <p className="field-note">
          {expect === DutyExpect.RECEIPT_OK
            ? `A run that ends with a report. Its report must name it: ${shownId || "its id"}.`
            : `Any message from ${bot.name}.`}
        </p>
      </fieldset>

      <SchedulePreview when={when} now={now} next="Next due" list="Next 5 due times" />

      {saveError ? (
        <p className="field-error" role="alert">
          {saveError}
        </p>
      ) : null}

      <div className="deadline-form-actions">
        <button type="submit" className="button button-primary" disabled={!canSave}>
          {save.isPending ? "Saving" : "Save"}
        </button>
        <button type="button" className="button button-quiet" onClick={onDone}>
          Cancel
        </button>
      </div>
    </form>
  );
}
