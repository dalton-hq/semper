// The verbs that act on an agent beyond sending and answering (DECISIONS 077
// to 079): Stop in the thread's top bar and a rating on a run. Routines have
// their own section in Details (Routines.tsx) and use the same hold and lines.
// Each waits out the Undo window, then goes once; past tense only for what
// Semper saw (DESIGN 9).
import { useQueryClient } from "@tanstack/react-query";
import { BotHealth, RunRating, RunState, Verb, type Bot, type Run } from "../gen/semper/v1/semper_pb";
import { useActing, useVerb, type VerbCall } from "../lib/acting";
import { queryKeys, useSemper, useSnapshot } from "../lib/data";
import { keepGoingOf, stopLine } from "../lib/keepGoing";
import { useCountdownClock } from "../lib/now";
import { providerName } from "../lib/proto";
import { providerVerbs, secondsLeft, verbLine, verbShown, type LocalVerb } from "../lib/verbs";
import { thisClient } from "../lib/desktop";

/** The verbs a provider's agents allow now. */
export function useProviderVerbs(provider: string): readonly Verb[] {
  const snap = useSnapshot();
  return providerVerbs(snap.data?.providers, provider);
}

/** "Stopping in 4 s", with Undo; screen readers hear it once. */
export function Holding({ v, what, onUndo }: { v: LocalVerb; what: string; onUndo: () => void }) {
  const now = useCountdownClock(true);
  const whole = v.sendAt ? Math.round((v.sendAt.getTime() - v.at.getTime()) / 1000) : 0;
  return (
    <span className="verb-line">
      <span aria-hidden="true">
        {v.doing} in {secondsLeft(v, now)} s
      </span>
      <span className="sr-only" role="status">
        {what} in {whole} seconds. Undo takes it back.
      </span>
      <button type="button" className="text-action text-action-strong" onClick={onUndo}>
        Undo
      </button>
    </span>
  );
}

/** A verb's line once it went: on its way, taken, refused or unclear. */
export function Settled({ v, sent, refused, provider }: { v: LocalVerb; sent: string; refused: string; provider: string }) {
  const now = useCountdownClock(v.phase === "delivered");
  if (!verbShown(v, now)) return null;
  return (
    <span className="verb-line" role="status" data-tone={v.phase === "rejected" || v.phase === "unknown" ? "alert" : undefined}>
      {verbLine(v, sent, refused, provider)}
    </span>
  );
}

/**
 * Stop, in the thread's top bar while the agent works (DECISIONS 078). It
 * waits out the Undo window, then asks the provider to stop the turn once.
 */
export function StopButton({ bot, run }: { bot: Bot; run: Run | undefined }) {
  const verbs = useProviderVerbs(bot.provider);
  const { data } = useSemper();
  const snap = useSnapshot();
  const acting = useActing();
  const queryClient = useQueryClient();
  const key = `stop:${bot.botKey}`;
  const v = useVerb(key);
  const provider = providerName(bot.provider);
  const working = bot.running || bot.health === BotHealth.WORKING;
  // Stop turns Keep going off too (DECISIONS 291): it says so before and while it waits.
  const alsoOff = stopLine(keepGoingOf(snap.data, bot.botKey));
  if (!verbs.includes(Verb.STOP) || bot.isGroup || bot.gone) return null;
  if (v?.phase === "holding") return <Holding v={v} what={alsoOff ? `Stopping ${bot.name} and turning Keep going off` : `Stopping ${bot.name}`} onUndo={() => acting.undo(key)} />;
  if (v && !working) return <Settled v={v} sent="Stop sent." refused="Not stopped" provider={provider} />;
  if (!working) return null;
  const runId = run && run.state === RunState.RUNNING ? run.id : "";
  const call: VerbCall = (id) => data.stopRun({ botKey: bot.botKey, runId, clientRequestId: id, client: thisClient() }).then((r) => r.status);
  return (
    <span className="verb-stop">
      {v ? <Settled v={v} sent="Stop sent." refused="Not stopped" provider={provider} /> : null}
      <button
        type="button"
        className="button button-quiet"
        title={`Stop what ${bot.name} is doing now. You have a moment to undo it.${alsoOff ? ` ${alsoOff}` : ""}`}
        onClick={() => acting.start(key, Verb.STOP, "Stopping", call, () => void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }))}
      >
        Stop
      </button>
    </span>
  );
}

const RATING_WORDS: Record<RunRating, string> = {
  [RunRating.UNSPECIFIED]: "",
  [RunRating.GOOD]: "good",
  [RunRating.NOT_GOOD]: "not good",
};

/**
 * Good or not good on a run's report (DECISIONS 077): kept in Semper, and
 * sent to the provider's own vote when it has one.
 */
export function RateRun({ run }: { run: Run }) {
  const provider = run.botKey.split(":")[0] ?? "";
  const verbs = useProviderVerbs(provider);
  const { data } = useSemper();
  const acting = useActing();
  const queryClient = useQueryClient();
  const key = `rate:${run.id}`;
  const v = useVerb(key);
  const name = providerName(provider);
  const sends = verbs.includes(Verb.RATE);
  const rate = (rating: RunRating) => {
    const call: VerbCall = (id) => data.rateRun({ runId: run.id, rating, clientRequestId: id }).then((r) => r.status);
    acting.start(key, Verb.RATE, `Rating it ${RATING_WORDS[rating]}`, call, () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.runs(run.botKey) });
      void queryClient.invalidateQueries({ queryKey: queryKeys.run(run.id) });
    });
  };
  const holding = v?.phase === "holding";
  return (
    <div className="run-rate" role="group" aria-label="Rate this run">
      {holding ? (
        <Holding v={v} what={v.doing} onUndo={() => acting.undo(key)} />
      ) : (
        <>
          {[RunRating.GOOD, RunRating.NOT_GOOD].map((r) => (
            <button key={r} type="button" className="text-action" aria-pressed={run.rating === r} onClick={() => run.rating !== r && rate(r)}>
              {r === RunRating.GOOD ? "Good" : "Not good"}
            </button>
          ))}
          {v ? (
            <Settled v={v} sent={`Rated ${RATING_WORDS[run.rating]}.`} refused={`Kept in Semper. Not sent to ${name}`} provider={name} />
          ) : run.rating !== RunRating.UNSPECIFIED ? (
            <span className="verb-line">{sends ? `Rated ${RATING_WORDS[run.rating]}.` : `Rated ${RATING_WORDS[run.rating]}. Kept in Semper.`}</span>
          ) : null}
        </>
      )}
    </div>
  );
}
