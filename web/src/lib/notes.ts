// Pinned notes (DECISIONS 110): which notes go
// with the next message to an agent, the exact lines that go above it, and
// the words the composer and the notes list use. Pure: "now" is passed in.
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { NoteDeliveryState, NoteScope, type Group, type Note } from "../gen/semper/v1/semper_pb";
import { dayClock, shortDate } from "./time";

/** The caps the daemon holds notes to. */
export const MAX_NOTES = 10;
export const MAX_NOTE_CHARS = 4000;
export const MAX_NOTE = 1000;

/** True while a note still goes with messages: not removed, and its end not reached. */
export function noteActive(n: Note, now: Date): boolean {
  if (n.removedAt) return false;
  return !n.until || timestampDate(n.until).getTime() > now.getTime();
}

/** True when an agent is in a note's scope. A group note reaches the group's members as they are now. */
export function noteReaches(n: Note, botKey: string, groups: readonly Group[]): boolean {
  switch (n.scope) {
    case NoteScope.EVERYONE:
      return true;
    case NoteScope.GROUP:
      return groups.find((g) => g.id === n.groupId)?.members.some((m) => m.botKey === botKey) ?? false;
    case NoteScope.AGENTS:
      return n.botKeys.includes(botKey);
  }
  return false;
}

/** True when an agent has had a note: a send carried it, and was not refused or unclear. */
export function noteHad(n: Note, botKey: string): boolean {
  return n.deliveries.some((d) => d.botKey === botKey && (d.state === NoteDeliveryState.QUEUED || d.state === NoteDeliveryState.DELIVERED));
}

/** The key of a note on its way to an agent in a send this browser still holds or sends. */
export function onTheWayKey(noteId: string, botKey: string): string {
  return `${noteId}\u0000${botKey}`;
}

const pinned = (n: Note) => (n.pinnedAt ? timestampDate(n.pinnedAt).getTime() : 0);

/** The notes an agent gets with the next message to it, newest first. */
export function notesFor(notes: readonly Note[], botKey: string, groups: readonly Group[], now: Date, onTheWay: ReadonlySet<string> = new Set()): Note[] {
  return notes
    .filter((n) => noteActive(n, now) && noteReaches(n, botKey, groups) && !noteHad(n, botKey) && !onTheWay.has(onTheWayKey(n.id, botKey)))
    .sort((a, b) => pinned(b) - pinned(a) || b.id.localeCompare(a.id));
}

/** "Note pinned in Semper on 14 Nov: Freeze deploys until Monday." */
export function noteLine(n: Note): string {
  const at = n.pinnedAt ? shortDate(timestampDate(n.pinnedAt)) : "";
  return `Note pinned in Semper on ${at}: ${n.text}`;
}

/** The text an agent gets: each note on its own line, then a blank line, then the message. */
export function withNotes(notes: readonly Note[], text: string): string {
  if (notes.length === 0) return text;
  return `${notes.map(noteLine).join("\n")}\n\n${text}`;
}

/** "Adds 1 note", "Adds 2 notes". */
export function addsWords(count: number): string {
  return count === 1 ? "Adds 1 note" : `Adds ${count} notes`;
}

/** "plus 1 note", for one agent's row in a review. */
export function plusWords(count: number): string {
  return count === 1 ? "plus 1 note" : `plus ${count} notes`;
}

/** "about 7 tokens". */
export function noteSize(n: Note): string {
  return n.approxTokens === 1 ? "about 1 token" : `about ${n.approxTokens} tokens`;
}

/** "2 notes, about 15 tokens in all. At most 10 notes and 4,000 characters." */
export function notesTotal(notes: readonly Note[]): string {
  const tokens = notes.reduce((t, n) => t + n.approxTokens, 0);
  const count = notes.length === 1 ? "1 note" : `${notes.length} notes`;
  return `${count}, about ${tokens} tokens in all. At most ${MAX_NOTES} notes and ${MAX_NOTE_CHARS.toLocaleString("en-US")} characters.`;
}

function namesInWords(names: readonly string[]): string {
  if (names.length <= 1) return names[0] ?? "";
  return `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
}

/** "For everyone", "For Launch team", "For blog and triage". */
export function scopeWords(n: Note, names: ReadonlyMap<string, string>, groups: readonly Group[]): string {
  switch (n.scope) {
    case NoteScope.EVERYONE:
      return "For everyone";
    case NoteScope.GROUP: {
      const g = groups.find((x) => x.id === n.groupId);
      return g ? `For ${g.name}` : "For a group Semper no longer has";
    }
    default:
      return `For ${namesInWords(n.botKeys.map((k) => names.get(k) ?? k.split(":").pop() ?? k))}`;
  }
}

/** The agents a note is for now: every agent for everyone, a group's members, or the ones picked. */
export function scopeKeys(n: Note, everyone: readonly string[], groups: readonly Group[]): string[] {
  switch (n.scope) {
    case NoteScope.EVERYONE:
      return [...everyone];
    case NoteScope.GROUP:
      return groups.find((g) => g.id === n.groupId)?.members.map((m) => m.botKey) ?? [];
    default:
      return [...n.botKeys];
  }
}

export interface NoteReach {
  botKey: string;
  sent: boolean;
  words: string;
}

/** For each agent in a note's scope, whether the note went with a message, in words. */
export function reachOf(n: Note, keys: readonly string[], now: Date): NoteReach[] {
  return keys.map((botKey): NoteReach => {
    const mine = n.deliveries.filter((d) => d.botKey === botKey);
    const delivered = mine.find((d) => d.state === NoteDeliveryState.DELIVERED);
    if (delivered) {
      const at = delivered.at ? timestampDate(delivered.at) : undefined;
      return { botKey, sent: true, words: at ? `Sent with your message at ${dayClock(at, now)}.` : "Sent with your message." };
    }
    if (mine.some((d) => d.state === NoteDeliveryState.QUEUED)) return { botKey, sent: false, words: "On its way with your message." };
    const last = mine.at(-1);
    if (last?.state === NoteDeliveryState.REJECTED) return { botKey, sent: false, words: "Your message did not go. It goes with the next one." };
    if (last?.state === NoteDeliveryState.UNKNOWN) {
      return { botKey, sent: false, words: "Semper cannot tell if your message arrived. It goes with the next one." };
    }
    return { botKey, sent: false, words: "Not sent yet. It goes with your next message to it." };
  });
}

/** A note's row in one line: "Sent to 3 of 7. 4 wait for your next message to them." */
export function reachSummary(n: Note, keys: readonly string[], now: Date): string {
  if (keys.length === 0) return "No agent is in its scope now.";
  const sent = reachOf(n, keys, now).filter((r) => r.sent).length;
  if (sent === 0) return "Not sent yet. Each agent gets it with your next message to it.";
  if (sent === keys.length) return keys.length === 1 ? "Sent." : `Sent to all ${keys.length}.`;
  const waiting = keys.length - sent;
  return `Sent to ${sent} of ${keys.length}. ${waiting} ${waiting === 1 ? "waits for your next message to it" : "wait for your next message to them"}.`;
}

/** When a note was pinned, and until when: "Pinned 08:00", "Pinned 08:00, until 21 Nov 09:00". */
export function pinnedWords(n: Note, now: Date): string {
  const at = n.pinnedAt ? timestampDate(n.pinnedAt) : undefined;
  const until = n.until ? timestampDate(n.until) : undefined;
  const base = at ? `Pinned ${dayClock(at, now)}` : "Pinned";
  return until ? `${base}, until ${dayClock(until, now)}` : base;
}

