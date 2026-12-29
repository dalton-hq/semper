// The box on every open ask that takes words (DECISIONS 167): say what to
// change, right on the card. Asking for changes turns this version down: where
// the ask has a no (a draft's Discard, a card's Deny, a choice's Skip), the
// words go with it as the ask's answer, held with Undo like any answer, and
// the agent comes back with a new version. Where it has none (a secret, a
// hand-off), the words go as a reply beside it, through the one send path,
// and the ask stays open.
import { useId, useRef, type FormEvent, type KeyboardEvent } from "react";
import { AskAction } from "../gen/semper/v1/semper_pb";
import { useDraft } from "../lib/drafts";
import { useCountdownClock } from "../lib/now";
import { sendWords, type PendingSend } from "../lib/pending";
import { useSends } from "../lib/sends";
import { clock } from "../lib/time";
import type { AskState } from "./AskCard";
import { useAutosize, useListKeys } from "./Composer";
import { LightShape } from "./Light";

/** The longest words the box takes, like a typed answer (AnswerAskRequest.text). */
export const CHANGE_MAX = 4000;

/** Where the box keeps what you type, per ask, while the tab is open; Undo puts it back there. */
export function changeDraftKey(askId: string): string {
  return `ask:${askId}`;
}

/** Finds the box inside a card, for R. */
export const CHANGE_BOX = "[data-ask-change]";

interface Props {
  state: AskState;
  botKey: string;
  botName: string;
  /** reply: a message that replies to the ask. change: the ask's no, with the words. */
  mode: "reply" | "change";
}

/** What a change says, per ask kind: its button, and the line while it waits out Undo. */
function changeWords(kind: string): { button: string; holding: string } {
  switch (kind) {
    case "email_draft":
      return { button: "Discard and reply", holding: "Discarding the draft and sending your changes" };
    case "choice":
    case "connect":
    case "sign_in":
      return { button: "Skip and reply", holding: "Skipping it and sending your changes" };
    default:
      return { button: "Deny and reply", holding: "Denying it and sending your changes" };
  }
}

export function AskChange({ state, botKey, botName, mode }: Props) {
  const ask = state.interrupt?.ask;
  const entryId = ask?.entryId ?? "";
  const draftKey = changeDraftKey(state.interrupt?.id ?? entryId);
  const [text, setText] = useDraft(draftKey);
  const sends = useSends(botKey);
  const ref = useRef<HTMLTextAreaElement>(null);
  const id = useId();
  useAutosize(ref, text);
  const listKey = useListKeys(ref, text, setText);
  const words = text.trim();
  const label = `Tell ${botName} what to change`;
  // Your latest reply to this ask from this tab, while Semper still has it.
  const mine = mode === "reply" ? sends.pending.filter((p) => p.replyToEntryId === entryId && entryId !== "").at(-1) : undefined;
  const busy = mine?.phase === "holding" || mine?.phase === "sending";
  const canSend = words !== "" && [...words].length <= CHANGE_MAX && !busy;

  const said = changeWords(ask?.kind ?? "");
  const send = () => {
    if (!canSend) return;
    if (mode === "change") {
      // The answer holds with Undo like any other; the words stay here until it lands.
      state.answer({ action: AskAction.CHANGE, values: [], label: said.holding, text: words });
      return;
    }
    sends.send(words, entryId, { draftKey });
    setText("");
  };
  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (listKey(e)) return;
    if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault();
      send();
    }
  };
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    send();
  };

  return (
    <div className="ask-change">
      {mine ? <ReplyStatus p={mine} onUndo={sends.undo} onSendNow={sends.sendNow} onRetry={sends.retry} /> : null}
      <form className="ask-change-form" onSubmit={onSubmit}>
        <label htmlFor={id} className="sr-only">
          {label}
        </label>
        <textarea
          id={id}
          ref={ref}
          className="input ask-change-input"
          data-ask-change=""
          rows={1}
          value={text}
          maxLength={CHANGE_MAX}
          placeholder={label}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={onKeyDown}
        />
        <button type="submit" className="button button-quiet ask-change-send" disabled={!canSend}>
          {mode === "change" ? said.button : "Reply"}
        </button>
      </form>
    </div>
  );
}

/** Your reply to this ask: held with Undo, on its way, sent with its words, or why it did not go. */
function ReplyStatus({ p, onUndo, onSendNow, onRetry }: { p: PendingSend; onUndo: (key: string) => void; onSendNow: (key: string) => void; onRetry: (key: string) => void }) {
  const now = useCountdownClock(p.phase === "holding");
  switch (p.phase) {
    case "holding": {
      const left = p.sendAt ? Math.max(1, Math.ceil((p.sendAt.getTime() - now.getTime()) / 1000)) : 0;
      const whole = p.sendAt ? Math.round((p.sendAt.getTime() - p.at.getTime()) / 1000) : 0;
      return (
        <p className="ask-line">
          <span aria-hidden="true">Sending in {left} s</span>
          <span className="sr-only" role="status">
            Sending your reply in {whole} seconds. Undo takes it back.
          </span>
          <button type="button" className="text-action text-action-strong" onClick={() => onUndo(p.key)}>
            Undo
          </button>
          <button type="button" className="text-action" onClick={() => onSendNow(p.key)}>
            Send now
          </button>
        </p>
      );
    }
    case "sending":
      return (
        <p className="ask-line">
          <span className="light-slot">
            <LightShape state="working" />
          </span>
          Sending your reply
        </p>
      );
    case "unknown":
      return <p className="ask-line" role="alert">{sendWords(p)}</p>;
    case "failed":
      return (
        <p className="ask-line" role="alert">
          <span>{p.error || "Your reply did not go."}</span>
          <button type="button" className="text-action text-action-strong" onClick={() => onRetry(p.key)}>
            Try again
          </button>
        </p>
      );
    case "sent":
      return (
        <p className="ask-change-said">
          <span className="ask-change-when">You replied at {clock(p.at)}:</span> <span className="ask-change-words">{p.text}</span>
        </p>
      );
  }
}
