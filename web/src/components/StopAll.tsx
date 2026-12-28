// Stop all (DECISIONS 204): one review of every agent working now and what
// Semper can do for each, then, after the Undo window, one Stop per agent
// where its provider takes one. The click stops exactly the list shown, never
// "all from now on": an agent that starts later is not in it.
import { useEffect, useId, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ConnectError } from "@connectrpc/connect";
import { ActionState, type StopResult, type StopTarget } from "../gen/semper/v1/semper_pb";
import { useActing } from "../lib/acting";
import { workingNow } from "../lib/agents";
import { queryKeys, useSemper, useSnapshot } from "../lib/data";
import { thisClient } from "../lib/desktop";
import type { LightState } from "../lib/lights";
import { useCountdownClock } from "../lib/now";
import { toDate } from "../lib/proto";
import { useRoutinePause } from "../lib/routinePause";
import { clock } from "../lib/time";
import { Dialog } from "./Dialog";
import { LightShape } from "./Light";
import { OpenInApp } from "./OpenInApp";
import { stopAllLine } from "../lib/keepGoing";

type Phase = { kind: "review" } | { kind: "holding"; at: Date; sendAt: Date } | { kind: "sending" } | { kind: "sent"; results: StopResult[] } | { kind: "failed"; error: string };

/** What Stop all asks for: each agent Semper can stop, and the routines you ticked. */
export function stopRequest(targets: readonly StopTarget[], pauseRoutines: boolean) {
  return targets
    .filter((t) => t.canStop || (pauseRoutines && t.routines.length > 0))
    .map((t) => ({ botKey: t.botKey, runId: t.runId, pauseRoutineIds: pauseRoutines ? t.routines.map((r) => r.routineId) : [] }));
}

/** One agent's outcome, in plain words (DECISIONS 204). */
export function stopWords(t: StopTarget, r: StopResult | undefined, stillWorking: boolean | undefined): string {
  if (!t.canStop) return t.whyNot || `Semper cannot stop it. Open ${t.appName}.`;
  const s = r?.stop;
  if (!s) return "Not stopped.";
  if (s.state === ActionState.REJECTED) return `Not stopped: ${s.error.trim().replace(/\.$/, "") || `${t.appName} refused it`}.`;
  if (s.note) return s.note;
  if (stillWorking === false) return "Stopped.";
  return `Asked to stop. Waiting for ${t.appName}.`;
}

/** Its light: at work until Semper sees it stop; failed when the stop was refused. */
function stopLight(t: StopTarget, r: StopResult | undefined, stillWorking: boolean | undefined): LightState {
  if (!r || !t.canStop) return "working";
  if (r.stop?.state === ActionState.REJECTED) return "failed";
  return stillWorking === false ? "quiet" : "working";
}

function countWords(n: number, one: string, many: string): string {
  return n === 1 ? `1 ${one}` : `${n} ${many}`;
}

/**
 * The review's lead, after "Working now" (DECISIONS 204, 246): it counts only
 * the agents Semper can stop, and says so when it can stop none of them.
 */
export function stopLead(total: number, stops: number): string {
  const these = total === 1 ? "this agent" : `these ${total} agents`;
  if (stops === 0) return `Semper cannot stop ${these} from here. ${total === 1 ? "Open its app" : "Open each one's app"} to stop it.`;
  if (stops === total) return `This stops ${these} only, never one that starts later.`;
  const rest = total - stops === 1 ? "the other" : "the others";
  return `This stops ${stops} of ${these} only, never one that starts later. Semper cannot stop ${rest} from here.`;
}

