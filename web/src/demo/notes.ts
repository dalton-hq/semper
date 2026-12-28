// Pinned notes on the demo source, answered like the daemon (internal/api/notes.go,
// internal/engine/notes.go): the same checks and sentences, a delivery queued with
// each send that carries a note and settled by how the send went, and an event for
// every change.
import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  NoteDeliveryState,
  NoteSchema,
  NoteScope,
  PinNoteRequestSchema,
  PinNoteResponseSchema,
  RemoveNoteResponseSchema,
  type Bot,
  type Group,
  type Note,
  type NoteDelivery,
  type WatchEventsResponse,
} from "../gen/semper/v1/semper_pb";
import type { SemperData } from "../lib/data";
import { MAX_NOTE, MAX_NOTE_CHARS, MAX_NOTES, noteHad, noteReaches } from "../lib/notes";
import { CREDENTIAL } from "./groups";

interface Options {
  bots: () => readonly Bot[];
  groups: () => readonly Group[];
  emit: (type: string, entity: WatchEventsResponse["entity"]) => void;
  clock: () => Date;
  /** Notes pinned when the demo starts (plain Vite shows one). */
  start?: Note[];
}

function refused(msg: string, code: Code): ConnectError {
  return new ConnectError(msg, code);
}

const tokens = (text: string) => Math.ceil([...text].length / 4);

export function notesDemo(o: Options) {
  let seq = 0;
  let notes: Note[] = [...(o.start ?? [])];
  /** Which send carried which notes, by nonce. */
  const carried = new Map<string, { botKey: string; ids: string[] }>();

  const active = () =>
    notes
      .filter((n) => !n.removedAt && (!n.until || timestampDate(n.until).getTime() > o.clock().getTime()))
      .sort((a, b) => timestampDate(b.pinnedAt!).getTime() - timestampDate(a.pinnedAt!).getTime());

  const put = (n: Note, type: string) => {
    notes = notes.some((x) => x.id === n.id) ? notes.map((x) => (x.id === n.id ? n : x)) : [...notes, n];
    o.emit(type, { case: "note", value: n });
    return n;
  };

  const setDelivery = (n: Note, botKey: string, state: NoteDeliveryState): Note => {
    const at = timestampFromDate(o.clock());
    const d = { botKey, how: "message", at, state } as NoteDelivery;
    return create(NoteSchema, { ...n, deliveries: [...n.deliveries, d] });
  };

  const methods: Pick<SemperData, "pinNote" | "removeNote"> = {
    async pinNote(req) {
      const r = create(PinNoteRequestSchema, req);
      const text = r.text.trim();
      if (!text) throw refused("Write the note first.", Code.InvalidArgument);
      if ([...text].length > MAX_NOTE) throw refused("A note has at most 1,000 characters.", Code.InvalidArgument);
      if (CREDENTIAL.some((re) => re.test(text))) throw refused("This looks like a password or key. Semper does not send those to agents.", Code.InvalidArgument);
      if (r.scope === NoteScope.GROUP) {
        const g = o.groups().find((x) => x.id === r.groupId);
        if (!g) throw refused("There is no such group.", Code.NotFound);
        if (g.archived) throw refused(`${g.name} is archived. Restore it to pin a note for it.`, Code.FailedPrecondition);
      } else if (r.scope === NoteScope.AGENTS) {
        if (r.botKeys.length === 0) throw refused("Pick at least one agent.", Code.InvalidArgument);
        if (r.botKeys.length > 10) throw refused("A note is for at most 10 agents. Pin it for everyone instead.", Code.InvalidArgument);
        for (const k of r.botKeys) if (!o.bots().some((b) => b.botKey === k)) throw refused(`Semper does not know the agent ${k}.`, Code.NotFound);
      } else if (r.scope !== NoteScope.EVERYONE) {
        throw refused("Say who the note is for: everyone, a group or agents.", Code.InvalidArgument);
      }
      if (r.until && timestampDate(r.until).getTime() <= o.clock().getTime()) throw refused("An end date must be in the future.", Code.InvalidArgument);
      const now = active();
      if (now.length >= MAX_NOTES) throw refused("At most 10 notes can be pinned at once. Remove one first.", Code.FailedPrecondition);
      if (now.reduce((c, n) => c + [...n.text].length, [...text].length) > MAX_NOTE_CHARS) {
        throw refused("Pinned notes hold at most 4,000 characters in all. Shorten this one or remove another.", Code.FailedPrecondition);
      }
      seq += 1;
      const n = create(NoteSchema, {
        id: `note_demo-${seq}`,
        text,
        scope: r.scope,
        groupId: r.scope === NoteScope.GROUP ? r.groupId : "",
        botKeys: r.scope === NoteScope.AGENTS ? [...new Set(r.botKeys)] : [],
        until: r.until,
        pinnedAt: timestampFromDate(o.clock()),
        approxTokens: tokens(text),
      });
      return create(PinNoteResponseSchema, { note: put(n, "note.pinned") });
    },
    async removeNote(req) {
      const cur = notes.find((n) => n.id === req.noteId);
      if (!cur) throw refused("There is no such note.", Code.NotFound);
      if (cur.removedAt) return create(RemoveNoteResponseSchema, { note: cur });
      const next = create(NoteSchema, { ...cur, removedAt: timestampFromDate(o.clock()), removedWhy: "removed" });
      return create(RemoveNoteResponseSchema, { note: put(next, "note.removed") });
    },
  };

  return {
    methods,
    /** The notes still pinned, newest first, for the snapshot. */
    active,
    /** Refuses a send whose notes are not in its text or not due for its agent, like the daemon. */
    checkSend(ids: readonly string[], botKey: string, text: string) {
      for (const id of ids) {
        const n = notes.find((x) => x.id === id);
        if (!n || n.removedAt) throw refused("The notes changed since you looked. Look again.", Code.FailedPrecondition);
        if (!text.includes(n.text)) throw refused(`The note "${n.text}" is not in the message.`, Code.InvalidArgument);
        if (!noteReaches(n, botKey, o.groups()) || noteHad(n, botKey)) throw refused("The notes changed since you looked. Look again.", Code.FailedPrecondition);
      }
    },
    /** A send carries its notes to its agent: on their way until it is accepted or refused. */
    queued(ids: readonly string[], botKey: string, nonce: string) {
      if (ids.length === 0) return;
      carried.set(nonce, { botKey, ids: [...ids] });
      for (const id of ids) {
        const n = notes.find((x) => x.id === id);
        if (n) put(setDelivery(n, botKey, NoteDeliveryState.QUEUED), "note.queued");
      }
    },
    /** How the send went: only an accepted one delivers its notes. */
    settled(nonce: string, accepted: boolean) {
      const c = carried.get(nonce);
      if (!c) return;
      carried.delete(nonce);
      for (const id of c.ids) {
        const n = notes.find((x) => x.id === id);
        if (!n) continue;
        const state = accepted ? NoteDeliveryState.DELIVERED : NoteDeliveryState.REJECTED;
        const rest = n.deliveries.filter((d) => !(d.botKey === c.botKey && d.state === NoteDeliveryState.QUEUED));
        put(setDelivery(create(NoteSchema, { ...n, deliveries: rest }), c.botKey, state), accepted ? "note.delivered" : "note.not_delivered");
      }
    },
  };
}
