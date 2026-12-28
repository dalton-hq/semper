import type { Interrupt } from "../gen/semper/v1/semper_pb";
import { useOpenChoice } from "../lib/choice";
import { providerOf } from "../lib/handoff";
import { providerName } from "../lib/proto";
import { AskBody, askKeys, useAsk } from "./AskCard";
import { OpenInApp } from "./OpenInApp";

/**
 * A quiet line while the agent waits on a choice: a message now may make the
 * agent drop it. It never blocks the send. With `answers` (the launcher), the choice's answers sit right under it.
 */
export function ChoiceNotice({ botKey, botName, answers = false }: { botKey: string; botName: string; answers?: boolean }) {
  const choice = useOpenChoice(botKey);
  if (!choice.open) return null;
  const line = <p>{botName} is waiting on a choice. A message now may skip it.</p>;
  if (answers && choice.interrupt) {
    return (
      <div className="choice-note choice-answers" role="note">
        {line}
        <NoticeAnswers it={choice.interrupt} botName={botName} />
      </div>
    );
  }
  return (
    <div className="choice-note" role="note">
      {line}
      <OpenInApp botKey={botKey} botName={botName} className="button button-quiet" />
    </div>
  );
}

function NoticeAnswers({ it, botName }: { it: Interrupt; botName: string }) {
  const state = useAsk(it.ask, it, providerName(providerOf(it.botKey)));
  return (
    <div className="choice-answers-body" onKeyDown={askKeys(state)}>
      {it.ask?.prompt ? <p className="choice-prompt">{it.ask.prompt}</p> : null}
      <AskBody state={state} botKey={it.botKey} botName={botName} />
    </div>
  );
}