export function StopAllDialog({ onClose }: { onClose: () => void }) {
  const titleId = useId();
  const { data } = useSemper();
  const snap = useSnapshot();
  const queryClient = useQueryClient();
  const { holdMs } = useActing();
  const pauseOn = useRoutinePause();
  const [pause, setPause] = useState(false);
  const [phase, setPhase] = useState<Phase>({ kind: "review" });
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  // The list is read once, when the review opens: the click is bound to it.
  const review = useQuery({
    queryKey: queryKeys.stopAll,
    queryFn: () => data.previewStopAll({}),
    staleTime: Infinity,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  const targets = review.data?.targets ?? [];
  const pauseRoutines = pause && pauseOn;
  const request = stopRequest(targets, pauseRoutines);
  const stops = targets.filter((t) => t.canStop).length;
  const pauses = pauseRoutines ? targets.reduce((n, t) => n + t.routines.length, 0) : 0;
  const routines = targets.reduce((n, t) => n + t.routines.length, 0);

  // Closing the window in the Undo window takes it back.
  useEffect(() => () => clearTimeout(timer.current), []);

  const send = () => {
    setPhase({ kind: "sending" });
    data
      .stopAgents({ agents: request, clientRequestId: crypto.randomUUID(), client: thisClient() })
      .then((res) => setPhase({ kind: "sent", results: res.results }))
      .catch((e: unknown) => setPhase({ kind: "failed", error: e instanceof ConnectError ? e.rawMessage : e instanceof Error ? e.message : "" }))
      .finally(() => void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }));
  };
  const start = () => {
    if (request.length === 0) return;
    if (holdMs <= 0) {
      send();
      return;
    }
    const at = new Date();
    setPhase({ kind: "holding", at, sendAt: new Date(at.getTime() + holdMs) });
    timer.current = setTimeout(send, holdMs);
  };
  const undo = () => {
    clearTimeout(timer.current);
    setPhase({ kind: "review" });
  };

  const working = (botKey: string): boolean | undefined => {
    const b = snap.data?.bots.find((x) => x.botKey === botKey);
    return b ? workingNow(b) : undefined;
  };
  const results = phase.kind === "sent" ? new Map(phase.results.map((r) => [r.botKey, r])) : undefined;
  const at = toDate(review.data?.at);

  return (
    <Dialog labelledBy={titleId} onClose={onClose} className="confirm-dialog stop-all">
      <h2 id={titleId} className="dialog-title" tabIndex={-1} data-autofocus>
        Stop all agents
      </h2>
      {review.isPending ? <p className="confirm-text">Looking at who works now.</p> : null}
      {review.isError ? (
        <p className="conn-error" role="alert">
          Semper could not list who works now. {review.error instanceof ConnectError ? review.error.rawMessage : ""}
        </p>
      ) : null}
      {review.data && targets.length === 0 ? <p className="confirm-text">No agent is working now. Nothing to stop.</p> : null}
      {targets.length > 0 ? (
        <>
          <p className="confirm-text">
            Working now{at ? `, at ${clock(at)}` : ""}. {stopLead(targets.length, stops)}
          </p>
          <ul className="stop-all-list">
            {targets.map((t) => (
              <li key={t.botKey} className="stop-all-item">
                <p className="stop-all-agent">
                  <span className="light-slot">
                    <LightShape state={stopLight(t, results?.get(t.botKey), working(t.botKey))} />
                  </span>
                  <span className="stop-all-name">{t.name || t.botKey}</span>
                  <span className="stop-all-app">{t.appName}</span>
                </p>
                {t.doing ? <p className="stop-all-doing">{t.doing}</p> : null}
                <p className="stop-all-what" role={results ? "status" : undefined}>
                  {results ? stopWords(t, results.get(t.botKey), working(t.botKey)) : t.canStop ? "Semper will stop it." : t.whyNot}
                </p>
                {!t.canStop ? <OpenInApp botKey={t.botKey} botName={t.name} className="text-action" /> : null}
                {t.routines.map((r) => {
                  const st = results?.get(t.botKey)?.pauses.find((p) => p.routineId === r.routineId);
                  const line = st
                    ? st.state === ActionState.REJECTED
                      ? `Not paused: ${st.error.trim().replace(/\.$/, "")}.`
                      : "Asked to pause."
                    : pauseRoutines
                      ? "Semper will pause it."
                      : "Stays on.";
                  return (
                    <p key={r.routineId} className="stop-all-routine">
                      Routine {r.name}
                      {r.schedule ? <span className="stop-all-app"> {r.schedule}</span> : null}: {line}
                    </p>
                  );
                })}
              </li>
            ))}
          </ul>
          {routines > 0 && phase.kind === "review" ? (
            pauseOn ? (
              <label className="stop-all-tick">
                <input type="checkbox" checked={pause} onChange={(e) => setPause(e.target.checked)} />
                Pause their routines too
              </label>
            ) : (
              <p className="ask-hint">Their routines stay on. To pause them from here, turn on pausing routines in Settings, Sending.</p>
            )
          ) : null}
        </>
      ) : null}
      {phase.kind === "review" && request.length > 0 && stopAllLine(snap.data) ? <p className="ask-hint">{stopAllLine(snap.data)}</p> : null}
      {phase.kind === "failed" ? (
        <p className="conn-error" role="alert">
          Nothing was stopped. {phase.error}
        </p>
      ) : null}
      {phase.kind === "holding" ? <HoldLine at={phase.at} sendAt={phase.sendAt} stops={stops} pauses={pauses} onUndo={undo} /> : null}
      <div className="dialog-actions">
        {phase.kind === "sent" || phase.kind === "failed" ? (
          <button type="button" className="button" onClick={onClose}>
            Done
          </button>
        ) : (
          <>
            <button type="button" className="button button-quiet" onClick={onClose}>
              {phase.kind === "holding" ? "Close and undo" : "Cancel"}
            </button>
            {phase.kind === "review" && request.length > 0 ? (
              <button type="button" className="button button-primary" onClick={start}>
                {stops > 0 ? `Stop ${countWords(stops, "agent", "agents")}` : `Pause ${countWords(pauses, "routine", "routines")}`}
              </button>
            ) : null}
          </>
        )}
      </div>
    </Dialog>
  );
}

function HoldLine({ at, sendAt, stops, pauses, onUndo }: { at: Date; sendAt: Date; stops: number; pauses: number; onUndo: () => void }) {
  const now = useCountdownClock(true);
  const left = Math.max(1, Math.ceil((sendAt.getTime() - now.getTime()) / 1000));
  const whole = Math.round((sendAt.getTime() - at.getTime()) / 1000);
  const what = [stops > 0 ? `Stopping ${countWords(stops, "agent", "agents")}` : "", pauses > 0 ? `pausing ${countWords(pauses, "routine", "routines")}` : ""]
    .filter(Boolean)
    .join(" and ");
  const said = what.charAt(0).toUpperCase() + what.slice(1);
  return (
    <p className="ask-line">
      <span aria-hidden="true">
        {said} in {left} s
      </span>
      <span className="sr-only" role="status">
        {said} in {whole} seconds. Undo takes it back.
      </span>
      <button type="button" className="text-action text-action-strong" onClick={onUndo}>
        Undo
      </button>
    </p>
  );
}
