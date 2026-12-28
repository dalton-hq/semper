import type { ReactNode } from "react";
import type { ModelAsk } from "../lib/askModel";
import { AnswerRows, AskAnswer, AskInstead } from "./AskAnswer";
import { LightShape } from "./Light";

/**
 * Ask Semper's answer in words (DECISIONS 159, DESIGN 7.2): while the model
 * reads, a working light and what it reads; the answer as it is written;
 * then a few sentences, the rows it rests on (each leading to its run,
 * message, ask or output), and who answered with about how many tokens.
 * When no model answered, the rules' answer with one line saying why.
 */
interface Props {
  state: ModelAsk;
  onAskAgents: () => void;
  onPinNote?: () => void;
  onEveryone?: () => void;
  /** Under a rules answer when no model is set up: the offer to set one up. */
  offer?: ReactNode;
}

export function ModelAnswer({ state, onAskAgents, onPinNote, onEveryone, offer }: Props) {
  if (state.phase === "failed") {
    return (
      <p className="launcher-hint" role="alert">
        Semper could not answer: {state.error || "try again"}.
      </p>
    );
  }
  if (state.phase === "asking") {
    return (
      <section className="ask-answer ask-model-answer" aria-label="Semper is answering" aria-busy="true" aria-live="polite">
        {state.progress ? (
          <p className="ask-progress">
            <span className="light-slot">
              <LightShape state="working" />
            </span>
            {state.progress}
          </p>
        ) : null}
        {state.draft ? <p className="ask-prose">{state.draft}</p> : null}
      </section>
    );
  }
  const a = state.answer;
  if (!a) return null;
  if (a.local) {
    return (
      <AskAnswer
        answer={a.local}
        notice={a.fallback ? <p className="ask-fallback">{a.fallback}</p> : undefined}
        modelLine={a.fallback ? undefined : offer}
        onAskAgents={onAskAgents}
        onPinNote={onPinNote}
        onEveryone={onEveryone}
      />
    );
  }
  return (
    <section className="ask-answer ask-model-answer" aria-label="Semper's answer" aria-live="polite">
      <p className="ask-prose">{a.text}</p>
      {a.sources.length > 0 ? <AnswerRows rows={a.sources} label="Sources" /> : null}
      <p className="ask-coverage">{a.byline}</p>
      <AskInstead onAskAgents={onAskAgents} onPinNote={onPinNote} onEveryone={onEveryone} />
    </section>
  );
}
