import { Link } from "@tanstack/react-router";
import { useQueryClient } from "@tanstack/react-query";
import { RoutineAction, RoutineState, Verb, type Bot, type Routine } from "../gen/semper/v1/semper_pb";
import { useActing, useVerb } from "../lib/acting";
import { queryKeys, useSemper } from "../lib/data";
import { handoffFor } from "../lib/handoff";
import { providerName, toDate } from "../lib/proto";
import { useRoutinePause } from "../lib/routinePause";
import {
  actionLabel,
  openLabel,
  routineDoing,
  routineLight,
  routineNoRuns,
  routineRunLight,
  routineRunWords,
  routineSchedule,
  routineStateWords,
  routineVerbKey,
  routineWords,
} from "../lib/routines";
import { dayClock } from "../lib/time";
import { LightShape } from "./Light";
import { Holding, Settled } from "./Verbs";
import { thisClient } from "../lib/desktop";

interface Props {
  bot: Bot;
  now: Date;
}

/**
 * What runs the agent on its own, in its Details: a Hermes job, a
 * Claude scheduled deployment, a Claude Desktop local task or a Hermes cron
 * job, all in one shape (DECISIONS 086, 087, 089, 101). Each shows its
 * schedule and state as words
 * and a light, its last runs, and Run now, Pause or Resume when Semper can,
 * each held for the Undo window. When Semper cannot start one it says so
 * plainly.
 */
export function Routines({ bot, now }: Props) {
  if (bot.routines.length === 0 || bot.isGroup) return null;
  return (
    <section className="about-section" aria-label="Routines">
      <h3>Routines</h3>
      {bot.routines.map((r) => (
        <RoutineCard key={r.id} bot={bot} routine={r} now={now} />
      ))}
    </section>
  );
}

interface CardProps {
  bot: Bot;
  routine: Routine;
  now: Date;
}

function RoutineCard({ bot, routine: r, now }: CardProps) {
  const { data } = useSemper();
  const acting = useActing();
  const queryClient = useQueryClient();
  const key = routineVerbKey(bot.botKey, r.id);
  const v = useVerb(key);
  const provider = providerName(bot.provider);
  const next = toDate(r.nextRunAt);
  const busy = v !== undefined && (v.phase === "holding" || v.phase === "queued");
  const inferred = r.runs.some((run) => run.inferred);
  const open = r.openUrl ? { href: r.openUrl, label: openLabel(bot.provider) } : handoffFor(bot.botKey, bot.name);
  const noRuns = routineNoRuns(r, bot.provider, now, dayClock);
  // Pause and Resume show only once they are turned on in Settings, Sending.
  const pauseOn = useRoutinePause();
  const isToggle = (a: RoutineAction) => a === RoutineAction.PAUSE || a === RoutineAction.RESUME;
  const actions = pauseOn ? r.actions : r.actions.filter((a) => !isToggle(a));
  const toggleOff = !pauseOn && r.actions.some(isToggle);

  const act = (a: RoutineAction) =>
    acting.start(
      key,
      Verb.ROUTINE,
      routineDoing(a, r.name),
      (id) => data.actOnRoutine({ botKey: bot.botKey, routineId: r.id, action: a, clientRequestId: id, client: thisClient() }).then((x) => x.status),
      () => void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }),
      routineWords(a, r.name, bot.provider),
    );

  return (
    <div className="routine" role="group" aria-label={r.name}>
      <div className="routine-head">
        <p className="routine-name">{r.name}</p>
        <p className="routine-state">
          <span className="light-slot">
            <LightShape state={routineLight(r)} />
          </span>
          {routineStateWords(r, bot.provider)}
        </p>
      </div>
      <p className="routine-when num">{routineSchedule(r)}</p>
      {next && r.state === RoutineState.ACTIVE ? <p className="routine-when num">Next run {dayClock(next, now)}</p> : null}
      {r.pausedReason ? (
        <p className="routine-reason" data-tone="alert">
          {r.pausedReason}
        </p>
      ) : null}
      {r.description && r.description !== r.name ? <p className="routine-desc">{r.description}</p> : null}
      {r.prompt ? (
        <details className="routine-prompt">
          <summary>What it asks</summary>
          <p>{r.prompt}</p>
        </details>
      ) : null}

      {r.runs.length > 0 ? (
        <ul className="routine-runs" aria-label={`${r.name} runs`}>
          {r.runs.map((run) => {
            const body = (
              <>
                <span className="light-slot">
                  <LightShape state={routineRunLight(run)} />
                </span>
                <span className="routine-run-words">{routineRunWords(run, now, bot.provider)}</span>
                {run.inferred ? <span className="tag">inferred</span> : null}
              </>
            );
            return (
              <li key={run.id}>
                {run.runId ? (
                  <Link to="/run/$runId" params={{ runId: run.runId }} className="routine-run">
                    {body}
                  </Link>
                ) : (
                  <span className="routine-run">{body}</span>
                )}
              </li>
            );
          })}
        </ul>
      ) : noRuns ? (
        <p className={r.lastRunAt ? "routine-when num" : "about-empty"}>{noRuns}</p>
      ) : null}
      {inferred ? (
        <p className="about-note">Semper matched these runs to the task by their first message. Claude does not say which task a session ran.</p>
      ) : null}

      {r.cannotStart ? <p className="routine-cannot">{r.cannotStart}</p> : null}
      {toggleOff ? <p className="routine-cannot">Pausing and resuming routines from Semper is off. Turn it on in Settings, Sending.</p> : null}
      {v && v.phase !== "holding" ? <Settled v={v} sent="" refused="" provider={provider} /> : null}
      <div className="deadline-actions">
        {v?.phase === "holding" ? (
          <Holding v={v} what={v.doing} onUndo={() => acting.undo(key)} />
        ) : (
          actions.map((a) => (
            <button key={a} type="button" className="button button-quiet" disabled={busy || bot.gone} onClick={() => act(a)}>
              {actionLabel(a)}
            </button>
          ))
        )}
        {open?.href ? (
          <a className="button button-quiet" href={open.href} target="_blank" rel="noopener noreferrer">
            {open.label}
          </a>
        ) : null}
      </div>
    </div>
  );
}
