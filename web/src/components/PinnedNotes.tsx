import { useId, useState } from "react";
import type { GetSnapshotResponse, Note } from "../gen/semper/v1/semper_pb";
import { useRemoveNote, useSnapshot } from "../lib/data";
import { noteActive, noteSize, notesTotal, pinnedWords, reachOf, reachSummary, scopeKeys, scopeWords } from "../lib/notes";
import { useNow } from "../lib/now";
import { Dialog } from "./Dialog";

const REMOVED = "Note removed. Runs already going may still use it.";

/** The notes still pinned, newest first, as the snapshot has them. */
export function activeNotes(snap: GetSnapshotResponse | undefined, now: Date): Note[] {
  return (snap?.notes ?? []).filter((n) => noteActive(n, now));
}

/** One note: its text, who it is for, its size, and who has had it. */
function NoteItem({ n, snap, now, onRemoved }: { n: Note; snap: GetSnapshotResponse; now: Date; onRemoved: () => void }) {
  const remove = useRemoveNote();
  const [open, setOpen] = useState(false);
  const listId = useId();
  const names = new Map(snap.bots.map((b) => [b.botKey, b.name]));
  const keys = scopeKeys(
    n,
    snap.everyone.map((m) => m.botKey),
    snap.groups,
  );
  const reach = reachOf(n, keys, now);
  return (
    <li className="note-item">
      <p className="note-text">{n.text}</p>
      <p className="note-meta num">
        <span>{scopeWords(n, names, snap.groups)}</span>
        <span>{pinnedWords(n, now)}</span>
        <span>{noteSize(n)}</span>
      </p>
      <p className="note-reach">
        {reachSummary(n, keys, now)}{" "}
        {keys.length > 0 ? (
          <button type="button" className="text-action" aria-expanded={open} aria-controls={listId} onClick={() => setOpen((o) => !o)}>
            {open ? "Hide agents" : "Show agents"}
          </button>
        ) : null}
      </p>
      {open ? (
        <ul className="note-agents" id={listId} aria-label="Who has this note">
          {reach.map((r) => (
            <li key={r.botKey}>
              <span className="note-agent">{names.get(r.botKey) ?? r.botKey.split(":").pop()}</span> {r.words}
            </li>
          ))}
        </ul>
      ) : null}
      <div className="note-actions">
        <button
          type="button"
          className="button button-quiet"
          aria-label={`Remove the note ${n.text}`}
          disabled={remove.isPending}
          onClick={() => remove.mutate(n.id, { onSuccess: onRemoved })}
        >
          Remove note
        </button>
        {remove.error ? (
          <span className="note-error" role="alert">
            Semper could not remove it: {remove.error instanceof Error ? remove.error.message : "try again"}.
          </span>
        ) : null}
      </div>
    </li>
  );
}

/** A list of notes, each with Remove, and the line after one is removed. */
export function NoteList({ notes, label }: { notes: readonly Note[]; label: string }) {
  const snap = useSnapshot();
  const now = useNow();
  const [removed, setRemoved] = useState(false);
  if (!snap.data) return null;
  return (
    <>
      {removed ? (
        <p className="note-removed" role="status">
          {REMOVED}
        </p>
      ) : null}
      {notes.length > 0 ? (
        <ul className="note-list" aria-label={label}>
          {notes.map((n) => (
            <NoteItem key={n.id} n={n} snap={snap.data!} now={now} onRemoved={() => setRemoved(true)} />
          ))}
        </ul>
      ) : null}
    </>
  );
}

/**
 * The quiet line at the top of the Inbox, "2 pinned notes", and the list it
 * opens: each note with who it is for and who has had it.
 * Shown only while a note is pinned.
 */
export function PinnedNotesLine() {
  const snap = useSnapshot();
  const now = useNow();
  const [open, setOpen] = useState(false);
  const headingId = useId();
  const notes = activeNotes(snap.data, now);
  if (notes.length === 0 && !open) return null;
  return (
    <>
      {notes.length > 0 ? (
        <p className="pinned-line">
          <button type="button" className="text-action" aria-haspopup="dialog" onClick={() => setOpen(true)}>
            {notes.length === 1 ? "1 pinned note" : `${notes.length} pinned notes`}
          </button>
        </p>
      ) : null}
      {open ? (
        <Dialog labelledBy={headingId} onClose={() => setOpen(false)} className="notes-dialog">
          <h2 id={headingId} className="dialog-title">
            Pinned notes
          </h2>
          <p className="notes-intro">Each agent gets a note with your next message to it from Semper. Nothing is sent on its own.</p>
          <NoteList notes={notes} label="Pinned notes" />
          {notes.length > 0 ? <p className="notes-total num">{notesTotal(notes)}</p> : <p className="calm">No notes are pinned.</p>}
          <div className="dialog-actions">
            <button type="button" className="button" onClick={() => setOpen(false)}>
              Close
            </button>
          </div>
        </Dialog>
      ) : null}
    </>
  );
}
