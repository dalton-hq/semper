// A run's asks in one review (DECISIONS 206): each with its details and
// what saying yes does, then one Approve and one Deny that answer each
// exactly as shown, after the Undo window. Nothing is approved ahead.
import { AskAction, type Interrupt } from "../gen/semper/v1/semper_pb";
import { useAnswers } from "../lib/answers";
import { batchButton } from "../lib/askBatch";
import { unsaid } from "../lib/askDetails";
import { riskLine } from "../lib/asks";
import { useCountdownClock } from "../lib/now";
import { AskDetails } from "./AskDetails";
import { LightShape } from "./Light";

interface Props {
  asks: readonly Interrupt[];
  botName: string;
  /** Back to answering them one at a time. */
  onOneByOne?: () => void;
}

export function AskBatch({ asks, botName, onOneByOne }: Props) {
  const { all, answerAll, undo } = useAnswers();
  const ids = new Set(asks.map((i) => i.id));
  const held = all.filter((a) => a.together && a.phase === "holding" && ids.has(a.interruptId));
  const refused = all.find((a) => a.together && a.phase === "rejected" && ids.has(a.interruptId));
  const n = asks.length;
  return (
    <div className="ask-batch" role="group" aria-label={`${botName}'s ${n} asks in this run`}>
      <p className="ask-batch-head">
        <span className="light-slot">
          <LightShape state="needs" />
        </span>
        <span>{n} asks in this run wait for a yes or no</span>
      </p>
      {refused ? (
        <p className="ask-note" role="alert">
          Not answered: {refused.error.trim().replace(/\.$/, "") || "Semper refused it"}. Nothing was sent.
        </p>
      ) : null}
      <ol className="ask-batch-list">
        {asks.map((it) => {
          const risk = riskLine(it.ask?.risk);
          const what = it.ask?.prompt || it.title;
          return (
            <li key={it.id} className="ask-batch-item">
              <p className="ask-batch-what">{what}</p>
              <AskDetails details={unsaid(it.ask, what)} />
              {risk ? <p className="ask-risk">{risk}</p> : null}
            </li>
          );
        })}
      </ol>
      {held.length > 0 ? (
        <BatchHold n={held.length} sendAt={held[0]!.sendAt} at={held[0]!.at} approve={held[0]!.action === AskAction.APPROVE} onUndo={() => undo(held[0]!.interruptId)} />
      ) : (
        <div className="ask-send">
          <button type="button" className="button button-primary" onClick={() => answerAll(asks, AskAction.APPROVE)}>
            {batchButton(AskAction.APPROVE, n)}
          </button>
          <button type="button" className="button" onClick={() => answerAll(asks, AskAction.DENY)}>
            {batchButton(AskAction.DENY, n)}
          </button>
          {onOneByOne ? (
            <button type="button" className="text-action" onClick={onOneByOne}>
              One at a time
            </button>
          ) : null}
        </div>
      )}
      <p className="ask-hint">Each is answered exactly as shown. This answers these {n} only, never the ones that come later.</p>
    </div>
  );
}

function BatchHold({ n, sendAt, at, approve, onUndo }: { n: number; sendAt?: Date; at: Date; approve: boolean; onUndo: () => void }) {
  const now = useCountdownClock(true);
  const left = sendAt ? Math.max(1, Math.ceil((sendAt.getTime() - now.getTime()) / 1000)) : 0;
  const whole = sendAt ? Math.round((sendAt.getTime() - at.getTime()) / 1000) : 0;
  const verb = approve ? "Approving" : "Denying";
  return (
    <p className="ask-line">
      <span aria-hidden="true">
        {verb} {n} in {left} s
      </span>
      <span className="sr-only" role="status">
        {verb} {n} asks in {whole} seconds. Undo takes them all back.
      </span>
      <button type="button" className="text-action text-action-strong" onClick={onUndo}>
        Undo
      </button>
    </p>
  );
}
