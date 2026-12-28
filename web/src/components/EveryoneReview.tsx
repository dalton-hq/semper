import { useId, useMemo, useState } from "react";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import type { Bot, GroupMember, Note, Run } from "../gen/semper/v1/semper_pb";
import { sendable, skipped } from "../lib/groups";
import { plusWords, withNotes } from "../lib/notes";
import { pickupsOf, runWords } from "../lib/official";
import { duration } from "../lib/time";
import { AgentMark } from "./AgentMark";
import { Dialog } from "./Dialog";
import { MAX_PROMPT } from "./Composer";
import { NotesAdded, useLeftOut } from "./NotesAdded";

/** The most agents one message reaches (DECISIONS 050). */
export const EVERYONE_CAP = 10;

interface Props {
  /** Every agent with what a message to it would do now (GetSnapshotResponse.everyone). */
  members: readonly GroupMember[];
  bots: readonly Bot[];
  /** Recent closed runs, for how long these agents' runs take. */
  runs: readonly Run[];
  text: string;
  notesFor: (botKey: string) => Note[];
  /** Agents Suggest found for this text: the cheaper option on the sheet. */
  suggested: readonly string[];
  onSend: (botKeys: string[], perAgent: Record<string, { text: string; noteIds: string[] }>) => void;
  onPinInstead: () => void;
  onSendSuggested: (botKeys: string[]) => void;
  onClose: () => void;
}

/** How long these agents' recent closed runs took on average; undefined with none. */
export function typicalRun(runs: readonly Run[], keys: ReadonlySet<string>): number | undefined {
  const took = runs
    .filter((r) => keys.has(r.botKey) && r.openedAt && r.closedAt)
    .slice(0, 50)
    .map((r) => timestampDate(r.closedAt!).getTime() - timestampDate(r.openedAt!).getTime())
    .filter((ms) => ms >= 0);
  if (took.length === 0) return undefined;
  return took.reduce((a, b) => a + b, 0) / took.length;
}

/**
 * Send to everyone (DECISIONS 111): the review sheet a group
 * send has, for every agent that can get messages. The count and the runs
 * come first, each agent has its own checkbox, the skipped ones say why, an
 * agent whose text differs says so, and the cheaper options are on the
 * sheet. Send starts the one hold and Undo of a message to several agents.
 */
