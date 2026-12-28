import type { Message } from "../gen/semper/v1/semper_pb";
import { clock } from "../lib/time";
import { workLine, type RunWork, type WorkStep } from "../lib/work";

/** A note's element, so search can show a note the fold holds (the thread's messageAnchor). */
function anchor(entryId: string): string {
  return `msg-${entryId}`;
}

function StepSummary({ step, anchors }: { step: WorkStep; anchors: readonly Message[] }) {
  return (
    <>
      {anchors.map((n) => (
        <span key={n.entryId} id={anchor(n.entryId)} className="run-step-anchor" aria-hidden="true" />
      ))}
      <span className="run-step-tool">{step.tool || "A tool"}</span>
      {step.target ? <span className="run-step-target">{step.target}</span> : null}
      {step.failed ? <span className="run-step-failed">failed</span> : null}
      {step.at ? (
        <time className="run-step-time num" dateTime={step.at.toISOString()}>
          {clock(step.at)}
        </time>
      ) : null}
    </>
  );
}

/**
 * One tool call: its name, what it touched, the time. A row for notes the
 * fold holds opens to their words; a step an agent's message made is a
 * plain row, its message stays in the thread.
 */
function StepRow({ step }: { step: WorkStep }) {
  if (step.notes.length === 0) {
    return (
      <li className="run-step">
        <div className="run-step-line">
          <StepSummary step={step} anchors={[]} />
        </div>
      </li>
    );
  }
  return (
    <li className="run-step">
      <details className="run-step-notes">
        <summary className="run-step-line">
          <StepSummary step={step} anchors={step.notes.filter((n) => n.entryId)} />
        </summary>
        {step.notes.map((n) => (
          <p key={n.entryId} className="run-step-note">
            {n.text || "This entry has no text. Semper keeps it as it came."}
          </p>
        ))}
      </details>
    </li>
  );
}

/**
 * Under a run's divider: what it did in one quiet line, "Worked 4 min, 12
 * steps. About 12,400 tokens.", opening to its tool calls as quiet rows
 * (DECISIONS 215, 217). Only what the provider shared; nothing when it
 * shared nothing. Asks and messages are never in it.
 */
export function RunWorkLine({ work }: { work: RunWork | undefined }) {
  if (!work) return null;
  const line = workLine(work);
  if (work.steps.length === 0) {
    return (
      <p className="run-work run-work-plain" title={work.tokenDetail}>
        {line}
        <span className="sr-only">: {work.tokenDetail}</span>
      </p>
    );
  }
  return (
    <details className="run-work">
      <summary>
        <span className="run-work-text">{line}</span>
      </summary>
      <ul className="run-steps" aria-label="Steps">
        {work.steps.map((s, i) => (
          <StepRow key={`${s.entryId}:${i}`} step={s} />
        ))}
      </ul>
      {work.tokenDetail ? <p className="run-work-tokens">Tokens: {work.tokenDetail}</p> : null}
    </details>
  );
}
