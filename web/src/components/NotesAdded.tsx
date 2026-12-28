import { useId, useState } from "react";
import type { Note } from "../gen/semper/v1/semper_pb";
import { addsWords, noteLine } from "../lib/notes";

interface Props {
  /** The pinned notes this message would carry, newest first. */
  notes: readonly Note[];
  /** Notes left out of this message: they wait for the next one. */
  left: ReadonlySet<string>;
  onToggle: (noteId: string) => void;
  /** With several agents: who each note goes to, when not all of them. */
  forWhom?: ReadonlyMap<string, string>;
}

/**
 * "Adds 1 note" above a composer (DECISIONS 110): the pinned
 * notes that go above this message, before it goes. It opens to the exact
 * lines each agent gets, and Remove leaves a note out of this message only;
 * it then waits for the next one.
 */
export function NotesAdded({ notes, left, onToggle, forWhom }: Props) {
  const [open, setOpen] = useState(false);
  const listId = useId();
  if (notes.length === 0) return null;
  const going = notes.filter((n) => !left.has(n.id));
  const summary =
    going.length === 0
      ? `${notes.length === 1 ? "The note waits" : "The notes wait"} for your next message.`
      : going.length === 1
        ? `${addsWords(1)}: ${going[0]!.text}`
        : `${addsWords(going.length)} above your message.`;
  return (
    <div className="notes-added">
      <button type="button" className="notes-added-summary" aria-expanded={open} aria-controls={listId} onClick={() => setOpen((o) => !o)}>
        {summary}
      </button>
      {open ? (
        <ul className="notes-added-list" id={listId} aria-label="Notes above this message">
          {notes.map((n) => {
            const off = left.has(n.id);
            return (
              <li key={n.id} className="notes-added-row">
                <p className="notes-added-line" data-off={off || undefined}>
                  {noteLine(n)}
                </p>
                {forWhom?.get(n.id) ? <span className="notes-added-who">{forWhom.get(n.id)}</span> : null}
                <button
                  type="button"
                  className="text-action"
                  aria-label={off ? `Put back the note ${n.text}` : `Remove the note ${n.text} from this message`}
                  onClick={() => onToggle(n.id)}
                >
                  {off ? "Put back" : "Remove"}
                </button>
              </li>
            );
          })}
        </ul>
      ) : null}
    </div>
  );
}

/** The left-out notes of one composer, and the toggle. */
export function useLeftOut(): [ReadonlySet<string>, (id: string) => void, () => void] {
  const [left, setLeft] = useState<ReadonlySet<string>>(new Set());
  const toggle = (id: string) =>
    setLeft((cur) => {
      const next = new Set(cur);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  return [left, toggle, () => setLeft(new Set())];
}