export function EveryoneReview({ members, bots, runs, text, notesFor, suggested, onSend, onPinInstead, onSendSuggested, onClose }: Props) {
  const headingId = useId();
  const ready = useMemo(() => sendable({ members: [...members] }), [members]);
  const skip = useMemo(() => skipped({ members: [...members] }), [members]);
  const [off, setOff] = useState<ReadonlySet<string>>(new Set());
  const [open, setOpen] = useState<string | null>(null);
  const [left, toggleNote] = useLeftOut();
  const byKey = new Map(bots.map((b) => [b.botKey, b]));
  const nameOf = (k: string) => byKey.get(k)?.name ?? k.split(":").pop() ?? k;
  const picked = ready.filter((m) => !off.has(m.botKey)).map((m) => m.botKey);
  const perAgent: Record<string, { text: string; noteIds: string[] }> = {};
  for (const k of picked) {
    const going = notesFor(k).filter((n) => !left.has(n.id));
    perAgent[k] = { text: withNotes(going, text), noteIds: going.map((n) => n.id) };
  }
  // Every note any of these agents would get, once, with who gets it when not all of them.
  const union: Note[] = [];
  const who = new Map<string, string[]>();
  for (const m of ready) {
    for (const n of notesFor(m.botKey)) {
      if (!who.has(n.id)) {
        union.push(n);
        who.set(n.id, []);
      }
      who.get(n.id)!.push(nameOf(m.botKey));
    }
  }
  const forWhom = new Map([...who].filter(([, names]) => names.length < ready.length).map(([id, names]) => [id, `For ${names.join(", ")}`]));
  const tooLong = picked.some((k) => perAgent[k]!.text.length > MAX_PROMPT);
  const avg = typicalRun(runs, new Set(picked));
  const suggestedReady = suggested.filter((k) => ready.some((m) => m.botKey === k));
  const toggle = (k: string) =>
    setOff((cur) => {
      const next = new Set(cur);
      if (next.has(k)) next.delete(k);
      else next.add(k);
      return next;
    });
  const n = picked.length;
  const held = pickupsOf(bots, picked);
  const count = n > held ? ` ${n - held === 1 ? "1 run" : `${n - held} runs`}.` : "";
  const differs = Object.values(perAgent).some((p) => p.noteIds.length > 0);

  return (
    <Dialog labelledBy={headingId} onClose={onClose} className="everyone-review">
      <h2 id={headingId} className="dialog-title">
        {n === ready.length ? `Send to all ${n} agents?${count}` : `Send to ${n} of ${ready.length} agents?${count}`}
      </h2>
      <ul className="review-agents" aria-label="Who gets it">
        {ready.map((m) => {
          const b = byKey.get(m.botKey);
          const extra = notesFor(m.botKey).filter((x) => !left.has(x.id));
          const on = !off.has(m.botKey);
          return (
            <li key={m.botKey} className="review-agent-row">
              <label className="group-member-pick">
                <input type="checkbox" checked={on} onChange={() => toggle(m.botKey)} />
                {b ? <AgentMark bot={b} /> : null}
                {nameOf(m.botKey)}
              </label>
              {m.why ? <span className="review-why">{m.why}</span> : null}
              {on && extra.length > 0 ? (
                <button
                  type="button"
                  className="text-action"
                  aria-expanded={open === m.botKey}
                  aria-label={`${nameOf(m.botKey)} gets ${plusWords(extra.length)}. Show its text`}
                  onClick={() => setOpen((o) => (o === m.botKey ? null : m.botKey))}
                >
                  {plusWords(extra.length)}
                </button>
              ) : null}
              {open === m.botKey && on ? <p className="review-text">{perAgent[m.botKey]?.text}</p> : null}
            </li>
          );
        })}
      </ul>
      {skip.length > 0 ? (
        <ul className="group-review-skipped" aria-label="Skipped">
          {skip.map((m) => (
            <li key={m.botKey}>
              {nameOf(m.botKey)}: {m.why} Skipped.
            </li>
          ))}
        </ul>
      ) : null}
      <p className="review-label">{differs ? "The message:" : n === 1 ? "The message:" : `The message, the same for all ${n}:`}</p>
      <blockquote className="review-message">{text}</blockquote>
      <NotesAdded notes={union} left={left} onToggle={toggleNote} forWhom={forWhom} />
      <p className="review-cost">
        {runWords(n, held)}
        {n > held ? " Semper cannot tell what these runs cost." : ""}
        {avg !== undefined ? ` Recent runs by these agents took ${duration(avg)} on average.` : ""}
      </p>
      {tooLong ? (
        <p className="review-cost" role="alert">
          With its notes, a message is longer than {MAX_PROMPT.toLocaleString("en-US")} characters. Shorten it to send.
        </p>
      ) : null}
      <div className="review-cheaper" aria-label="Cheaper options" role="group">
        <button type="button" className="button button-quiet" onClick={onPinInstead}>
          Pin it as a note instead: 0 runs now
        </button>
        {suggestedReady.length > 0 ? (
          <button type="button" className="button button-quiet" onClick={() => onSendSuggested(suggestedReady)}>
            {suggestedReady.length === 1 ? `Send to the suggested agent, ${nameOf(suggestedReady[0]!)}` : `Send to the ${suggestedReady.length} suggested agents`}
          </button>
        ) : null}
      </div>
      <div className="dialog-actions">
        <button type="button" className="button button-quiet" onClick={onClose}>
          Cancel
        </button>
        <button type="button" className="button button-primary" disabled={n === 0 || tooLong} onClick={() => onSend(picked, perAgent)}>
          Send to {n}
        </button>
      </div>
    </Dialog>
  );
}
