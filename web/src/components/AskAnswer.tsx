import type { ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import type { AnswerRow, LocalAnswer } from "../gen/semper/v1/semper_pb";
import { rowLight, rowLink } from "../lib/ask";
import { useSnapshot } from "../lib/data";
import { LIGHT_WORDS } from "../lib/lights";
import { saysHost, shownHost } from "../lib/links";
import { AgentMark } from "./AgentMark";
import { LightShape } from "./Light";

/**
 * An Ask Semper answer under the box: a title that says what
 * Semper answered, one row per item with its light and its agent, each
 * leading to its run, its thread or what it made, and the coverage line.
 * Lists, not prose: every line comes from what Semper holds.
 */
interface Props {
  answer: LocalAnswer;
  onAskAgents: () => void;
  /** Pin as a note: each agent gets the words with your next message to it. */
  onPinNote?: () => void;
  /** Send to everyone, after a review. */
  onEveryone?: () => void;
  /** Suggested agents, for an answer Semper could not give. */
  suggestions?: ReactNode;
  /** When the rules found no agent: "No clear match. Pick agents yourself." */
  noMatch?: string;
  /** Under the coverage line: the offer to set up a model (DECISIONS 159). */
  modelLine?: ReactNode;
  /** Above the title: why the model did not answer, so this is the rules' answer (DECISIONS 159). */
  notice?: ReactNode;
}

export function AskAnswer({ answer, onAskAgents, onPinNote, onEveryone, suggestions, noMatch, modelLine, notice }: Props) {
  return (
    <section className="ask-answer" aria-label={answer.understood ? answer.title : "Semper could not answer"} aria-live="polite">
      {notice}
      <h2 className="ask-title">{answer.title}</h2>
      {answer.rows.length === 0 ? (
        answer.understood ? <p className="ask-empty">{answer.empty}</p> : null
      ) : (
        <AnswerRows rows={answer.rows} label={answer.understood ? "Answer" : "Runs that match your words"} />
      )}
      <p className="ask-coverage">{answer.coverage}</p>
      {modelLine}
      {suggestions}
      {noMatch ? <p className="ask-empty">{noMatch}</p> : null}
      <AskInstead onAskAgents={onAskAgents} onPinNote={onPinNote} onEveryone={onEveryone} />
    </section>
  );
}

/** "Not what you meant? Ask agents instead", with Pin as a note and Send to everyone. */
export function AskInstead({ onAskAgents, onPinNote, onEveryone }: Pick<Props, "onAskAgents" | "onPinNote" | "onEveryone">) {
  return (
    <p className="ask-instead">
      Not what you meant?{" "}
      <button type="button" className="text-action" onClick={onAskAgents}>
        Ask agents instead
      </button>
      {onPinNote ? (
        <>
          {" "}
          <button type="button" className="text-action" onClick={onPinNote}>
            Pin as a note
          </button>
        </>
      ) : null}
      {onEveryone ? (
        <>
          {" "}
          <button type="button" className="text-action" onClick={onEveryone}>
            Send to everyone
          </button>
        </>
      ) : null}
    </p>
  );
}

/**
 * Rows of an answer: each with its light and its agent, leading to its run,
 * its thread or what it made. Every line comes from what Semper holds.
 */
export function AnswerRows({ rows, label }: { rows: readonly AnswerRow[]; label: string }) {
  const snap = useSnapshot();
  const bots = new Map((snap.data?.bots ?? []).map((b) => [b.botKey, b]));
  return (
    <ul className="ask-rows" aria-label={label}>
      {rows.map((r, i) => {
        const bot = bots.get(r.botKey);
        const light = rowLight(r);
        const link = rowLink(r);
        // A row's words are the agent's, so one that opens the web says where it goes, as links in a message do.
        const host = link.kind === "url" && !saysHost(r.text, link.url) ? shownHost(link.url) : "";
        const body = (
          <>
            <span className="light-slot">
              <LightShape state={light} />
            </span>
            <span className="ask-row-agent">
              {bot ? <AgentMark bot={bot} /> : null}
              {bot?.name ?? r.botKey.split(":").pop()}
            </span>
            <span className="ask-row-text">
              {r.text}
              {r.count > 1 ? <span className="ask-row-count num">, {r.count} like this</span> : null}
              {host ? (
                <>
                  {" "}
                  <span className="link-host">{host}</span>
                </>
              ) : null}
            </span>
            <span className="sr-only">, {LIGHT_WORDS[light]}</span>
          </>
        );
        return (
          <li key={`${r.runId}-${r.interruptId}-${r.url}-${i}`} className="ask-row">
            {link.kind === "url" ? (
              <a className="ask-row-link" href={link.url} target="_blank" rel="noopener noreferrer">
                {body}
              </a>
            ) : link.kind === "run" ? (
              <Link className="ask-row-link" to="/run/$runId" params={{ runId: link.runId }}>
                {body}
              </Link>
            ) : (
              <Link className="ask-row-link" to="/agent/$botKey" params={{ botKey: link.botKey }}>
                {body}
              </Link>
            )}
          </li>
        );
      })}
    </ul>
  );
}
